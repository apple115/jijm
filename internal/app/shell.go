package app

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// Shell is the person's own terminal, started through hc on the current
// project target. Every project (or chat without a project) plus its
// resolved target owns one shell; switching scope closes only the local
// stream, parks the terminal in hc and reattaches it when that scope is
// active again. Hiding the drawer changes nothing, and only an explicit
// restart/close of the active scope ends a terminal. Quitting jijm leaves
// it running in hc under its scope label, so the next launch adopts it.
const (
	shellStartTimeout = 60 * time.Second
	// Kill and Rm get their own deadlines: one slow call must not starve the
	// other. Rm can lose a race with the program's exit, so it is retried
	// once after a short wait.
	shellKillTimeout = 3 * time.Second
	shellRmTimeout   = 3 * time.Second
	shellRmRetryWait = 200 * time.Millisecond
	shellLabel       = "jijm.shell"
	shellScopeLabel  = "jijm.shell.scope"
	// A handshake followed by another immediate EOF is still the same
	// reconnect episode. Only a stable connection earns a fresh budget.
	shellStableConnection = 10 * time.Second
)

// shellStopTimeout is a variable so a test can shorten Stop's waits. Stop
// waits for in-flight starts for shellStartTimeout plus this, because a Run
// may answer only after its own deadline.
var shellStopTimeout = 3 * time.Second

// shellReconnectDelays is the bounded backoff after the attach stream drops
// without the program's exit facts. The first attempt is immediate: the
// terminal is usually still alive and the person is looking at it. It is a
// variable so a test can shorten the episode.
var shellReconnectDelays = []time.Duration{0, 250 * time.Millisecond, time.Second, 2 * time.Second}

// shellGetTimeout bounds the liveness check, so a half-open hc cannot hold a
// reattach for long.
var shellGetTimeout = 2 * time.Second

// errShellConnectionLost stands in for a stream that ended without the
// program's exit facts. A bare "EOF" only says the wire closed, which is
// nothing a person can act on.
var errShellConnectionLost = errors.New("连接已断开")

type shellPhase uint8

const (
	shellIdle shellPhase = iota
	shellStarting
	shellLive
	shellReconnecting
	shellExited
	shellFailed
)

// shellParked is one scope's shell that is still alive in hc while another
// scope is active. It holds no stream and no screen: the terminal outlives
// the local attach, and the stream is opened again on return.
type shellParked struct {
	name    string
	address string
	on      string
	cwd     string
	phase   shellPhase
	err     string
	exitErr error
}

// shellRPC is the part of *hc.Client the Shell panel uses. It is an
// interface so tests can run without a connection.
type shellRPC interface {
	Run(ctx context.Context, spec hc.RunSpec) (hc.RunResult, error)
	Get(ctx context.Context, address string) (hc.Terminal, error)
	Kill(ctx context.Context, address string) (hc.Terminal, error)
	Rm(ctx context.Context, address string) (hc.RemoveResult, error)
}

// shellStart is one Run in flight. Run's address is recorded as soon as hc
// answers, before the panel installs it, so a close or restart can end the
// terminal even when the panel's generation has already moved on; Stop
// instead preserves it for the next launch. Exactly one owner takes the
// address for cleanup.
type shellStart struct {
	mu      sync.Mutex
	address string
	claimed bool
	// preserve keeps the terminal alive when the start is cancelled during
	// App.Stop: hc keeps it for the next launch to adopt by scope label.
	preserve bool
	done     chan struct{}
}

// keepAlive marks this start's terminal as surviving quit. It is set before
// Stop cancels the context, so every cancellation path can see it.
func (st *shellStart) keepAlive() {
	st.mu.Lock()
	st.preserve = true
	st.mu.Unlock()
}

// preserved reports whether quit is keeping this start's terminal alive.
func (st *shellStart) preserved() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.preserve
}

// setAddress records the terminal hc created. It reports whether this
// start still owns cleanup; false means a clear already took that duty.
func (st *shellStart) setAddress(address string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.address = address
	return !st.claimed
}

// take claims cleanup and returns the address, empty when none was ever
// recorded. Only the start's own goroutine uses it, after Run answered.
func (st *shellStart) take() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.claimed {
		return ""
	}
	st.claimed = true
	return st.address
}

// takeIfStarted is take, but only after hc has supplied an address. It is
// what a clear uses: it must not steal cleanup from a Run still in flight.
func (st *shellStart) takeIfStarted() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.claimed || st.address == "" {
		return ""
	}
	st.claimed = true
	return st.address
}

// settle marks an installed start as done; the live shell owns cleanup now.
func (st *shellStart) settle() {
	st.mu.Lock()
	st.claimed = true
	st.mu.Unlock()
}

// settled reports whether the goroutine returned and its terminal has an
// owner. A start that finished with an unclaimed address still needs a clear
// to take that address, even though its goroutine is gone.
func (st *shellStart) settled() bool {
	select {
	case <-st.done:
	default:
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.claimed || st.address == ""
}

// shellPanelState is the personal shell's plain data. It lives on the UI
// thread; the background Run/attach hands results back through post. gen
// invalidates results from a shell the panel has already left.
type shellPanelState struct {
	open bool
	// expanded is the chat header's 本地 tab: the local terminal replaces
	// the chat column below the header instead of sitting in a drawer. A
	// remote chat's drawer uses open without expanded.
	expanded        bool
	restoreComposer bool
	height          float32

	// scope names the personal shell the drawer is showing: the active
	// chat/project capability scope plus its resolved target. A different
	// project, chat or target is a different shell.
	scope string
	// parked keeps every other started scope alive in hc without a local
	// stream or screen.
	parked map[string]shellParked
	// closedScopes are scopes the person explicitly closed or restarted in
	// this process; adoption must not resurrect their old terminals.
	closedScopes map[string]bool
	// endedAddresses are terminals an explicit action killed. A stale hc
	// projection may still list them, but adoption must not offer them.
	endedAddresses map[string]bool
	// stateStale means the hc client changed and a.state still belongs to
	// the old daemon. Adoption waits for the new client's snapshot.
	stateStale bool

	gen     int
	address string
	name    string
	on      string
	cwd     string
	phase   shellPhase
	err     string
	exitErr error

	conn   terminalConn
	screen terminalScreen
	font   terminalFontState
	cancel context.CancelFunc

	// mirrors are the attached clients' mirrors of screen, keyed by the
	// remote connection id that asked for one (shell.attach). They live and
	// die with the screen.
	mirrors map[string]*terminal.Mirror

	// starts are the Runs that have not settled yet. They are registered on
	// the UI thread and finish on their own goroutine; a close uses them to
	// end a terminal the panel does not have an address for, and Stop waits
	// for them so quit leaves the terminal they created for adoption.
	starts []*shellStart
	// cleanupMu guards cleanup, which is written by background cleanup even
	// after Stop has taken the UI thread away.
	cleanupMu sync.Mutex
	cleanup   string
	// cleanupWG tracks off-thread Kill/Rm work so Stop can wait for it
	// before hc.Close.
	cleanupWG sync.WaitGroup

	// cols and rows are the last size the view actually laid out at, so a
	// restart and a reattach keep the screen the size the person sees.
	cols, rows int

	// retries counts the attempts of the current reconnect episode and
	// retryTimer is its pending backoff. The timer is stopped whenever the
	// panel moves on, so a late callback only meets a generation check.
	retries     int
	retryTimer  *time.Timer
	connectedAt time.Time

	// wantFocus asks the live screen to take the keyboard once when the
	// drawer opens, including when its element already exists.
	wantFocus bool

	// remote is the drawer's projection of a remote chat's personal shell,
	// fed by the live link instead of an hc attach stream.
	remote shellRemoteState

	// rpc, attach, newTerm and post are test seams. Production leaves them
	// nil and uses a.hc, its attach, terminal.New and a.submit.
	rpc     shellRPC
	attach  terminalAttachFunc
	newTerm terminalNewFunc
	post    func(func())
}

func (a *App) shellClient() shellRPC {
	if a.shell.rpc != nil {
		return a.shell.rpc
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

func (a *App) shellAttachFunc() terminalAttachFunc {
	if a.shell.attach != nil {
		return a.shell.attach
	}
	client := a.hc
	return func(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
		if client == nil {
			return nil, errTerminalNoHC
		}
		return client.Attach(ctx, address, opts)
	}
}

func (a *App) shellNewFunc() terminalNewFunc {
	if a.shell.newTerm != nil {
		return a.shell.newTerm
	}
	return func(conn io.ReadWriteCloser, _ bool) (terminalScreen, error) {
		term, err := terminal.New(terminal.Options{Conn: conn})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
}

// shellPost hands a result back to the UI thread.
func (a *App) shellPost(fn func()) {
	if post := a.shell.post; post != nil {
		post(fn)
		return
	}
	a.submit(fn)
}

// shellArgv is the person's login shell, as $SHELL names it.
func shellArgv() []string {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return []string{s}
	}
	return []string{"/bin/zsh"}
}

// remoteShellArgv lets a remote target resolve its own login shell. The
// local $SHELL is a path on this machine, so sending it would fail there or
// start the wrong program.
func remoteShellArgv() []string {
	return []string{"sh", "-lc", `exec "${SHELL:-/bin/sh}" -l`}
}

// shellTarget binds the shell to the active project first, because a
// project is itself a working directory; without one it follows the
// selected run, and otherwise starts on this machine in a.cwd.
func (a *App) shellTarget() (on, cwd string) {
	if p, ok := a.selectedProject(); ok && strings.TrimSpace(p.Path) != "" {
		return p.Machine, p.Path
	}
	if r, ok := a.selected(); ok && strings.TrimSpace(r.Cwd) != "" {
		return r.Host, r.Cwd
	}
	return "", a.cwd
}

// shellScopeKey names the shell that belongs to the active chat/project and
// the target it resolves to. A project path change moves the capability
// key, and a selected-run target change moves on/cwd, so both isolate the
// previous shell instead of retargeting it.
func (a *App) shellScopeKey() (key, on, cwd string) {
	scope := a.capabilityScopeFor(a.active())
	on, cwd = a.shellTarget()
	return shellScopeOf(scope.Key, on, cwd), on, cwd
}

// shellScopeOf joins a capability scope and its target into one shell key.
// The separator cannot appear in an id or path, so prefixes identify a
// deleted chat or project without ambiguity.
func shellScopeOf(scope, on, cwd string) string {
	return scope + "\x00" + on + "\x00" + cwd
}

// shellScopePrefix matches every shell key of one capability scope.
func shellScopePrefix(scope string) string {
	return scope + "\x00"
}

// shellScopeLabelValue is the stable 16-hex label a terminal carries so a
// later launch can find the shell of the same scope. It derives only from
// the scope key, which is itself stable across restarts.
func shellScopeLabelValue(key string) string {
	return capabilityHash([]byte(key))[:16]
}

// syncShellScope moves the drawer to the shell of the active scope. The
// previous scope's shell is parked: its local stream and screen close, but
// the hc terminal and its address stay alive. A parked shell of the new
// scope is restored and reattached through the normal reconnect path; when
// none is parked, a terminal left by an earlier jijm run is adopted by its
// scope label. When the drawer is open, an idle new scope starts a shell
// now, exactly as reopening it would.
func (a *App) syncShellScope() {
	s := &a.shell
	if a.chatIsRemote(a.active()) {
		// A remote chat's shell lives on its host and is drawn by the remote
		// drawer. A local shell detaches like any scope switch, so returning
		// to a local chat restores today's drawer.
		if s.phase != shellIdle {
			a.parkActiveShell()
		}
		s.scope = ""
		return
	}
	key, on, cwd := a.shellScopeKey()
	if key == s.scope {
		if s.phase == shellIdle {
			a.adoptShellForScope(key, on, cwd)
		}
		return
	}
	// Stop detaches everything and the hc client swap ends the old daemon's
	// terminals; either way only remember where the next drawer belongs.
	if a.stopping || a.hcReconnecting {
		s.scope = key
		return
	}
	a.parkActiveShell()
	s.scope = key
	a.restoreParkedShell(key)
	if s.phase == shellIdle {
		a.adoptShellForScope(key, on, cwd)
	}
	if s.open {
		a.ensureShell()
	}
}

// adoptShellForScope finds a shell an earlier jijm run left in hc for this
// exact scope and restores it through the parked/reconnect path. The scope
// label makes adoption safe: another project's terminal can never match.
// It reports whether a terminal was adopted; when it returns true the
// caller must not start a new Run.
func (a *App) adoptShellForScope(key, on, cwd string) bool {
	s := &a.shell
	if a.stopping || a.hcReconnecting || s.stateStale || s.phase != shellIdle ||
		s.closedScopes[key] {
		return false
	}
	if _, ok := s.parked[key]; ok {
		return false
	}
	hash := shellScopeLabelValue(key)
	var live, inactive *hc.Terminal
	for _, term := range a.state.Terminals {
		if term.Labels[shellLabel] != "1" || term.Labels[shellScopeLabel] != hash ||
			s.endedAddresses[term.Address] {
			continue
		}
		candidate := term
		if term.State == "live" {
			if live == nil || shellTerminalNewer(candidate, *live) {
				live = &candidate
			}
			continue
		}
		// finished, lost and removed terminals still carry the exit facts
		// or the reason the shell is gone.
		if inactive == nil || shellTerminalNewer(candidate, *inactive) {
			inactive = &candidate
		}
	}
	term := live
	if term == nil {
		term = inactive
	}
	if term == nil {
		return false
	}
	if s.parked == nil {
		s.parked = make(map[string]shellParked)
	}
	s.parked[key] = shellParkedFromTerminal(*term, on, cwd)
	a.restoreParkedShell(key)
	return true
}

// shellTerminalNewer prefers the most recently created terminal when hc
// kept duplicates of one scope. The address makes the choice deterministic.
func shellTerminalNewer(candidate, current hc.Terminal) bool {
	if candidate.CreatedMS != current.CreatedMS {
		return candidate.CreatedMS > current.CreatedMS
	}
	return candidate.Address > current.Address
}

// shellParkedFromTerminal rebuilds one scope's inactive metadata from hc's
// terminal record. The address prefix names the remote machine, like
// terminal.addresses elsewhere.
func shellParkedFromTerminal(term hc.Terminal, on, cwd string) shellParked {
	p := shellParked{
		address: term.Address,
		on:      shellAddressOn(term.Address, on),
		cwd:     term.Cwd,
	}
	if p.cwd == "" {
		p.cwd = cwd
	}
	if term.Name != nil {
		p.name = *term.Name
	}
	switch term.State {
	case "live":
		p.phase = shellLive
	case "finished":
		p.phase = shellExited
		p.exitErr = shellGoneExit(term)
	default:
		p.phase = shellFailed
		p.err = shellUnverifiedStateMessage(term.State)
	}
	return p
}

// shellAddressOn reads the machine from a remote address like box/t7.
// Local addresses have no prefix, so the target's machine is the fallback.
func shellAddressOn(address, fallback string) string {
	if i := strings.LastIndex(address, "/"); i > 0 && i < len(address)-1 {
		return address[:i]
	}
	return fallback
}

// parkActiveShell detaches the active scope without ending its terminal.
// A start in flight has no user-visible shell yet: it is cancelled and its
// own goroutine ends the terminal once hc answers. The connection and
// screen always go away with the scope; the address and state stay.
func (a *App) parkActiveShell() {
	s := &a.shell
	if s.phase == shellIdle {
		return
	}
	if s.phase != shellStarting {
		key := s.scope
		if key == "" {
			// A shell started before its scope was known still has an
			// address to keep for Stop; store it under its own target.
			key = shellScopeOf("", s.on, s.cwd)
		}
		if s.parked == nil {
			s.parked = make(map[string]shellParked)
		}
		s.parked[key] = shellParked{
			name:    s.name,
			address: s.address,
			on:      s.on,
			cwd:     s.cwd,
			phase:   s.phase,
			err:     s.err,
			exitErr: s.exitErr,
		}
	}
	a.resetShellActive()
}

// restoreParkedShell takes one scope out of the parked map. A live or
// reconnecting terminal is asked about and attached again at the normal
// size; an exited or failed one comes back with its state so the drawer
// still offers restart or retry. Anything else leaves the scope idle.
func (a *App) restoreParkedShell(key string) {
	s := &a.shell
	p, ok := s.parked[key]
	if !ok {
		return
	}
	delete(s.parked, key)
	s.name, s.address, s.on, s.cwd = p.name, p.address, p.on, p.cwd
	s.err, s.exitErr = p.err, p.exitErr
	switch p.phase {
	case shellLive, shellReconnecting:
		if p.address == "" {
			s.phase = shellFailed
			if s.err == "" {
				s.err = errShellConnectionLost.Error()
			}
			return
		}
		s.phase = shellReconnecting
		s.retries = 0
		s.connectedAt = time.Time{}
		a.startShellReconnect(s.gen, errors.New(s.err))
	case shellExited:
		s.phase = shellExited
	case shellFailed:
		s.phase = shellFailed
		if s.err == "" {
			s.err = errShellConnectionLost.Error()
		}
	default:
		// A parked starting or idle shell has nothing to resume.
		s.name, s.address, s.on, s.cwd = "", "", "", ""
		s.err, s.exitErr = "", nil
	}
}

// resetShellActive forgets the active stream and screen while leaving the
// terminal in hc alone. Generation moves first, so callbacks from the
// detached stream only meet a stale check.
func (a *App) resetShellActive() {
	s := &a.shell
	s.gen++
	if s.retryTimer != nil {
		s.retryTimer.Stop()
		s.retryTimer = nil
	}
	s.retries = 0
	s.connectedAt = time.Time{}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	a.closeShellMirrors()
	if s.screen != nil {
		_ = s.screen.Close()
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
	s.address, s.name, s.on, s.cwd = "", "", "", ""
	s.conn, s.screen = nil, nil
	s.phase = shellIdle
	s.err, s.exitErr = "", nil
}

// takeParkedShell removes one scope's parked shell. Only the active
// scope's own entry is ever taken here, by an explicit close or restart.
func (a *App) takeParkedShell(key string) (shellParked, bool) {
	s := &a.shell
	p, ok := s.parked[key]
	if ok {
		delete(s.parked, key)
	}
	return p, ok
}

// takeParkedShells empties the parked map and returns every terminal it
// held, for Stop and the hc client swap.
func (a *App) takeParkedShells() []string {
	s := &a.shell
	var addresses []string
	for key, p := range s.parked {
		if p.address != "" {
			addresses = append(addresses, p.address)
		}
		delete(s.parked, key)
	}
	return addresses
}

// closeParkedShells ends the terminals parked for a deleted chat or
// project. Their scopes can never be active again, so keeping them would
// leak terminals with nothing left to adopt them.
func (a *App) closeParkedShells(scopePrefix string) {
	s := &a.shell
	for key, p := range s.parked {
		if !strings.HasPrefix(key, scopePrefix) {
			continue
		}
		delete(s.parked, key)
		a.forgetShellTerminal(p.address)
		a.shellKillRmAsync(p.address)
	}
}

// forgetShellTerminal records a terminal an explicit action ended, so a
// stale hc projection cannot offer it to adoption, and drops it from the
// projection the UI reads.
func (a *App) forgetShellTerminal(address string) {
	if address == "" {
		return
	}
	s := &a.shell
	if s.endedAddresses == nil {
		s.endedAddresses = make(map[string]bool)
	}
	s.endedAddresses[address] = true
	delete(a.state.Terminals, address)
}

// closeShellScope marks a scope the person explicitly closed or restarted.
// Adoption must not bring back an old terminal of that scope in this app
// lifetime; a fresh launch has no such marker and may adopt normally.
func (a *App) closeShellScope(scope string) {
	if scope == "" {
		return
	}
	s := &a.shell
	if s.closedScopes == nil {
		s.closedScopes = make(map[string]bool)
	}
	s.closedScopes[scope] = true
}

// openShellPanel opens the same personal session without touching the
// inspector's worker stream. Only first use of a scope starts a shell. The
// local surface is the header tab, so opening also expands it.
func (a *App) openShellPanel() {
	a.syncShellScope()
	a.shell.open = true
	a.shell.expanded = true
	a.shell.restoreComposer = false
	a.focusShellPanel()
	a.ensureShell()
}

func (a *App) hideShellPanel() {
	a.shell.open = false
	a.shell.expanded = false
	a.shell.wantFocus = false
	a.shell.restoreComposer = true
}

// shellTabOpen reports whether the 本地 tab is expanded over the chat
// column. A remote chat's personal shell is its own drawer, never this
// machine's terminal.
func (a *App) shellTabOpen() bool {
	return a.shell.expanded && !a.chatIsRemote(a.active())
}

// syncShellSurface keeps the local tab honest about the active chat. A
// remote chat has no local tab, so an expanded terminal collapses rather
// than drawing this machine's shell over another host's conversation. A
// remote drawer does not follow into a local chat either, because a local
// chat's shell is only ever the header tab.
func (a *App) syncShellSurface() {
	if a.shell.expanded && a.chatIsRemote(a.active()) {
		a.collapseShellTab()
		return
	}
	if a.shell.open && !a.shell.expanded && !a.chatIsRemote(a.active()) {
		a.hideShellPanel()
	}
}

// expandShellTab opens the local terminal over the chat column. The
// inspector is not toggled: the view hides it while the tab is expanded,
// so its open state and tab come back untouched on collapse.
func (a *App) expandShellTab() {
	if a.shell.expanded {
		return
	}
	a.openShellPanel()
}

// collapseShellTab returns the chat column and gives the composer the
// keyboard. The shell keeps running in hc, exactly as hiding the drawer
// did before.
func (a *App) collapseShellTab() {
	a.hideShellPanel()
}

// focusShellPanel requests focus once, on the live terminal or its container
// while connecting. Clicking the composer then keeps the keyboard there.
func (a *App) focusShellPanel() {
	a.shell.wantFocus = true
}

// ensureShell starts the shell the first time the drawer is opened for a
// scope. A scope that is already starting, live, exited or failed is kept
// as it is; switching scope parks the previous shell and restores this
// scope's own state instead of replacing it.
func (a *App) ensureShell() {
	if a.stopping || a.hcReconnecting || !a.shell.open {
		return
	}
	if a.shell.phase != shellIdle {
		return
	}
	a.startShell()
}

// startShell runs a shell on the current target and attaches it in the
// background. It never holds a ui.Element.
func (a *App) startShell() {
	if a.stopping || a.hcReconnecting {
		return
	}
	// A direct caller may not have synced the scope yet; never start one
	// terminal under another scope's key.
	a.syncShellScope()
	if a.shell.phase != shellIdle {
		return
	}
	key, on, cwd := a.shellScopeKey()
	s := &a.shell
	s.scope = key
	s.gen++
	gen := s.gen
	s.on, s.cwd = on, cwd
	s.name = "jijm-shell-" + newRunID()[:4]
	s.phase = shellStarting
	s.err, s.exitErr = "", nil

	rpc := a.shellClient()
	if rpc == nil {
		s.phase = shellFailed
		s.err = errTerminalNoHC.Error()
		return
	}

	cols, rows := s.cols, s.rows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	s.cleanupMu.Lock()
	s.cleanup = ""
	s.cleanupMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	start := a.registerShellStart()

	argv := shellArgv()
	if on != "" {
		argv = remoteShellArgv()
	}
	spec := hc.RunSpec{
		Argv: argv,
		Cwd:  cwd,
		On:   on,
		Name: s.name,
		Labels: map[string]string{
			shellLabel:      "1",
			shellScopeLabel: shellScopeLabelValue(key),
		},
		NoParent: true,
	}
	attach := a.shellAttachFunc()
	newTerm := a.shellNewFunc()
	go func() {
		defer close(start.done)
		runCtx, runCancel := context.WithTimeout(ctx, shellStartTimeout)
		result, err := rpc.Run(runCtx, spec)
		runCancel()
		if err != nil {
			a.shellPost(func() { a.finishShellStart(gen, start, "", nil, nil, err) })
			return
		}
		// Record the address before any later check: a close or restart can
		// now end this terminal even if it never reaches the panel, and Stop
		// can leave it alive for the next launch to adopt.
		owner := start.setAddress(result.Address)
		if !owner {
			// A clear already took the address and is ending it.
			return
		}
		if ctx.Err() != nil {
			a.cleanupShellStart(rpc, start)
			return
		}
		conn, err := attach(ctx, result.Address, hc.AttachOptions{
			Cols: uint16(cols),
			Rows: uint16(rows),
		})
		if err != nil {
			if ctx.Err() != nil {
				a.cleanupShellStart(rpc, start)
				return
			}
			// Run succeeded: an attach failure does not end its program.
			a.shellPost(func() { a.finishShellStart(gen, start, result.Address, nil, nil, err) })
			return
		}
		screen, err := newTerm(conn, false)
		if err != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				a.cleanupShellStart(rpc, start)
				return
			}
			a.shellPost(func() { a.finishShellStart(gen, start, result.Address, nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			_ = screen.Close()
			_ = conn.Close()
			a.cleanupShellStart(rpc, start)
			return
		}
		// The first frames may have arrived before the screen existed;
		// match the size the stream actually has.
		if sizeCols, sizeRows := conn.Size(); sizeCols > 0 && sizeRows > 0 {
			screen.Resize(int(sizeCols), int(sizeRows))
		}
		a.shellPost(func() { a.finishShellStart(gen, start, result.Address, conn, screen, nil) })
	}()
}

// registerShellStart records one in-flight Run. Entries are dropped when
// they settle or when a later start sees their goroutine finished.
func (a *App) registerShellStart() *shellStart {
	s := &a.shell
	a.pruneShellStarts()
	start := &shellStart{done: make(chan struct{})}
	s.starts = append(s.starts, start)
	return start
}

// forgetShellStart drops a settled start from the in-flight list.
func (a *App) forgetShellStart(start *shellStart) {
	s := &a.shell
	for i, st := range s.starts {
		if st == start {
			s.starts = append(s.starts[:i], s.starts[i+1:]...)
			return
		}
	}
}

// pruneShellStarts keeps the in-flight list bounded without losing a
// terminal: a goroutine that returned still leaves its entry while its
// address has no owner.
func (a *App) pruneShellStarts() {
	s := &a.shell
	kept := s.starts[:0]
	for _, st := range s.starts {
		if !st.settled() {
			kept = append(kept, st)
		}
	}
	s.starts = kept
}

// takeShellStarts claims every in-flight terminal that already has an
// address. A Run still in flight keeps cleanup: its goroutine ends the
// terminal once hc answers because clearShell cancelled its context.
func (a *App) takeShellStarts() []string {
	a.pruneShellStarts()
	var addresses []string
	for _, st := range a.shell.starts {
		if address := st.takeIfStarted(); address != "" {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

// cleanupShellStart ends a cancelled start's terminal unless quit is
// preserving it for the next launch to adopt. It runs on the start's own
// goroutine and claims the address either way, so nothing ends it later.
func (a *App) cleanupShellStart(rpc shellRPC, start *shellStart) {
	address := start.take()
	if address == "" || start.preserved() {
		return
	}
	a.shellKillRmThrough(rpc, address)
}

// cleanupShellStartAsync is cleanupShellStart for a stale reply handled on
// the UI thread.
func (a *App) cleanupShellStartAsync(start *shellStart) {
	address := start.take()
	if address == "" || start.preserved() {
		return
	}
	a.shellKillRmAsync(address)
}

// waitShellStarts waits up to timeout for every start to settle. A settled
// start has completed its own cleanup, so Stop can close hc afterwards.
func (a *App) waitShellStarts(starts []*shellStart, timeout time.Duration) {
	if len(starts) == 0 {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, st := range starts {
		select {
		case <-st.done:
		case <-timer.C:
			return
		}
	}
}

// waitShellCleanup waits up to timeout for off-thread Kill/Rm work.
func (a *App) waitShellCleanup(timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		a.shell.cleanupWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// finishShellStart installs a stream only when the panel still points at
// the same generation; a late reply from a replaced shell is closed.
func (a *App) finishShellStart(gen int, start *shellStart, address string, conn terminalConn, screen terminalScreen, err error) {
	s := &a.shell
	a.forgetShellStart(start)
	if gen != s.gen {
		if screen != nil {
			_ = screen.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		// A clear normally claimed the address already; this covers a late
		// reply that arrived before the clear looked at the start list.
		// A quit-preserved start leaves its terminal for the next launch.
		a.cleanupShellStartAsync(start)
		return
	}
	start.settle()
	a.closeShellMirrors()
	s.address, s.conn, s.screen = address, conn, screen
	s.font = terminalFontState{}
	a.applyTerminalFont(screen, &s.font)
	if err != nil {
		if s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
		s.phase = shellFailed
		s.err = shellLostMessage(err)
		return
	}
	s.phase = shellLive
	s.connectedAt = time.Now()
	a.watchShellDone(gen)
}

// watchShellDone reports a shell that ended on its own, such as a person
// typing exit. A shell the panel stops is already stale by gen.
func (a *App) watchShellDone(gen int) {
	conn := a.shell.conn
	if conn == nil {
		return
	}
	go func() {
		<-conn.Done()
		err := conn.Err()
		a.shellPost(func() { a.finishShellExit(gen, err) })
	}()
}

func (a *App) finishShellExit(gen int, err error) {
	s := &a.shell
	if gen != s.gen || s.phase != shellLive {
		return
	}
	if shellExitedOnItsOwn(err) {
		s.phase = shellExited
		s.exitErr = err
		return
	}
	// The stream ended without the program's exit facts (a bare EOF, a
	// transport error, or a CLOSE with neither code nor signal). The
	// terminal may still be alive in hc, so ask before writing it off; the
	// last screen stays and the header says it is reconnecting.
	a.startShellReconnect(gen, err)
}

// shellExitedOnItsOwn reports whether err carries the program's own exit
// facts. Only the core's CLOSE with an exit code or signal proves the
// program ended; anything else may be a dropped stream over a live shell.
func shellExitedOnItsOwn(err error) bool {
	var closeErr *hc.AttachCloseError
	return errors.As(err, &closeErr) && (closeErr.ExitCode != nil || closeErr.Signal != nil)
}

// shellLostMessage names a broken stream in words a person can read. A
// transport error that says more than "the wire closed" is kept.
func shellLostMessage(err error) string {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, hc.ErrStreamClosed) {
		return errShellConnectionLost.Error()
	}
	if msg := strings.TrimSpace(err.Error()); msg != "" && msg != "EOF" {
		return msg
	}
	return errShellConnectionLost.Error()
}

// startShellReconnect resumes the same address. Repeated short-lived streams
// spend one budget; a broken connection never authorizes ending the program.
func (a *App) startShellReconnect(gen int, err error) {
	s := &a.shell
	if gen != s.gen {
		return
	}
	if !s.connectedAt.IsZero() && time.Since(s.connectedAt) >= shellStableConnection {
		s.retries = 0
	}
	s.connectedAt = time.Time{}
	s.gen++
	gen = s.gen
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	// The stream is over; let it go but keep the screen, so the person still
	// sees their output while the panel reconnects.
	if s.conn != nil {
		closeTerminalConn(s.conn)
		s.conn = nil
	}
	s.err = shellLostMessage(err)
	s.phase = shellReconnecting
	a.scheduleShellReattach(gen)
}

// scheduleShellReattach waits one backoff step before asking hc again, or
// gives up when the budget is spent. It never blocks the UI thread.
func (a *App) scheduleShellReattach(gen int) {
	s := &a.shell
	if gen != s.gen || s.phase != shellReconnecting {
		return
	}
	if s.retries >= len(shellReconnectDelays) {
		// Keep the session and offer a manual reattach after the bounded
		// episode. Failure to reach hc is not permission to restart it.
		s.phase = shellFailed
		return
	}
	delay := shellReconnectDelays[s.retries]
	s.retries++
	s.retryTimer = time.AfterFunc(delay, func() {
		a.shellPost(func() { a.shellReattachFired(gen) })
	})
}

// shellReattachFired runs one scheduled attempt on the UI thread. A callback
// from a shell the panel already left is dropped by the generation check.
func (a *App) shellReattachFired(gen int) {
	s := &a.shell
	if gen != s.gen || s.phase != shellReconnecting {
		return
	}
	s.retryTimer = nil
	a.reattachShell(gen)
}

// reattachShell asks hc whether the terminal is still live and, if it is,
// attaches the same address again at the last laid-out size. Both steps run
// in the background; their results come back through shellPost.
func (a *App) reattachShell(gen int) {
	s := &a.shell
	address := s.address
	if address == "" {
		s.phase = shellFailed
		s.err = errShellConnectionLost.Error()
		return
	}
	rpc := a.shellClient()
	if rpc == nil {
		s.phase = shellFailed
		s.err = errTerminalNoHC.Error()
		return
	}
	cols, rows := s.cols, s.rows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	attach := a.shellAttachFunc()
	newTerm := a.shellNewFunc()
	go func() {
		getCtx, getCancel := context.WithTimeout(ctx, shellGetTimeout)
		term, err := rpc.Get(getCtx, address)
		getCancel()
		if ctx.Err() != nil {
			// close, restart, stop or an hc reconnect moved the panel on.
			return
		}
		if err != nil {
			if isNotFound(err) {
				a.shellPost(func() { a.finishShellGone(gen, hc.Terminal{}) })
				return
			}
			a.shellPost(func() { a.finishShellReattachFailure(gen, err) })
			return
		}
		if term.State != "live" {
			a.shellPost(func() { a.finishShellGone(gen, term) })
			return
		}
		conn, err := attach(ctx, address, hc.AttachOptions{
			Cols: uint16(cols),
			Rows: uint16(rows),
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.shellPost(func() { a.finishShellReattachFailure(gen, err) })
			return
		}
		screen, err := newTerm(conn, false)
		if err != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				return
			}
			a.shellPost(func() { a.finishShellReattachFailure(gen, err) })
			return
		}
		if ctx.Err() != nil {
			// The panel moved on while this stream was opening: close what
			// was built rather than leak it.
			_ = screen.Close()
			_ = conn.Close()
			return
		}
		// The reattached stream may report a different size than the one we
		// asked for; match what it has, like the first attach does.
		if sizeCols, sizeRows := conn.Size(); sizeCols > 0 && sizeRows > 0 {
			screen.Resize(int(sizeCols), int(sizeRows))
		}
		a.shellPost(func() { a.finishShellReattach(gen, conn, screen) })
	}()
}

// finishShellReattach installs the reattached stream when the panel is still
// on the same generation. A stream that arrives late is closed, never shown.
func (a *App) finishShellReattach(gen int, conn terminalConn, screen terminalScreen) {
	s := &a.shell
	if gen != s.gen || s.phase != shellReconnecting {
		if screen != nil {
			_ = screen.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	// The old screen showed the dropped stream. Replace it with the one that
	// speaks for the same terminal; address, name, target and cwd are kept.
	a.closeShellMirrors()
	if s.screen != nil {
		_ = s.screen.Close()
	}
	s.conn, s.screen = conn, screen
	s.font = terminalFontState{}
	a.applyTerminalFont(screen, &s.font)
	s.phase = shellLive
	s.err, s.exitErr = "", nil
	s.connectedAt = time.Now()
	s.retryTimer = nil
	a.watchShellDone(gen)
}

// finishShellReattachFailure spends one attempt of the episode. The panel
// stays in the reconnecting state, with the last screen still shown.
func (a *App) finishShellReattachFailure(gen int, err error) {
	s := &a.shell
	if gen != s.gen || s.phase != shellReconnecting {
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.err = shellLostMessage(err)
	a.scheduleShellReattach(gen)
}

// finishShellGone distinguishes a finished program from a missing or lost
// record. Only the finished record proves the shell ended while disconnected.
func (a *App) finishShellGone(gen int, term hc.Terminal) {
	s := &a.shell
	if gen != s.gen || s.phase != shellReconnecting {
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if term.State != "finished" && term.ExitCode == nil {
		s.phase = shellFailed
		s.err = shellUnverifiedStateMessage(term.State)
		return
	}
	s.phase = shellExited
	s.exitErr = shellGoneExit(term)
}

// shellUnverifiedStateMessage names a terminal whose state does not prove
// the program ended. It is used both when a reattach finds it gone and when
// an older terminal is adopted from hc's record.
func shellUnverifiedStateMessage(state string) string {
	msg := "连接已断开，终端状态无法确认"
	if state != "" {
		msg += " (" + state + ")"
	}
	return msg
}

// shellGoneExit recovers the exit facts hc reports for a finished terminal.
// Without any, the summary names the lost connection rather than inventing
// an exit code.
func shellGoneExit(term hc.Terminal) error {
	if term.ExitCode == nil {
		return errShellConnectionLost
	}
	reason := ""
	if term.Reason != nil {
		reason = *term.Reason
	}
	return &hc.AttachCloseError{Reason: reason, ExitCode: term.ExitCode}
}

// clearShell closes the stream and the emulator, invalidates results in
// flight and forgets the active shell, returning the live address to end in
// hc. A pending start is cancelled; its goroutine ends its own terminal
// when hc answers. A pending reattach is cancelled the same way: the
// generation bump drops its callback and its context ends a stream that
// still opens. The last layout size is kept for the next start, and parked
// scopes are untouched.
func (a *App) clearShell() string {
	address := a.shell.address
	a.resetShellActive()
	return address
}

// closeShell ends and removes the active scope's shell, leaving the drawer
// empty without touching any other scope. It also claims the address of a
// start that hc has already answered but the panel has not installed.
func (a *App) closeShell() {
	a.syncShellScope()
	scope := a.shell.scope
	a.closeShellScope(scope)
	var parked string
	if p, ok := a.takeParkedShell(scope); ok {
		parked = p.address
	}
	address := a.clearShell()
	addresses := a.takeShellStarts()
	if address != "" {
		addresses = append(addresses, address)
	}
	if parked != "" {
		addresses = append(addresses, parked)
	}
	for _, pending := range addresses {
		a.forgetShellTerminal(pending)
		a.shellKillRmAsync(pending)
	}
}

// retryShell reconnects the active scope's retained address. Only a start
// that never created a terminal needs another Run; restart remains a
// separate explicit action, and other scopes are never touched.
func (a *App) retryShell() {
	a.syncShellScope()
	s := &a.shell
	if a.stopping || a.hcReconnecting || s.phase != shellFailed {
		return
	}
	s.wantFocus = s.open
	if s.address == "" {
		s.phase = shellIdle
		a.startShell()
		return
	}
	s.retries = 0
	a.startShellReconnect(s.gen, errors.New(s.err))
}

// restartShell ends and removes the active scope's shell, then starts a new
// one on the current target. The old address is gone before the new Run
// begins; parked scopes keep running.
func (a *App) restartShell() {
	// A restart during the client swap would leave the panel starting a
	// shell on a client that is being closed.
	if a.stopping || a.hcReconnecting {
		return
	}
	a.syncShellScope()
	a.closeShellScope(a.shell.scope)
	old := a.clearShell()
	olds := a.takeShellStarts()
	if p, ok := a.takeParkedShell(a.shell.scope); ok && p.address != "" {
		olds = append(olds, p.address)
	}
	if old != "" {
		olds = append(olds, old)
	}
	for _, address := range olds {
		a.forgetShellTerminal(address)
	}
	on, cwd := a.shellTarget()
	s := &a.shell
	s.gen++
	gen := s.gen
	s.on, s.cwd = on, cwd
	s.phase = shellStarting
	s.err, s.exitErr = "", nil
	s.wantFocus = s.open

	if a.shellClient() == nil {
		for _, address := range olds {
			a.shellKillRmAsync(address)
		}
		s.phase = shellFailed
		s.err = errTerminalNoHC.Error()
		return
	}
	rpc := a.shellClient()
	s.cleanupWG.Add(1)
	go func() {
		defer s.cleanupWG.Done()
		for _, address := range olds {
			a.shellKillRmThrough(rpc, address)
		}
		a.shellPost(func() {
			if s.gen != gen || a.stopping {
				return
			}
			s.phase = shellIdle
			a.startShell()
		})
	}()
}

// stopShell detaches every local stream and forgets the in-memory shell
// state, but deliberately leaves the terminals running in hc: they are
// NoParent and carry the scope label, so the next launch adopts them. A
// start still in flight is preserved too; if hc answers during quit its
// terminal stays alive for adoption instead of being killed. Waiting for
// the starts keeps hc open until they have observed the cancellation.
func (a *App) stopShell() {
	s := &a.shell
	starts := append([]*shellStart(nil), s.starts...)
	for _, start := range starts {
		start.keepAlive()
	}
	a.clearShell()
	s.parked = nil
	s.closedScopes = nil
	s.endedAddresses = nil

	// A Run gets shellStartTimeout; wait for it plus the cleanup budget so
	// its goroutine has preserved its address before hc closes. Explicit
	// closes already in flight still finish through their captured client.
	a.waitShellStarts(starts, shellStartTimeout+shellStopTimeout)
	a.waitShellCleanup(shellStopTimeout)
}

// shellKillRm hangs up the shell's program, then removes the finished
// terminal. Each RPC has its own deadline; an Rm that raced the program's
// exit is retried once. Failures are recorded on the panel rather than
// silently dropped.
func (a *App) shellKillRm(address string) {
	a.shellKillRmThrough(a.shellClient(), address)
}

// shellKillRmThrough is shellKillRm on a client captured earlier. A
// reconnect uses it so the old terminal is ended through the old client
// even after a.hc has moved on.
func (a *App) shellKillRmThrough(rpc shellRPC, address string) {
	if rpc == nil || address == "" {
		return
	}
	killCtx, killCancel := context.WithTimeout(context.Background(), shellKillTimeout)
	_, killErr := rpc.Kill(killCtx, address)
	killCancel()
	if killErr != nil {
		a.noteShellCleanup("kill", address, killErr)
	}

	if a.shellRmOnce(rpc, address) == nil {
		return
	}
	// Rm can lose a race with the program's exit; give it a moment and try
	// once more before recording the failure.
	time.Sleep(shellRmRetryWait)
	if err := a.shellRmOnce(rpc, address); err != nil {
		a.noteShellCleanup("rm", address, err)
	}
}

func (a *App) shellRmOnce(rpc shellRPC, address string) error {
	ctx, cancel := context.WithTimeout(context.Background(), shellRmTimeout)
	defer cancel()
	_, err := rpc.Rm(ctx, address)
	return err
}

// noteShellCleanup records the last cleanup failure for the panel's header.
func (a *App) noteShellCleanup(step, address string, err error) {
	if err == nil {
		return
	}
	msg := step + " " + address + ": " + err.Error()
	s := &a.shell
	s.cleanupMu.Lock()
	if s.cleanup == "" {
		s.cleanup = msg
	} else if !strings.Contains(s.cleanup, msg) {
		// Keep the Kill failure when Rm also fails, and do not stack the
		// same message on repeated attempts.
		s.cleanup += "; " + msg
	}
	s.cleanupMu.Unlock()
}

// shellCleanupError is the last cleanup failure, if any.
func (a *App) shellCleanupError() string {
	s := &a.shell
	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()
	return s.cleanup
}

// shellKillRmAsync is shellKillRm off the UI thread, for tab actions. Its
// work is tracked so App.Stop can wait for it before closing hc.
func (a *App) shellKillRmAsync(address string) {
	if address == "" {
		return
	}
	rpc := a.shellClient()
	a.shell.cleanupWG.Add(1)
	go func() {
		defer a.shell.cleanupWG.Done()
		a.shellKillRmThrough(rpc, address)
	}()
}

// shellBody is the local shell's live surface: the emulator when it runs,
// and the state that explains a start, failure or exit otherwise.
func (a *App) shellBody(c *ui.Context) {
	s := &a.shell
	switch s.phase {
	case shellStarting:
		a.shellLoadingState(c)
	case shellFailed:
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			a.shellScreen(c, false)
			a.shellFailedState(c)
		})
	case shellLive:
		a.shellScreen(c, true)
	case shellReconnecting:
		// Keep the last screen: it is still the person's output. The header
		// spinner is the state, and no keys are claimed while the stream is
		// down, so typing cannot look as if it reached the shell.
		a.shellScreen(c, false)
	case shellExited:
		ui.Column(c).Grow(1).Children(func() {
			a.shellScreen(c, false)
			a.shellExitState(c)
		})
	default:
		a.shellEmptyState(c)
	}
}

func (a *App) shellScreen(c *ui.Context, focus bool) {
	s := &a.shell
	if s.screen == nil {
		return
	}
	a.applyTerminalFont(s.screen, &s.font)
	ui.Column(c).Grow(1).Children(func() {
		view := s.screen.View(c).Fill()
		if focus {
			// Reopening explicitly takes focus even if the view's identity
			// survived; spend the request once so later clicks keep focus.
			if s.wantFocus {
				view.Focus()
				s.wantFocus = false
			}
		}
	})
	// The view laid the terminal out in the last frame; keep that size for
	// the next start.
	if cols, rows := s.screen.Size(); cols > 0 && rows > 0 {
		s.cols, s.rows = cols, rows
	}
}

// shellExitSummary says how the shell ended. "ok" marks a clean exit.
func shellExitSummary(err error) (text string, ok bool) {
	if err == nil {
		return "退出码 0", true
	}
	var closeErr *hc.AttachCloseError
	if errors.As(err, &closeErr) {
		if closeErr.ExitCode != nil {
			code := *closeErr.ExitCode
			return "退出码 " + strconv.Itoa(int(code)), code == 0
		}
		if closeErr.Signal != nil {
			return "信号 " + strconv.Itoa(int(*closeErr.Signal)), false
		}
	}
	return err.Error(), false
}

func (a *App) shellExitState(c *ui.Context) {
	t := c.Theme()
	s := &a.shell
	text, ok := shellExitSummary(s.exitErr)
	color := t.Danger
	ic := iconAlert
	if ok {
		color, ic = t.Success, iconCheck
	}
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).
		BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		ui.Text(c, text).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(color).
			SingleLine().Grow(1).Tooltip(text)
		iconButton(c, iconRefresh, "restart shell", "重启", false, a.restartShell)
	})
}

func (a *App) shellLoadingState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		a.spinner(c, "shell", t.TextMuted)
	})
}

func (a *App) shellFailedState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, a.shell.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.shell.err)
		iconButton(c, iconRefresh, "retry shell", "重连原会话", a.stopping || a.hcReconnecting, a.retryShell)
	})
}

func (a *App) shellEmptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Children(func() {
		ui.Icon(c, iconPrompt).FontSize(26).TextColor(t.TextMuted).
			Label("no shell").Tooltip("自己的终端")
		iconButton(c, iconRefresh, "start shell", "启动", a.stopping, a.restartShell)
	})
}
