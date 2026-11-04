// Package app is the jijm native-UI shell. It owns no business state: the
// terminal projection is a disposable copy of hc's truth, and background
// goroutines only hand plain data to Window.Update (docs/architecture.md
// 4.1, 10.3).
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

const (
	defaultSidebarWidth = 224
	reconcileEvery      = 30 * time.Second
	pollEvery           = time.Second
	listTimeout         = 5 * time.Second
	readTimeout         = 10 * time.Second
	sendTimeout         = 20 * time.Second
	historyLines        = 200
)

// TerminalOutput is one terminal.read projection. It is keyed by address,
// not run id, so the screen follows the terminal even when a run takes
// over another address.
type TerminalOutput struct {
	Text     string
	Complete bool
	How      string
	Why      string
	Err      string
	Loading  bool
	At       time.Time
}

// Machine is one sidebar row: the local core or a remote core.
type Machine struct {
	Name    string
	Host    string
	Version string
	State   string // connected / connecting / needs_login / unreachable / unknown
	Local   bool
	Why     string
}

type newWorkerForm struct {
	Name string
	Kind string
	Cwd  string
	On   string
	Task string
}

type notice struct {
	text  string
	isErr bool
}

// App is the window's state. All fields except win and hc are read and
// written on the UI thread only.
type App struct {
	win    *mygo.Window
	hcPath string

	hc       *hc.Client
	cancel   context.CancelFunc
	conn     hc.ConnStatus
	state    hc.State
	runs     []Run
	chat     []Run
	machines []Machine

	selectedRun  string
	selectedIdx  int
	runsList     ui.ListState
	machinesList ui.ListState
	chatList     ui.ListState
	openCards    map[string]*bool
	sidebarWidth float32

	// outputs is the disposable text projection of terminal.read; the maps
	// only exist on the UI thread. reading guards one request per address.
	outputs  map[string]*TerminalOutput
	reading  map[string]bool
	readKeys map[string]string

	draft   string
	sending bool
	acting  bool

	newWorker     newWorkerForm
	newWorkerOpen bool

	machineInfo     []hc.MachineView
	machinesLoaded  bool
	loadingMachines bool

	notices []notice
}

// New creates the shell. hcPath may be empty when hc is not installed.
func New(hcPath string) *App {
	a := &App{
		hcPath:       hcPath,
		state:        hc.EmptyState(),
		selectedIdx:  -1,
		openCards:    make(map[string]*bool),
		sidebarWidth: defaultSidebarWidth,
		outputs:      make(map[string]*TerminalOutput),
		reading:      make(map[string]bool),
		readKeys:     make(map[string]string),
		newWorker:    newWorkerForm{Kind: "claude"},
	}

	a.runsList.Selected = &a.selectedIdx
	a.runsList.Key = func(i int) any { return a.runs[i].ID }
	a.runsList.Label = func(i int) string { return a.runs[i].Title() }

	a.machinesList.Key = func(i int) any { return a.machines[i].Name }
	a.machinesList.Label = func(i int) string { return a.machines[i].Name }

	a.chatList.Key = func(i int) any { return "run:" + a.chat[i].ID }

	return a
}

// AttachWindow gives the shell the window used to submit background
// results. Call it before Start.
func (a *App) AttachWindow(w *mygo.Window) { a.win = w }

// Start connects to hc and begins the 30s terminal.list reconcile. A
// missing hc is reported in the sidebar; it is never started by the GUI
// (docs/architecture.md 13).
func (a *App) Start(parent context.Context) {
	if a.hc != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel

	client := hc.New(hc.Options{Path: a.hcPath})
	client.SetHandlers(hc.Handlers{
		// These run on hc connection goroutines: plain data in, and the
		// state is changed on the UI thread by Window.Update.
		OnSnapshot: func(s hc.Snapshot) {
			a.submit(func() { a.applySnapshot(s) })
		},
		OnEvent: func(ev hc.Event) {
			a.submit(func() { a.applyEvent(ev) })
		},
		OnMissed: func(m hc.Missed) {
			a.submit(func() { a.applySnapshot(hc.Snapshot{Seq: m.Seq, Terminals: m.Terminals}) })
		},
		OnStatus: func(st hc.ConnStatus) {
			a.submit(func() {
				a.conn = st
				if st.Connected() && !a.machinesLoaded {
					a.loadMachines()
				}
			})
		},
	})
	a.hc = client
	client.Start(ctx)
	go a.reconcileLoop(ctx)
	go a.pollLoop(ctx)
}

// Stop closes the hc connections. Workers keep running in hc.
func (a *App) Stop() {
	if a.cancel != nil {
		a.cancel()
	}
	if a.hc != nil {
		a.hc.Close()
	}
}

// submit runs fn on the UI thread. The background side only ever holds
// plain data, never *ui.Context or ui.Element (docs/architecture.md 10.3).
func (a *App) submit(fn func()) {
	win := a.win
	if win == nil {
		return
	}
	win.Update(fn)
}

func (a *App) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(reconcileEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			client := a.hc
			if client == nil {
				continue
			}
			callCtx, cancel := context.WithTimeout(ctx, listTimeout)
			result, err := client.List(callCtx)
			cancel()
			if err != nil {
				continue // the events stream keeps the UI current
			}
			a.submit(func() {
				a.applySnapshot(hc.Snapshot{
					Seq:         result.Seq,
					Terminals:   result.Terminals,
					Reconnected: true,
				})
				if !a.machinesLoaded {
					a.loadMachines()
				}
			})
		}
	}
}

// pollLoop reads the selected worker's screen once a second while it is
// working, so the card follows the run without a manual refresh
// (docs/architecture.md 10.2).
func (a *App) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.submit(a.pollSelected)
		}
	}
}

func (a *App) pollSelected() {
	r, ok := a.selected()
	if !ok || a.hc == nil || r.Status != "working" {
		return
	}
	a.readLater(r.Terminal, 0)
}

func (a *App) applySnapshot(s hc.Snapshot) {
	a.state = hc.StateFrom(s.Seq, s.Terminals)
	a.refresh()
	if s.Reconnected {
		a.loadMachines()
	}
}

func (a *App) applyEvent(ev hc.Event) {
	a.state = a.state.Apply(ev)
	a.refresh()
}

// refresh projects the hc state into what the window shows. It runs on
// the UI thread.
func (a *App) refresh() {
	a.runs = runsFrom(a.state)
	a.chat = append(a.chat[:0], a.runs...)
	a.refreshMachines()

	// Keep a card's open state with its run id, and drop runs that left.
	nextCards := make(map[string]*bool, len(a.runs))
	for _, r := range a.runs {
		if open, ok := a.openCards[r.ID]; ok {
			nextCards[r.ID] = open
			continue
		}
		closed := false
		nextCards[r.ID] = &closed
	}
	a.openCards = nextCards

	a.syncSelection()
	a.syncOutput()
}

// refreshMachines merges machine.list with the hosts seen in run
// addresses, so a remote still shows before machine.list answers.
func (a *App) refreshMachines() {
	machines := []Machine{{
		Name:  "local",
		Local: true,
		State: "disconnected",
	}}
	if a.conn.Connected() {
		machines[0].State = "connected"
	}

	seen := map[string]bool{"local": true}
	for _, m := range a.machineInfo {
		state := m.State
		if state == "" {
			state = "unknown"
		}
		why := ""
		if m.Why != nil {
			why = *m.Why
		}
		machines = append(machines, Machine{
			Name:    m.Name,
			Host:    m.Host,
			Version: m.Version,
			State:   state,
			Why:     why,
		})
		seen[m.Name] = true
	}

	var extra []string
	for _, r := range a.runs {
		if r.Host != "" && !seen[r.Host] {
			seen[r.Host] = true
			extra = append(extra, r.Host)
		}
	}
	sort.Strings(extra)
	for _, host := range extra {
		machines = append(machines, Machine{Name: host, State: "unknown"})
	}
	a.machines = machines
}

// syncSelection keeps the chosen run by ID, not by row index, so a run
// added above does not move the choice.
func (a *App) syncSelection() {
	index := -1
	for i, r := range a.runs {
		if r.ID == a.selectedRun {
			index = i
			break
		}
	}
	if index < 0 && len(a.runs) > 0 {
		a.selectedRun = a.runs[0].ID
		index = 0
	}
	if len(a.runs) == 0 {
		a.selectedRun = ""
	}
	a.selectedIdx = index
}

func (a *App) chooseSelectedRun() {
	if a.selectedIdx < 0 || a.selectedIdx >= len(a.runs) {
		return
	}
	a.selectRun(a.runs[a.selectedIdx].ID)
}

// selectRun points the chat and the composer at one run and reads its
// screen if its card is open.
func (a *App) selectRun(id string) {
	a.selectedRun = id
	a.syncSelection()
	delete(a.readKeys, id)
	a.syncOutput()
}

// selected returns the run the chat is following.
func (a *App) selected() (Run, bool) {
	for _, r := range a.runs {
		if r.ID == a.selectedRun {
			return r, true
		}
	}
	return Run{}, false
}

// cardOpen reports whether a run's card is expanded.
func (a *App) cardOpen(id string) bool {
	open := a.openCards[id]
	return open != nil && *open
}

// syncOutput reads the selected run on a turn/status change while its
// card is open (docs/architecture.md 10.2).
func (a *App) syncOutput() {
	r, ok := a.selected()
	if !ok || a.hc == nil || !a.cardOpen(r.ID) {
		return
	}
	key := fmt.Sprintf("%s|%d|%s", r.Terminal, r.Turn, r.Status)
	if a.readKeys[r.ID] == key {
		return
	}
	a.readKeys[r.ID] = key
	a.readLater(r.Terminal, readLines(r))
}

// readLines asks for history only once a worker has stopped working: while
// it works a full-screen program is not scrolled, so only the screen is
// trustworthy (docs/architecture.md 5.3).
func readLines(r Run) int {
	if r.Status == "working" || r.Status == "blocked" {
		return 0
	}
	return historyLines
}

// readLater reads a terminal in the background and stores the projection
// on the UI thread. One read per address is in flight at a time.
func (a *App) readLater(address string, lines int) {
	if address == "" || a.hc == nil || a.reading[address] {
		return
	}
	a.reading[address] = true
	out := a.outputs[address]
	if out == nil {
		out = &TerminalOutput{}
		a.outputs[address] = out
	}
	out.Loading = true

	client := a.hc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		result, err := client.Read(ctx, address, lines)
		a.submit(func() {
			delete(a.reading, address)
			out := a.outputs[address]
			if out == nil {
				out = &TerminalOutput{}
				a.outputs[address] = out
			}
			out.Loading = false
			out.At = time.Now()
			if err != nil {
				out.Err = err.Error()
				return
			}
			out.Err = ""
			out.Text = stripANSI(result.Text)
			out.Complete = result.Complete
			out.How = result.How
			out.Why = ""
			if result.Why != nil {
				out.Why = *result.Why
			}
		})
	}()
}

// sendSelected sends the composer text to the selected run. hc refuses a
// blocked program; the GUI never forces one (docs/architecture.md 5.3).
func (a *App) sendSelected(text string) {
	text = strings.TrimSpace(text)
	r, ok := a.selected()
	if !ok || text == "" || a.sending || a.hc == nil {
		return
	}
	if r.State != "live" {
		a.notify("run 已结束", true)
		return
	}

	client, address := a.hc, r.Terminal
	a.sending = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		_, err := client.Send(ctx, address, text, false)
		a.submit(func() {
			a.sending = false
			if err != nil {
				a.notify(sendError(err), true)
				a.readLater(address, 0)
				return
			}
			if strings.TrimSpace(a.draft) == text {
				a.draft = ""
			}
			a.readLater(address, 0)
		})
	}()
}

// sendError turns hc's refusal into the one thing the person needs to know:
// a blocked program needs a look, not a retry.
func sendError(err error) string {
	var rpc *hc.RPCError
	if errors.As(err, &rpc) && strings.Contains(rpc.Message, "blocked") {
		return "blocked：先看屏幕，再用 Enter/Esc 回应"
	}
	return "发送失败：" + err.Error()
}

// pressKeys presses named keys on the selected run.
func (a *App) pressKeys(keys ...string) {
	r, ok := a.selected()
	if !ok || a.acting || a.hc == nil || r.State != "live" {
		return
	}

	client, address := a.hc, r.Terminal
	a.acting = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		_, err := client.Keys(ctx, address, keys...)
		a.submit(func() {
			a.acting = false
			if err != nil {
				a.notify("按键失败："+err.Error(), true)
			}
			a.readLater(address, 0)
		})
	}()
}

// interrupt stops the selected run's current turn (terminal.interrupt,
// not a kill).
func (a *App) interrupt() {
	r, ok := a.selected()
	if !ok || a.acting || a.hc == nil || r.State != "live" {
		return
	}

	client, address := a.hc, r.Terminal
	a.acting = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		result, err := client.Interrupt(ctx, address)
		a.submit(func() {
			a.acting = false
			if err != nil {
				a.notify("中断失败："+err.Error(), true)
			} else if result.Outcome == "still_working" {
				a.notify("仍在运行", true)
			}
			a.readLater(address, 0)
		})
	}()
}

// openNewWorker opens the create form with the current run's directory.
func (a *App) openNewWorker() {
	a.newWorkerOpen = true
	if a.newWorker.Name == "" {
		a.newWorker.Name = "run-" + newRunID()[:8]
	}
	if a.newWorker.Cwd == "" {
		if r, ok := a.selected(); ok {
			a.newWorker.Cwd = r.Cwd
		}
	}
}

// startWorker starts a worker through its template: only a template sends
// the task as the agent's first message (docs/architecture.md ADR 12).
func (a *App) startWorker() {
	f := &a.newWorker
	name := strings.TrimSpace(f.Name)
	task := strings.TrimSpace(f.Task)
	if name == "" || task == "" || a.hc == nil || a.sending {
		return
	}
	kind := strings.TrimSpace(f.Kind)
	if kind == "" {
		kind = "claude"
	}

	id := newRunID()
	spec := hc.RunSpec{
		Argv:     []string{"jijm-" + kind, task},
		Name:     name,
		Cwd:      strings.TrimSpace(f.Cwd),
		On:       strings.TrimSpace(f.On),
		Labels:   map[string]string{"jijm.run": id, "jijm.kind": kind},
		NoParent: true,
	}

	client := a.hc
	a.sending = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := client.Run(ctx, spec)
		a.submit(func() {
			a.sending = false
			if err != nil {
				a.notify(runError(kind, err), true)
				return
			}
			a.newWorkerOpen = false
			a.newWorker.Task = ""
			a.newWorker.Name = ""
			a.selectedRun = id
			a.syncSelection()
		})
	}()
}

// loadMachines asks the core for its remotes. A failure keeps the sidebar
// projection derived from run addresses.
func (a *App) loadMachines() {
	if a.hc == nil || a.loadingMachines {
		return
	}
	a.loadingMachines = true
	client := a.hc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		list, err := client.Machines(ctx)
		a.submit(func() {
			a.loadingMachines = false
			if err != nil {
				return
			}
			a.machineInfo = list
			a.machinesLoaded = true
			a.refreshMachines()
		})
	}()
}

// runError names the missing template, which is the one setup a person
// must do by hand (docs/architecture.md 4.5).
func runError(kind string, err error) string {
	var rpc *hc.RPCError
	if errors.As(err, &rpc) && strings.Contains(rpc.Message, "not_found") {
		return "缺少模板 jijm-" + kind + "（~/.config/herdr-core/templates）"
	}
	return "启动失败：" + err.Error()
}

func (a *App) notify(text string, isErr bool) {
	a.notices = append(a.notices, notice{text: text, isErr: isErr})
}

// newRunID is 16 lowercase hex (docs/architecture.md 7.4). It is a label
// value, never a secret.
func newRunID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

// stripANSI drops escape sequences so terminal text shows as text. v1
// does not need colors (docs/architecture.md 10.1); parsing it minimally
// keeps control bytes out of the view.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i + 1
		if j >= len(s) {
			break
		}
		switch s[j] {
		case '[': // CSI: ESC [ ... final byte @..~
			j++
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
		case ']': // OSC: ESC ] ... BEL or ESC \
			j++
			for j < len(s) {
				if s[j] == 0x07 {
					j++
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
		default: // two-byte escape
			j++
		}
		i = j
	}
	return strings.ReplaceAll(b.String(), "\r", "")
}
