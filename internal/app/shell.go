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

// The Shell tab is the person's own terminal, started through hc on the
// inspector's current target. Unlike a worker's Terminal tab it outlives
// tab switches and selection changes: only its own restart or close ends
// it, and App.Stop ends it with the window so no shell is left behind.
const (
	shellStartTimeout = 60 * time.Second
	// Kill and Rm get their own deadlines: one slow call must not starve the
	// other. Rm can lose a race with the program's exit, so it is retried
	// once after a short wait.
	shellKillTimeout = 3 * time.Second
	shellRmTimeout   = 3 * time.Second
	shellRmRetryWait = 200 * time.Millisecond
	shellLabel       = "jijm.shell"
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

// shellRPC is the part of *hc.Client the Shell panel uses. It is an
// interface so tests can run without a connection.
type shellRPC interface {
	Run(ctx context.Context, spec hc.RunSpec) (hc.RunResult, error)
	Get(ctx context.Context, address string) (hc.Terminal, error)
	Kill(ctx context.Context, address string) (hc.Terminal, error)
	Rm(ctx context.Context, address string) (hc.RemoveResult, error)
}

// shellStart is one Run in flight. Run's address is recorded as soon as hc
// answers, before the panel installs it, so a close, restart or Stop can
// end the terminal even when the panel's generation has already moved on.
// Exactly one owner takes the address for cleanup.
type shellStart struct {
	mu      sync.Mutex
	address string
	claimed bool
	done    chan struct{}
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

// shellPanelState is the Shell tab's plain data. It lives on the UI
// thread; the background Run/attach hands results back through post. gen
// invalidates results from a shell the panel has already left.
type shellPanelState struct {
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
	cancel context.CancelFunc

	// starts are the Runs that have not settled yet. They are registered on
	// the UI thread and finish on their own goroutine; a close or Stop uses
	// them to end a terminal the panel does not have an address for.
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
	retries    int
	retryTimer *time.Timer

	// wantFocus asks the live screen to take the keyboard once it is
	// drawn. AutoFocus only fires on the frame an element is born, and the
	// shell shares its inspector slot with the Terminal tab's view, so a
	// tab switch back would otherwise leave the keys nowhere.
	wantFocus bool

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
	return func(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
		if a.hc == nil {
			return nil, errTerminalNoHC
		}
		return a.hc.Attach(ctx, address, opts)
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

// openShellPanel opens the inspector on the Shell tab and starts the
// person's shell on first use. It is the composer's entry to the same
// panel the tab row shows; the shell keeps running while the tab or the
// inspector is closed.
func (a *App) openShellPanel() {
	if a.shellClient() == nil {
		return
	}
	a.git.open = true
	a.selectInspectorTab(inspectorShell)
	// The tab may already be Shell while the inspector was closed, in
	// which case selectInspectorTab has nothing to switch.
	a.ensureShell()
}

// focusShellPanel asks the live screen to take the keyboard when it is
// next drawn, as opening the tab or its composer entry means to type there.
// Only a screen already drawn can spend the request on the next frame: a
// shell that is still starting gets the keyboard from AutoFocus when its
// screen is born. Queueing the request before that would let it outlive a
// click on the composer while the shell starts.
func (a *App) focusShellPanel() {
	if a.shell.phase != shellLive || a.shell.screen == nil {
		return
	}
	a.shell.wantFocus = true
}

// ensureShell starts the shell the first time the Shell tab is opened. A
// shell that is already starting, live, exited or failed is kept as it
// is; switching runs or projects never replaces it.
func (a *App) ensureShell() {
	if a.stopping || a.hcReconnecting || !a.git.open || a.inspector.tab != inspectorShell {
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
	if a.stopping || a.hcReconnecting || a.shell.phase != shellIdle {
		return
	}
	on, cwd := a.shellTarget()
	s := &a.shell
	s.gen++
	gen := s.gen
	s.on, s.cwd = on, cwd
	s.name = "jijm-shell-" + newRunID()[:4]
	s.phase = shellStarting
	s.err, s.exitErr = "", nil
	// The start replaces the screen, so the new one is born on its first
	// drawn frame and AutoFocus takes the keyboard there. A queued request
	// would survive the starting frames and could fire after the person
	// has clicked into the composer.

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
		Argv:     argv,
		Cwd:      cwd,
		On:       on,
		Name:     s.name,
		Labels:   map[string]string{shellLabel: "1"},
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
		// Record the address before any later check: a close, restart or
		// Stop can now end this terminal even if it never reaches the panel.
		owner := start.setAddress(result.Address)
		if !owner {
			// A clear already took the address and is ending it.
			return
		}
		if ctx.Err() != nil {
			if address := start.take(); address != "" {
				a.shellKillRmThrough(rpc, address)
			}
			return
		}
		conn, err := attach(ctx, result.Address, hc.AttachOptions{
			Cols: uint16(cols),
			Rows: uint16(rows),
		})
		if err != nil {
			if address := start.take(); address != "" {
				a.shellKillRmThrough(rpc, address)
			}
			a.shellPost(func() { a.finishShellStart(gen, start, "", nil, nil, err) })
			return
		}
		screen, err := newTerm(conn, false)
		if err != nil {
			_ = conn.Close()
			if address := start.take(); address != "" {
				a.shellKillRmThrough(rpc, address)
			}
			a.shellPost(func() { a.finishShellStart(gen, start, "", nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			_ = screen.Close()
			_ = conn.Close()
			if address := start.take(); address != "" {
				a.shellKillRmThrough(rpc, address)
			}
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
		if address := start.take(); address != "" {
			a.shellKillRmAsync(address)
		}
		return
	}
	if err != nil {
		start.settle()
		s.phase = shellFailed
		s.err = err.Error()
		return
	}
	start.settle()
	s.address, s.conn, s.screen = address, conn, screen
	s.phase = shellLive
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

// startShellReconnect begins one reconnect episode for the same address. A
// broken stream is not a reason to end the terminal: only close, restart,
// stop or an hc reconnect may Kill/Rm it.
func (a *App) startShellReconnect(gen int, err error) {
	s := &a.shell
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
	s.retries = 0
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
		// hc never said whether the terminal survived. Do not show a stale
		// screen with no way forward: offer a restart, with the connection
		// named as lost rather than a bare EOF.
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
	if s.screen != nil {
		_ = s.screen.Close()
	}
	s.conn, s.screen = conn, screen
	s.phase = shellLive
	s.err, s.exitErr = "", nil
	s.retries = 0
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
	s.err = shellLostMessage(err)
	a.scheduleShellReattach(gen)
}

// finishShellGone handles hc saying the terminal is no longer live. The
// program ended while the stream was down, so there is no CLOSE to carry its
// facts; a finished terminal may still report them, and the summary prefers
// them over a bare "EOF".
func (a *App) finishShellGone(gen int, term hc.Terminal) {
	s := &a.shell
	if gen != s.gen || s.phase != shellReconnecting {
		return
	}
	s.phase = shellExited
	s.exitErr = shellGoneExit(term)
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
// flight and forgets the shell, returning the live address to end in hc.
// A pending start is cancelled; its goroutine ends its own terminal when
// hc answers. A pending reattach is cancelled the same way: the generation
// bump drops its callback and its context ends a stream that still opens.
// The last layout size is kept for the next start.
func (a *App) clearShell() string {
	s := &a.shell
	address := s.address
	s.gen++
	if s.retryTimer != nil {
		s.retryTimer.Stop()
		s.retryTimer = nil
	}
	s.retries = 0
	if s.cancel != nil {
		s.cancel()
	}
	if s.screen != nil {
		_ = s.screen.Close()
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
	s.address, s.name, s.on, s.cwd = "", "", "", ""
	s.conn, s.screen, s.cancel = nil, nil, nil
	s.phase = shellIdle
	s.err, s.exitErr = "", nil
	return address
}

// closeShell ends and removes the shell, leaving the tab empty. It also
// claims the address of a start that hc has already answered but the panel
// has not installed.
func (a *App) closeShell() {
	address := a.clearShell()
	addresses := a.takeShellStarts()
	a.shellKillRmAsync(address)
	for _, pending := range addresses {
		a.shellKillRmAsync(pending)
	}
}

// restartShell ends and removes the shell, then starts a new one on the
// current target. The old address is gone before the new Run begins.
func (a *App) restartShell() {
	// A restart during the client swap would leave the panel starting a
	// shell on a client that is being closed.
	if a.stopping || a.hcReconnecting {
		return
	}
	old := a.clearShell()
	olds := a.takeShellStarts()
	if old != "" {
		olds = append(olds, old)
	}
	on, cwd := a.shellTarget()
	s := &a.shell
	s.gen++
	gen := s.gen
	s.on, s.cwd = on, cwd
	s.phase = shellStarting
	s.err, s.exitErr = "", nil

	if a.shellClient() == nil {
		for _, address := range olds {
			a.shellKillRmAsync(address)
		}
		s.phase = shellFailed
		s.err = errTerminalNoHC.Error()
		return
	}
	s.cleanupWG.Add(1)
	go func() {
		defer s.cleanupWG.Done()
		for _, address := range olds {
			a.shellKillRm(address)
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

// stopShell ends and removes the shell with the window. It cancels pending
// starts, waits for them to finish their own Kill/Rm, then ends any live
// address synchronously before Stop closes the RPC connection.
func (a *App) stopShell() {
	address := a.clearShell()
	starts := append([]*shellStart(nil), a.shell.starts...)
	addresses := a.takeShellStarts()
	if address != "" {
		addresses = append(addresses, address)
	}

	// A Run gets shellStartTimeout; wait for it plus the cleanup budget. An
	// address that arrives after Stop cancelled the panel can then still be
	// killed through hc before it closes.
	a.waitShellStarts(starts, shellStartTimeout+shellStopTimeout)
	// A start that answered while we waited either ended itself or left an
	// address for us; collect the latter.
	addresses = append(addresses, a.takeShellStarts()...)
	for _, pending := range addresses {
		a.shellKillRm(pending)
	}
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
	a.shell.cleanupWG.Add(1)
	go func() {
		defer a.shell.cleanupWG.Done()
		a.shellKillRm(address)
	}()
}

// shellPanelView is the Shell tab: one header row, then the live screen
// or the current state.
func (a *App) shellPanelView(c *ui.Context) {
	a.shellHeader(c)
	s := &a.shell
	switch s.phase {
	case shellStarting:
		a.shellLoadingState(c)
	case shellFailed:
		a.shellFailedState(c)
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
	ui.Column(c).Grow(1).Children(func() {
		view := s.screen.View(c).Fill()
		if focus {
			view.AutoFocus()
			// The element may keep the identity of the view that last
			// held this inspector slot (the Terminal tab's), in which
			// case it is not born now and AutoFocus does nothing. The
			// panel is built last in the frame, so taking it once wins.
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

func (a *App) shellHeader(c *ui.Context) {
	t := c.Theme()
	s := &a.shell
	host := s.on
	if host == "" {
		host = "local"
	}
	cwd := s.cwd
	if cwd == "" {
		cwd = a.cwd
	}
	if cwd == "" {
		cwd = "~"
	}
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconPrompt).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, host+"  "+cwd).Font("monospace").FontSize(11).
			SingleLine().Grow(1).Tooltip(cwd)
		switch s.phase {
		case shellStarting:
			a.spinner(c, "shell", t.TextMuted)
		case shellReconnecting:
			// The warning color says the stream is down, not merely busy:
			// keys typed at the screen are not reaching the shell.
			ic := ui.Icon(c, iconLoader).FontSize(13).TextColor(t.Warning).
				Tooltip(s.err)
			ic.Rotate(ic.Loop("shell", time.Second, ui.Linear) * 360)
		case shellLive:
			ui.Icon(c, iconDot).FontSize(6).TextColor(t.Success).Tooltip("已连接")
		case shellExited:
			text, ok := shellExitSummary(s.exitErr)
			color := t.Danger
			if ok {
				color = t.Success
			}
			ui.Icon(c, iconAlert).FontSize(12).TextColor(color).Tooltip(text)
		}
		// A failure to end an old terminal is shown, not silently dropped.
		if msg := a.shellCleanupError(); msg != "" {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).Tooltip(msg)
		}
		// Restart may cancel a start still in flight; closeShell does the
		// same, and both guarantee the old terminal is ended.
		iconButton(c, iconRefresh, "restart shell", "重启", a.stopping, a.restartShell)
		iconButton(c, iconEsc, "close shell", "关闭", a.stopping ||
			s.phase == shellIdle, a.closeShell)
	})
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
		BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		ui.Text(c, text).Font("monospace").FontSize(11).TextColor(color).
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
		ui.Text(c, a.shell.err).FontSize(11).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.shell.err)
		iconButton(c, iconRefresh, "retry shell", "重试", false, a.restartShell)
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
