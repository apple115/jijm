package hostcore

import (
	"context"
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
	"jijm/internal/remote"
)

const (
	terminalLabel        = "jijm.terminal"
	terminalNameLabel    = "jijm.terminal.name"
	terminalProjectLabel = "jijm.project"
	terminalHCNameLabel  = "jijm.terminal.hcname"
	terminalNamePrefix   = "终端 "
	shellLabel           = "jijm.shell"

	shellStartTimeout = 60 * time.Second
	shellKillTimeout  = 3 * time.Second
	shellRmTimeout    = 3 * time.Second
	shellGetTimeout   = 2 * time.Second
	terminalReadLines = 200
	terminalReadLimit = 64 << 10
	terminalReadTime  = 5 * time.Second
)

type TerminalsConfig struct {
	Context context.Context
	Client  TerminalHC
	// Attach opens a framed terminal stream. Nil disables attaching.
	Attach func(context.Context, string, model.AttachOptions) (core.TerminalConn, error)
	// NewFrameStream wraps an attach stream into framed VT chunks. Nil
	// disables shell/run stream panels.
	NewFrameStream func(conn core.TerminalConn, cols, rows int) core.TerminalStream
	// LocalShellArgv resolves the local login shell argv. Nil falls back
	// to $SHELL (or /bin/sh); production injects hc.LocalShellArgv.
	LocalShellArgv func(string) []string
	Post           func(func())
	Run            func(string) (core.Run, bool)
	HasTerminal    func(address string) bool
	Active         func() (on, cwd string)
	Shell          string
	Changed        func()
	Wake           func()
	Notice         func(string, bool)
}

// TerminalHC is the terminal operations the host runtime needs from hc.
// *hc.Client implements it; the compile-time assertion lives in
// cmd/jijm-host, the composition root that wires the concrete client.
type TerminalHC interface {
	List(ctx context.Context) (model.ListResult, error)
	Get(ctx context.Context, address string) (model.Terminal, error)
	Read(ctx context.Context, address string, lines int) (model.ReadResult, error)
	Send(ctx context.Context, address, text string, force bool) (model.SendResult, error)
	Keys(ctx context.Context, address string, keys ...string) (model.KeysResult, error)
	Interrupt(ctx context.Context, address string) (model.InterruptResult, error)
	Run(ctx context.Context, spec model.RunSpec) (model.RunResult, error)
	Kill(ctx context.Context, address string) (model.Terminal, error)
	Rm(ctx context.Context, address string) (model.RemoveResult, error)
}

type shellTerminal struct {
	address string
	name    string
	label   string
	hcName  string
	host    string
	cwd     string
	state   string
	err     string
	gen     int
}

type textState struct {
	text     string
	complete bool
	at       int64
	loading  bool
	again    int
}

type shellSession struct {
	ctx      context.Context
	cancel   context.CancelFunc
	stream   core.TerminalStream
	cols     int
	rows     int
	starting bool
	startErr error
	endSent  bool
}

type runSession struct {
	cancel context.CancelFunc
	stream core.TerminalStream
}

type Terminals struct {
	cfg TerminalsConfig

	ctx    context.Context
	cancel context.CancelFunc

	hc     TerminalHC
	attach func(context.Context, string, model.AttachOptions) (core.TerminalConn, error)

	mu        sync.Mutex
	state     model.State
	shell     shellTerminal
	texts     map[string]*textState
	shells    map[string]*shellSession
	runs      map[string]map[string]*runSession
	stopped   bool
	shellCols int
	shellRows int
}

func NewTerminals(cfg TerminalsConfig) *Terminals {
	ctx := cfg.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	t := &Terminals{
		cfg:       cfg,
		ctx:       ctx,
		cancel:    cancel,
		hc:        cfg.Client,
		texts:     make(map[string]*textState),
		shells:    make(map[string]*shellSession),
		runs:      make(map[string]map[string]*runSession),
		shellCols: model.DefaultTerminalCols,
		shellRows: model.DefaultTerminalRows,
	}
	t.attach = cfg.Attach
	return t
}

// localShellArgv resolves the local login shell argv, preferring the
// injected resolver (production: hc.LocalShellArgv, which also consults
// the OS account shell) and falling back to $SHELL.
func (t *Terminals) localShellArgv() []string {
	if t.cfg.LocalShellArgv != nil {
		return t.cfg.LocalShellArgv(t.cfg.Shell)
	}
	shell := strings.TrimSpace(t.cfg.Shell)
	if shell == "" {
		shell = strings.TrimSpace(os.Getenv("SHELL"))
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	return []string{shell, "-l"}
}

func (t *Terminals) newFrameStream(conn core.TerminalConn, cols, rows int) core.TerminalStream {
	if t == nil || t.cfg.NewFrameStream == nil {
		return nil
	}
	return t.cfg.NewFrameStream(conn, cols, rows)
}

func (t *Terminals) Stop() {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	shells := make([]*shellSession, 0, len(t.shells))
	for _, s := range t.shells {
		shells = append(shells, s)
	}
	runs := make([]*runSession, 0)
	for _, byRun := range t.runs {
		for _, s := range byRun {
			runs = append(runs, s)
		}
	}
	t.shells = make(map[string]*shellSession)
	t.runs = make(map[string]map[string]*runSession)
	t.mu.Unlock()

	t.cancel()
	for _, s := range shells {
		s.cancel()
		if s.stream != nil {
			_ = s.stream.Close()
		}
	}
	for _, s := range runs {
		s.cancel()
		if s.stream != nil {
			_ = s.stream.Close()
		}
	}
}

func (t *Terminals) ApplySnapshot(state model.State) {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.state = state
	t.adoptShellLocked()
	t.mu.Unlock()
	t.changed()
}

func (t *Terminals) ShellState() remote.ShellStatusResult {
	t.mu.Lock()
	if t.shell.address == "" {
		t.adoptShellLocked()
	}
	shell := t.shell
	t.mu.Unlock()

	on, cwd := "", ""
	if t.cfg.Active != nil {
		on, cwd = t.cfg.Active()
	}
	if shell.host != "" {
		on = shell.host
	}
	if shell.cwd != "" {
		cwd = shell.cwd
	}
	if on == "" || on == "local" {
		on = "local"
	}
	state := shell.state
	if state == "" {
		state = "none"
	}
	return remote.ShellStatusResult{
		State:   state,
		Status:  shellStatusText(shell),
		Host:    on,
		Cwd:     cwd,
		Running: state == "connected",
	}
}

func (t *Terminals) ShellStart() error {
	t.mu.Lock()
	if t.stopped || t.hc == nil {
		t.mu.Unlock()
		return remote.ErrNotReady
	}
	if t.shell.address == "" {
		t.adoptShellLocked()
	}
	if t.shell.address != "" || t.shell.state == "starting" || t.shell.state == "connected" ||
		t.shell.state == "reconnecting" || t.shell.state == "exited" || t.shell.state == "failed" {
		t.mu.Unlock()
		t.changed()
		return nil
	}
	t.shell.state = "starting"
	t.shell.err = ""
	t.shell.gen++
	gen := t.shell.gen
	t.mu.Unlock()
	t.changed()
	go t.startShell(gen, false)
	return nil
}

func (t *Terminals) ShellRestart() error {
	t.mu.Lock()
	if t.stopped || t.hc == nil {
		t.mu.Unlock()
		return remote.ErrNotReady
	}
	t.shell.state = "starting"
	t.shell.err = ""
	t.shell.gen++
	gen := t.shell.gen
	t.mu.Unlock()
	t.changed()
	go t.startShell(gen, true)
	return nil
}

func (t *Terminals) ShellInput(text string, enter bool) error {
	stream := t.anyShellStream()
	if stream == nil {
		return remote.ErrNotReady
	}
	data := []byte(text)
	if enter {
		data = append(data, '\r')
	}
	if len(data) == 0 {
		return nil
	}
	if _, err := stream.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

func (t *Terminals) ShellKeys(keys []string) error {
	stream := t.anyShellStream()
	if stream == nil {
		return remote.ErrNotReady
	}
	var data []byte
	for _, key := range keys {
		seq, ok := shellKeyBytes[key]
		if !ok {
			return remote.ErrUnsupported
		}
		data = append(data, seq...)
	}
	if len(data) == 0 {
		return remote.ErrUnsupported
	}
	if _, err := stream.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

func (t *Terminals) Terminal(runID string) (remote.TerminalText, bool) {
	r, ok := t.run(strings.TrimSpace(runID))
	if !ok || r.Terminal == "" || t.hc == nil {
		return remote.TerminalText{}, false
	}
	t.mu.Lock()
	text := t.texts[r.Terminal]
	out := remote.TerminalText{Address: r.Terminal}
	if text != nil {
		out.Text = truncateHead(text.text, terminalReadLimit)
		out.Complete = text.complete
		out.AtMS = text.at
	}
	t.mu.Unlock()
	return out, true
}

func (t *Terminals) RequestTerminal(runID string) {
	r, ok := t.run(strings.TrimSpace(runID))
	if !ok || r.Terminal == "" || t.hc == nil {
		return
	}
	t.requestRead(r.Terminal, terminalReadLines)
}

func (t *Terminals) Interrupt(runID string) error {
	r, ok := t.run(strings.TrimSpace(runID))
	if !ok || r.State != "live" {
		return remote.ErrUnknownRun
	}
	if t.hc == nil {
		return remote.ErrNotReady
	}
	go func() {
		ctx, cancel := context.WithTimeout(t.ctx, terminalReadTime)
		defer cancel()
		if _, err := t.hc.Interrupt(ctx, r.Terminal); err != nil {
			t.notice("中断失败："+err.Error(), true)
		}
		t.requestRead(r.Terminal, 0)
	}()
	return nil
}

func (t *Terminals) SendRunKeys(runID string, keys []string) error {
	r, ok := t.run(strings.TrimSpace(runID))
	if !ok || r.State != "live" {
		return remote.ErrUnknownRun
	}
	if t.hc == nil {
		return remote.ErrNotReady
	}
	go func() {
		ctx, cancel := context.WithTimeout(t.ctx, terminalReadTime)
		defer cancel()
		if _, err := t.hc.Keys(ctx, r.Terminal, keys...); err != nil {
			t.notice("按键失败："+err.Error(), true)
		}
		t.requestRead(r.Terminal, 0)
	}()
	return nil
}

func (t *Terminals) ShellText() remote.ShellTextResult {
	result := remote.ShellTextResult{ShellStatusResult: t.ShellState()}
	t.mu.Lock()
	address := t.shell.address
	text := t.texts[address]
	if text != nil {
		result.Text = truncateTail(text.text, remote.MaxShellTextBytes)
		result.AtMS = text.at
	}
	if result.AtMS == 0 {
		result.AtMS = time.Now().UnixMilli()
	}
	t.mu.Unlock()
	if address != "" && t.hc != nil {
		t.requestRead(address, terminalReadLines)
	}
	return result
}

func (t *Terminals) run(id string) (core.Run, bool) {
	if id == "" || t.cfg.Run == nil {
		return core.Run{}, false
	}
	return t.cfg.Run(id)
}

func (t *Terminals) startShell(gen int, restart bool) {
	t.mu.Lock()
	old := t.shell
	stopper := t.stopped
	t.mu.Unlock()
	if stopper {
		return
	}

	if restart && old.address != "" {
		t.stopTerminal(old.address)
	}

	if !restart {
		if term, ok := t.findOwnedTerminal(); ok {
			t.mu.Lock()
			if t.stopped || t.shell.gen != gen {
				t.mu.Unlock()
				return
			}
			t.applyShellTerminalLocked(term)
			if term.State == "live" {
				t.shell.state = "connected"
				t.shell.err = ""
			}
			t.mu.Unlock()
			t.changed()
			return
		}
	}

	on, cwd := "", ""
	if restart && old.address != "" {
		on, cwd = old.host, old.cwd
	} else if t.cfg.Active != nil {
		on, cwd = t.cfg.Active()
	}
	if on == "local" {
		on = ""
	}

	t.mu.Lock()
	if t.stopped || t.shell.gen != gen {
		t.mu.Unlock()
		return
	}
	name, hcName := t.nextShellNameLocked()
	t.shell.name = name
	t.shell.label = name
	t.shell.hcName = hcName
	t.shell.host = on
	t.shell.cwd = cwd
	t.mu.Unlock()

	// A configured shell (an absolute path from the settings) wins; otherwise
	// hc picks $SHELL or the OS account shell. A remote host resolves its own.
	argv := t.localShellArgv()
	localShell := argv[0]
	if on != "" {
		argv = core.RemoteShellArgv()
		localShell = ""
	}
	labels := map[string]string{
		terminalLabel:       "1",
		terminalNameLabel:   name,
		terminalHCNameLabel: hcName,
	}
	spec := model.RunSpec{
		Env:      core.ShellEnv(localShell),
		Argv:     argv,
		Cwd:      cwd,
		On:       on,
		Name:     hcName,
		Labels:   labels,
		NoParent: true,
	}
	ctx, cancel := context.WithTimeout(t.ctx, shellStartTimeout)
	defer cancel()
	result, err := t.hc.Run(ctx, spec)
	if err != nil {
		t.shellStartFailed(gen, err)
		return
	}
	if result.Address == "" {
		t.shellStartFailed(gen, errors.New("终端没有返回地址"))
		return
	}

	t.mu.Lock()
	if t.stopped || t.shell.gen != gen {
		t.mu.Unlock()
		t.cleanupTerminal(result.Address)
		return
	}
	t.shell.address = result.Address
	t.shell.state = "connected"
	t.shell.err = ""
	if result.Name != nil && strings.TrimSpace(*result.Name) != "" {
		t.shell.hcName = strings.TrimSpace(*result.Name)
	}
	t.mu.Unlock()
	t.changed()
}

func (t *Terminals) shellStartFailed(gen int, err error) {
	t.mu.Lock()
	if t.stopped || t.shell.gen != gen {
		t.mu.Unlock()
		return
	}
	t.shell.state = "failed"
	t.shell.err = err.Error()
	t.mu.Unlock()
	t.notice("终端启动失败："+err.Error(), true)
	t.changed()
}

func (t *Terminals) findOwnedTerminal() (model.Terminal, bool) {
	if t.hc == nil {
		return model.Terminal{}, false
	}
	ctx, cancel := context.WithTimeout(t.ctx, shellGetTimeout)
	defer cancel()
	list, err := t.hc.List(ctx)
	if err != nil {
		return model.Terminal{}, false
	}
	return chooseShellTerminal(list.Terminals)
}

func (t *Terminals) stopTerminal(address string) {
	if address == "" || t.hc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(t.ctx, shellKillTimeout)
	_, _ = t.hc.Kill(ctx, address)
	cancel()
	ctx, cancel = context.WithTimeout(t.ctx, shellRmTimeout)
	_, _ = t.hc.Rm(ctx, address)
	cancel()
}

func (t *Terminals) cleanupTerminal(address string) {
	t.stopTerminal(address)
}

func (t *Terminals) adoptShellLocked() {
	if t.stopped {
		return
	}
	if t.shell.address != "" {
		if term, ok := t.state.Terminals[t.shell.address]; ok {
			t.applyShellTerminalLocked(term)
		}
		return
	}
	terms := make([]model.Terminal, 0, len(t.state.Terminals))
	for _, term := range t.state.Terminals {
		if ownedTerminal(term) {
			terms = append(terms, term)
		}
	}
	term, ok := chooseShellTerminal(terms)
	if !ok {
		return
	}
	t.applyShellTerminalLocked(term)
}

func (t *Terminals) applyShellTerminalLocked(term model.Terminal) {
	if term.Address == "" {
		return
	}
	t.shell.address = term.Address
	t.shell.cwd = term.Cwd
	if name := strings.TrimSpace(term.Labels[terminalNameLabel]); name != "" {
		t.shell.name = name
		t.shell.label = name
	} else if t.shell.name == "" {
		t.shell.name = term.Address
		t.shell.label = t.shell.name
	}
	if term.Name != nil && strings.TrimSpace(*term.Name) != "" {
		t.shell.hcName = strings.TrimSpace(*term.Name)
	}
	switch term.State {
	case "live":
		if t.shell.state != "starting" {
			t.shell.state = "connected"
			t.shell.err = ""
		}
	case "finished", "removed", "lost":
		if t.shell.state != "connected" || term.State != "live" {
			t.shell.state = "exited"
			t.shell.err = ""
			if term.Reason != nil && strings.TrimSpace(*term.Reason) != "" {
				t.shell.err = strings.TrimSpace(*term.Reason)
			}
		}
	}
}

func (t *Terminals) nextShellNameLocked() (string, string) {
	usedName := make(map[string]bool)
	usedHC := make(map[string]bool)
	for _, term := range t.state.Terminals {
		if name := strings.TrimSpace(term.Labels[terminalNameLabel]); name != "" {
			usedName[name] = true
		}
		if term.Name != nil {
			usedHC[*term.Name] = true
		}
	}
	if t.shell.name != "" {
		usedName[t.shell.name] = true
	}
	if t.shell.hcName != "" {
		usedHC[t.shell.hcName] = true
	}
	for n := 1; ; n++ {
		name := terminalNamePrefix + strconv.Itoa(n)
		if !usedName[name] {
			for m := 1; ; m++ {
				hcName := "terminal-" + strconv.Itoa(m)
				if !usedHC[hcName] && core.ValidName(hcName) {
					return name, hcName
				}
			}
		}
	}
}

func chooseShellTerminal(terms []model.Terminal) (model.Terminal, bool) {
	if len(terms) == 0 {
		return model.Terminal{}, false
	}
	sorted := append([]model.Terminal(nil), terms...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Address < sorted[j].Address })
	var live, liveAny, last model.Terminal
	for _, term := range sorted {
		last = term
		if term.State != "live" {
			continue
		}
		liveAny = term
		if strings.TrimSpace(term.Labels[terminalProjectLabel]) == "" {
			live = term
		}
	}
	if live.Address != "" {
		return live, true
	}
	if liveAny.Address != "" {
		return liveAny, true
	}
	return last, last.Address != ""
}

func ownedTerminal(term model.Terminal) bool {
	return term.Labels[terminalLabel] == "1" || term.Labels[shellLabel] == "1"
}

func shellStatusText(shell shellTerminal) string {
	switch shell.state {
	case "starting":
		return "启动中"
	case "connected":
		return "运行中"
	case "reconnecting":
		return "重连中"
	case "exited":
		if shell.err != "" {
			return "已退出 · " + shell.err
		}
		return "已退出"
	case "failed":
		if shell.err != "" {
			return "连接失败 · " + shell.err
		}
		return "连接失败"
	default:
		return "未连接"
	}
}

func (t *Terminals) post(fn func()) {
	if fn == nil {
		return
	}
	if t.cfg.Post != nil {
		t.cfg.Post(fn)
		return
	}
	fn()
}

func (t *Terminals) changed() {
	if t.cfg.Changed != nil {
		t.post(t.cfg.Changed)
	}
}

func (t *Terminals) wakePublish() {
	if t.cfg.Wake != nil {
		t.cfg.Wake()
		return
	}
	t.changed()
}

func (t *Terminals) notice(text string, err bool) {
	if t.cfg.Notice == nil {
		return
	}
	t.post(func() { t.cfg.Notice(text, err) })
}

func truncateHead(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	for max > 0 && !isRuneStart(s[max]) {
		max--
	}
	return s[:max]
}

func truncateTail(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	start := len(s) - max
	for start < len(s) && !isRuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

var shellKeyBytes = map[string]string{
	"enter":  "\r",
	"esc":    "\x1b",
	"tab":    "\t",
	"up":     "\x1b[A",
	"down":   "\x1b[B",
	"right":  "\x1b[C",
	"left":   "\x1b[D",
	"ctrl+a": "\x01",
	"ctrl+c": "\x03",
	"ctrl+d": "\x04",
	"ctrl+e": "\x05",
	"ctrl+k": "\x0b",
	"ctrl+l": "\x0c",
	"ctrl+r": "\x12",
	"ctrl+u": "\x15",
	"ctrl+w": "\x17",
	"ctrl+z": "\x1a",
}
