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

	"jijm/internal/hc"
)

// The person's own terminals, started through hc and owned by the sidebar
// list (terminals.go). A terminal is not tied to a chat or a project: it runs
// on the machine and in the directory it was started in, keeps running while
// the person reads a conversation or a bot page, and survives quitting jijm
// because it is NoParent and carries the terminal label, so the next launch
// adopts it from hc's own record.
//
// Only the selected terminal holds an attach stream and an emulator; the
// others are exactly an address plus its state in hc. Selecting one detaches
// the previous stream (the program keeps running) and attaches the new one at
// the size the page lays out.
const (
	shellStartTimeout = 60 * time.Second
	// Kill and Rm get their own deadlines: one slow call must not starve the
	// other. Rm can lose a race with the program's exit, so it is retried
	// once after a short wait.
	shellKillTimeout = 3 * time.Second
	shellRmTimeout   = 3 * time.Second
	shellRmRetryWait = 200 * time.Millisecond
	// shellLabel marks a terminal an earlier build started for one chat or
	// project scope. It is adopted once as an ordinary terminal; new
	// terminals never carry it.
	shellLabel      = "jijm.shell"
	shellScopeLabel = "jijm.shell.scope"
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

// shellRPC is the part of *hc.Client the terminal list uses. It is an
// interface so tests can run without a connection.
type shellRPC interface {
	Run(ctx context.Context, spec hc.RunSpec) (hc.RunResult, error)
	Get(ctx context.Context, address string) (hc.Terminal, error)
	Kill(ctx context.Context, address string) (hc.Terminal, error)
	Rm(ctx context.Context, address string) (hc.RemoveResult, error)
}

// shellStart is one Run in flight. Run's address is recorded as soon as hc
// answers, before the list installs it, so a close or restart can end the
// terminal even when the row has already moved on; Stop instead preserves it
// for the next launch. Exactly one owner takes the address for cleanup.
type shellStart struct {
	mu      sync.Mutex
	address string
	claimed bool
	// preserve keeps the terminal alive when the start is cancelled during
	// App.Stop: hc keeps it for the next launch to adopt by its label.
	preserve bool
	// abandon marks a start whose row was closed: the terminal it creates must
	// be ended even when hc answers after the row is gone.
	abandon bool
	// cancel ends the attach attempt (never the Run). A page that leaves while
	// a start is in flight stops waiting for a stream without ending the
	// program.
	cancel context.CancelFunc
	done   chan struct{}
}

// abandonStart marks this start's terminal as one to end. It also drops the
// attach attempt, so a stream is never opened for a row that is gone.
func (st *shellStart) abandonStart() {
	st.mu.Lock()
	st.abandon = true
	cancel := st.cancel
	st.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// abandoned reports whether the row that owned this start was closed.
func (st *shellStart) abandoned() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.abandon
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
// what a clear or a close uses: it must not steal cleanup from a Run still
// in flight.
func (st *shellStart) takeIfStarted() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.claimed || st.address == "" {
		return ""
	}
	st.claimed = true
	return st.address
}

// settle marks an installed start as done; the live terminal owns cleanup
// now.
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

// shellRuntime is the part of the terminal list that outlives any one
// terminal: the seams, the Runs still in flight, the last laid-out size, the
// mirrors a paired client attaches, and the cleanup the UI thread and the
// background hands back and forth.
type shellRuntime struct {
	// starts are the Runs that have not settled yet. They are registered on
	// the UI thread and finish on their own goroutine; a close uses them to
	// end a terminal the list has no address for, and Stop waits for them so
	// quit leaves the terminal they created for adoption.
	starts []*shellStart
	// cleanupMu guards cleanup, which is written by background cleanup even
	// after Stop has taken the UI thread away.
	cleanupMu sync.Mutex
	cleanup   string
	// cleanupWG tracks off-thread Kill/Rm work so Stop can wait for it
	// before hc.Close.
	cleanupWG sync.WaitGroup

	// cols and rows are the last size the page actually laid out at, so a
	// restart and a reattach keep the screen the size the person sees.
	cols, rows int

	// mirrors are the attached clients' mirrors of the selected screen,
	// keyed by the remote connection id that asked for one. They live and die
	// with the screen.
	mirrors map[string]terminalMirror

	// font is the font state already applied to the selected screen.
	font terminalFontState

	// wantFocus asks the live screen to take the keyboard once when the page
	// opens, including when its element already exists.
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
	// The page draws with the inspector's emulator settings: the same
	// scrollback and the same light/dark theme pair.
	return appTerminalScreen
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

// remoteShellArgv lets a remote machine resolve its own login shell. The
// local $SHELL is a path on this machine, so sending it would fail there or
// start the wrong program.
func remoteShellArgv() []string {
	return []string{"sh", "-lc", `exec "${SHELL:-/bin/sh}" -l`}
}

// shellSize is the grid a start or a reattach asks for: the size the page
// last laid out, or the default before its first frame.
func (a *App) shellSize() (cols, rows int) {
	cols, rows = a.shell.cols, a.shell.rows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	return cols, rows
}

// startShell runs a login shell for one list entry and, while its page is on
// view, attaches it. It never holds a ui.Element.
//
// The Run is not tied to the page: leaving the page cancels only the attach
// attempt, and the terminal it created is recorded when hc answers. Only a
// close, a restart or quit decides to end a program.
func (a *App) startShell(item *terminalItem) {
	if item == nil || a.stopping || a.hcReconnecting {
		return
	}
	rpc := a.shellClient()
	item.startGen++
	gen := item.startGen
	item.address = ""
	item.phase = shellStarting
	item.err, item.exitErr = "", nil
	if rpc == nil {
		item.phase = shellFailed
		item.err = errTerminalNoHC.Error()
		return
	}
	a.shell.cleanupMu.Lock()
	a.shell.cleanup = ""
	a.shell.cleanupMu.Unlock()

	// ctx ends the attach attempt, never the Run: a page that leaves while a
	// terminal starts closes no program.
	ctx, cancel := context.WithCancel(context.Background())
	item.cancel = cancel
	start := a.registerShellStart()
	start.mu.Lock()
	start.cancel = cancel
	start.mu.Unlock()
	item.start = start

	argv := shellArgv()
	if item.host != "" && item.host != "local" {
		argv = remoteShellArgv()
	}
	on := item.host
	if on == "local" {
		on = ""
	}
	cols, rows := a.shellSize()
	// hc refuses the display name (and any name shaped like an address), so
	// the Run gets the row's own ASCII name. A restart keeps it; a row from
	// an earlier build or a test literal that has none gets one now.
	if !hc.ValidName(item.hcName) {
		item.hcName = a.nextTerminalHcName()
	}
	labels := map[string]string{
		terminalLabel:       "1",
		terminalNameLabel:   item.label,
		terminalHCNameLabel: item.hcName,
	}
	if pid := strings.TrimSpace(item.projectID); pid != "" {
		labels[terminalProjectLabel] = pid
	}
	if presetID := strings.TrimSpace(item.presetID); presetID != "" {
		labels[terminalPresetLabel] = presetID
	}
	launchCmd := strings.TrimSpace(item.launchCommand)
	spec := hc.RunSpec{
		Argv:     argv,
		Cwd:      item.cwd,
		On:       on,
		Name:     item.hcName,
		Labels:   labels,
		NoParent: true,
	}
	attach := a.shellAttachFunc()
	newTerm := a.shellNewFunc()
	observe := item.observe
	go func() {
		defer close(start.done)
		// The Run has its own deadline, not the page's: leaving the page must
		// not cancel a program that hc is already starting.
		runCtx, runCancel := context.WithTimeout(context.Background(), shellStartTimeout)
		result, err := rpc.Run(runCtx, spec)
		runCancel()
		if err != nil {
			a.shellPost(func() { a.finishShellStart(item, gen, start, "", nil, nil, err) })
			return
		}
		// Record the address before any later check: a close or restart can
		// now end this terminal even if it never reaches the row, and Stop
		// can leave it alive for the next launch to adopt.
		owner := start.setAddress(result.Address)
		if !owner {
			// A close already took the address and is ending it.
			return
		}
		if start.abandoned() {
			a.cleanupShellStart(rpc, start)
			return
		}
		if launchCmd != "" {
			a.sendTerminalLaunchCommand(result.Address, launchCmd)
		}
		if ctx.Err() != nil {
			// The page left while the Run was in flight. The program runs;
			// the row records it without a stream.
			address := result.Address
			a.shellPost(func() { a.finishShellStart(item, gen, start, address, nil, nil, nil) })
			return
		}
		conn, err := attach(ctx, result.Address, hc.AttachOptions{
			Cols:    uint16(cols),
			Rows:    uint16(rows),
			Observe: observe,
		})
		if err != nil {
			address := result.Address
			if ctx.Err() != nil {
				// The stream was abandoned, not the program.
				a.shellPost(func() { a.finishShellStart(item, gen, start, address, nil, nil, nil) })
				return
			}
			// Run succeeded: an attach failure does not end its program.
			a.shellPost(func() { a.finishShellStart(item, gen, start, address, nil, nil, err) })
			return
		}
		var relay *resizeRelay
		if observe {
			relay = &resizeRelay{}
			conn.SetResizeHook(relay.apply)
		}
		screen, err := newTerm(publishWakeConn{terminalConn: conn, wake: a.mobileWakePublish}, observe)
		if err != nil {
			_ = conn.Close()
			address := result.Address
			if ctx.Err() != nil {
				a.shellPost(func() { a.finishShellStart(item, gen, start, address, nil, nil, nil) })
				return
			}
			a.shellPost(func() { a.finishShellStart(item, gen, start, address, nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			_ = screen.Close()
			_ = conn.Close()
			address := result.Address
			a.shellPost(func() { a.finishShellStart(item, gen, start, address, nil, nil, nil) })
			return
		}
		// The first frames may have arrived before the screen existed;
		// match the size the stream actually has.
		sizeCols, sizeRows := conn.Size()
		if relay != nil {
			relay.set(screen, sizeCols, sizeRows)
		} else if sizeCols > 0 && sizeRows > 0 {
			screen.Resize(int(sizeCols), int(sizeRows))
		}
		a.shellPost(func() { a.finishShellStart(item, gen, start, result.Address, conn, screen, err) })
	}()
}

// finishShellStart records what the Run created. It installs a stream only
// when the row still owns that start and its page is on view; a page that was
// left in the meantime gets a live row with no stream, and a start that was
// closed or superseded by a restart ends its terminal instead.
func (a *App) finishShellStart(item *terminalItem, gen int, start *shellStart, address string, conn terminalConn, screen terminalScreen, err error) {
	a.forgetShellStart(start)
	if item.start == start {
		item.start = nil
	}
	if gen != item.startGen || !a.terminalInList(item) {
		// A close or a restart moved on while this Run was in flight. The row
		// is gone or replaced, so the stream does not belong to anything.
		closeTerminalParts(conn, screen)
		a.cleanupShellStartAsync(start)
		return
	}
	start.settle()
	item.address = address
	if item.name != item.label && address != "" {
		// A restart creates a new hc address: carry the display name to it so
		// the rename survives the restart and the next launch.
		a.rememberTerminalName(item)
	}
	if !a.terminalOnView(item) {
		// The person is looking at another page. The program runs; the stream
		// it opened is not on view, so it closes.
		closeTerminalParts(conn, screen)
		if err != nil {
			item.phase = shellFailed
			item.err = shellLostMessage(err)
			return
		}
		item.phase = shellLive
		item.err, item.exitErr = "", nil
		return
	}
	a.closeShellMirrors()
	if item.screen != nil {
		_ = item.screen.Close()
	}
	item.conn, item.screen = conn, screen
	a.shell.font = terminalFontState{}
	a.applyTerminalFont(screen, &a.shell.font)
	if err != nil {
		if item.cancel != nil {
			item.cancel()
			item.cancel = nil
		}
		item.phase = shellFailed
		item.err = shellLostMessage(err)
		return
	}
	item.phase = shellLive
	item.connectedAt = time.Now()
	// The stream's own generation, not the start's: a page that was left and
	// reattached owns the callback, and a detach invalidates it.
	a.watchShellDone(item, item.gen)
}

// closeTerminalParts drops a stream and a screen nobody will show.
func closeTerminalParts(conn terminalConn, screen terminalScreen) {
	if screen != nil {
		_ = screen.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

// watchShellDone reports a program that ended on its own, such as a person
// typing exit. A terminal the page stops is already stale by gen.
func (a *App) watchShellDone(item *terminalItem, gen int) {
	conn := item.conn
	if conn == nil {
		return
	}
	go func() {
		<-conn.Done()
		err := conn.Err()
		a.shellPost(func() { a.finishShellExit(item, gen, err) })
	}()
}

func (a *App) finishShellExit(item *terminalItem, gen int, err error) {
	if gen != item.gen || item.phase != shellLive {
		return
	}
	a.mobileStateChanged()
	if shellExitedOnItsOwn(err) {
		item.phase = shellExited
		item.exitErr = err
		return
	}
	// The stream ended without the program's exit facts (a bare EOF, a
	// transport error, or a CLOSE with neither code nor signal). The
	// terminal may still be alive in hc, so ask before writing it off; the
	// last screen stays and the header says it is reconnecting.
	a.startShellReconnect(item, gen, err)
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

// startShellReconnect resumes the same address. Repeated short-lived
// streams spend one budget; a broken connection never authorizes ending the
// program.
func (a *App) startShellReconnect(item *terminalItem, gen int, err error) {
	if gen != item.gen {
		return
	}
	if !item.connectedAt.IsZero() && time.Since(item.connectedAt) >= shellStableConnection {
		item.retries = 0
	}
	item.connectedAt = time.Time{}
	item.gen++
	gen = item.gen
	if item.cancel != nil {
		item.cancel()
		item.cancel = nil
	}
	// The stream is over; let it go but keep the screen, so the person still
	// sees their output while the page reconnects.
	if item.conn != nil {
		closeTerminalConn(item.conn)
		item.conn = nil
	}
	item.err = shellLostMessage(err)
	item.phase = shellReconnecting
	a.scheduleShellReattach(item, gen)
}

// scheduleShellReattach waits one backoff step before asking hc again, or
// gives up when the budget is spent. It never blocks the UI thread.
func (a *App) scheduleShellReattach(item *terminalItem, gen int) {
	if gen != item.gen || item.phase != shellReconnecting {
		return
	}
	if item.retries >= len(shellReconnectDelays) {
		// Keep the session and offer a manual reattach after the bounded
		// episode. Failure to reach hc is not permission to restart it.
		item.phase = shellFailed
		return
	}
	delay := shellReconnectDelays[item.retries]
	item.retries++
	item.retryTimer = time.AfterFunc(delay, func() {
		a.shellPost(func() { a.shellReattachFired(item, gen) })
	})
}

// shellReattachFired runs one scheduled attempt on the UI thread. A
// callback from a terminal the page already left is dropped by the
// generation check.
func (a *App) shellReattachFired(item *terminalItem, gen int) {
	if gen != item.gen || item.phase != shellReconnecting {
		return
	}
	item.retryTimer = nil
	a.reattachShell(item, gen)
}

// reattachShell asks hc whether the terminal is still live and, if it is,
// attaches the same address again at the last laid-out size. Both steps run
// in the background; their results come back through shellPost.
func (a *App) reattachShell(item *terminalItem, gen int) {
	address := item.address
	if address == "" {
		item.phase = shellFailed
		item.err = errShellConnectionLost.Error()
		return
	}
	rpc := a.shellClient()
	if rpc == nil {
		item.phase = shellFailed
		item.err = errTerminalNoHC.Error()
		return
	}
	cols, rows := a.shellSize()
	ctx, cancel := context.WithCancel(context.Background())
	item.cancel = cancel
	attach := a.shellAttachFunc()
	newTerm := a.shellNewFunc()
	observe := item.observe
	go func() {
		getCtx, getCancel := context.WithTimeout(ctx, shellGetTimeout)
		term, err := rpc.Get(getCtx, address)
		getCancel()
		if ctx.Err() != nil {
			// close, restart, stop or an hc reconnect moved the list on.
			return
		}
		if err != nil {
			if isNotFound(err) {
				a.shellPost(func() { a.finishShellGone(item, gen, hc.Terminal{}) })
				return
			}
			a.shellPost(func() { a.finishShellReattachFailure(item, gen, err) })
			return
		}
		if term.State != "live" {
			a.shellPost(func() { a.finishShellGone(item, gen, term) })
			return
		}
		conn, err := attach(ctx, address, hc.AttachOptions{
			Cols:    uint16(cols),
			Rows:    uint16(rows),
			Observe: observe,
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.shellPost(func() { a.finishShellReattachFailure(item, gen, err) })
			return
		}
		var relay *resizeRelay
		if observe {
			relay = &resizeRelay{}
			conn.SetResizeHook(relay.apply)
		}
		screen, err := newTerm(publishWakeConn{terminalConn: conn, wake: a.mobileWakePublish}, observe)
		if err != nil {
			_ = conn.Close()
			if ctx.Err() != nil {
				return
			}
			a.shellPost(func() { a.finishShellReattachFailure(item, gen, err) })
			return
		}
		if ctx.Err() != nil {
			// The page moved on while this stream was opening: close what
			// was built rather than leak it.
			_ = screen.Close()
			_ = conn.Close()
			return
		}
		// The reattached stream may report a different size than the one we
		// asked for; match what it has, like the first attach does.
		sizeCols, sizeRows := conn.Size()
		if relay != nil {
			relay.set(screen, sizeCols, sizeRows)
		} else if sizeCols > 0 && sizeRows > 0 {
			screen.Resize(int(sizeCols), int(sizeRows))
		}
		a.shellPost(func() { a.finishShellReattach(item, gen, conn, screen) })
	}()
}

// finishShellReattach installs the reattached stream when the entry is
// still on the same generation. A stream that arrives late is closed, never
// shown.
func (a *App) finishShellReattach(item *terminalItem, gen int, conn terminalConn, screen terminalScreen) {
	if gen != item.gen || item.phase != shellReconnecting || !a.terminalOnView(item) {
		if screen != nil {
			_ = screen.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	// The old screen showed the dropped stream. Replace it with the one that
	// speaks for the same terminal; address, name and target are kept.
	a.closeShellMirrors()
	if item.screen != nil {
		_ = item.screen.Close()
	}
	item.conn, item.screen = conn, screen
	a.shell.font = terminalFontState{}
	a.applyTerminalFont(screen, &a.shell.font)
	item.phase = shellLive
	item.err, item.exitErr = "", nil
	item.connectedAt = time.Now()
	item.retryTimer = nil
	a.watchShellDone(item, gen)
}

// finishShellReattachFailure spends one attempt of the episode. The page
// stays in the reconnecting state, with the last screen still shown.
func (a *App) finishShellReattachFailure(item *terminalItem, gen int, err error) {
	if gen != item.gen || item.phase != shellReconnecting {
		return
	}
	if item.cancel != nil {
		item.cancel()
		item.cancel = nil
	}
	item.err = shellLostMessage(err)
	a.scheduleShellReattach(item, gen)
}

// finishShellGone distinguishes a finished program from a missing or lost
// record. Only the finished record proves the terminal ended while
// disconnected.
func (a *App) finishShellGone(item *terminalItem, gen int, term hc.Terminal) {
	if gen != item.gen || item.phase != shellReconnecting {
		return
	}
	if item.cancel != nil {
		item.cancel()
		item.cancel = nil
	}
	if term.State != "finished" && term.ExitCode == nil {
		item.phase = shellFailed
		item.err = shellUnverifiedStateMessage(term.State)
		return
	}
	item.phase = shellExited
	item.exitErr = shellGoneExit(term)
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
// Without any, the summary names the lost connection rather than inventing an
// exit code.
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

// detachTerminal closes the stream and the emulator of one entry while
// leaving its program running in hc. The address and the state stay, so the
// row still says the terminal is live and selecting it reattaches.
func (a *App) detachTerminal(item *terminalItem) {
	if item == nil {
		return
	}
	item.gen++
	if item.retryTimer != nil {
		item.retryTimer.Stop()
		item.retryTimer = nil
	}
	item.retries = 0
	item.connectedAt = time.Time{}
	if item.cancel != nil {
		item.cancel()
		item.cancel = nil
	}
	a.closeShellMirrors()
	if item.screen != nil {
		_ = item.screen.Close()
	}
	if item.conn != nil {
		_ = item.conn.Close()
	}
	item.conn, item.screen = nil, nil
	if item.jijmHost != "" {
		// A paired host's row has no projection to fall back on: with the page
		// closed it simply has no stream, and selecting it attaches again.
		item.hostAttaching = false
		item.hostRetryAt = time.Time{}
		item.phase = shellIdle
		item.err = ""
		return
	}
	if item.phase == shellReconnecting {
		// Only the stream was lost; the program itself was never proven
		// gone. The row keeps saying live, and selecting it again asks hc
		// before attaching (or reports the finished record).
		item.phase = shellLive
		item.err = ""
	}
}

// registerShellStart records one in-flight Run. Entries are dropped when
// they settle or when a later start sees their goroutine finished.
func (a *App) registerShellStart() *shellStart {
	a.pruneShellStarts()
	start := &shellStart{done: make(chan struct{})}
	a.shell.starts = append(a.shell.starts, start)
	return start
}

// forgetShellStart drops a settled start from the in-flight list.
func (a *App) forgetShellStart(start *shellStart) {
	for i, st := range a.shell.starts {
		if st == start {
			a.shell.starts = append(a.shell.starts[:i], a.shell.starts[i+1:]...)
			return
		}
	}
}

// pruneShellStarts keeps the in-flight list bounded without losing a
// terminal: a goroutine that returned still leaves its entry while its
// address has no owner.
func (a *App) pruneShellStarts() {
	kept := a.shell.starts[:0]
	for _, st := range a.shell.starts {
		if !st.settled() {
			kept = append(kept, st)
		}
	}
	a.shell.starts = kept
}

// takeShellStarts claims every in-flight terminal that already has an
// address. A Run still in flight keeps cleanup: its goroutine ends the
// terminal once hc answers because its context was cancelled.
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

// stopShell detaches every local stream and forgets the in-memory list, but
// deliberately leaves the terminals running in hc: they are NoParent and
// carry the terminal label, so the next launch adopts them. A start still in
// flight is preserved too; if hc answers during quit its terminal stays alive
// for adoption instead of being killed. Waiting for the starts keeps hc open
// until they have observed the cancellation.
func (a *App) stopShell() {
	starts := append([]*shellStart(nil), a.shell.starts...)
	for _, start := range starts {
		start.keepAlive()
	}
	for _, item := range a.terminals.items {
		a.detachTerminal(item)
	}
	a.terminals.items = nil
	a.terminals.selected = nil

	// A Run gets shellStartTimeout; wait for it plus the cleanup budget so
	// its goroutine has preserved its address before hc closes. Explicit
	// closes already in flight still finish through their captured client.
	a.waitShellStarts(starts, shellStartTimeout+shellStopTimeout)
	a.waitShellCleanup(shellStopTimeout)
}

// shellKillRm hangs up the terminal's program, then removes the finished
// terminal. Each RPC has its own deadline; an Rm that raced the program's
// exit is retried once. Failures are recorded on the list rather than
// silently dropped.
func (a *App) shellKillRm(address string) {
	a.shellKillRmThrough(a.shellClient(), address)
}

// shellKillRmThrough is shellKillRm on a client captured earlier. A reconnect
// uses it so the old terminal is ended through the old client even after
// a.hc has moved on.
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

// noteShellCleanup records the last cleanup failure for the page's header.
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

// shellKillRmAsync is shellKillRm off the UI thread, for row actions. Its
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

// shellExitSummary says how the terminal ended. "ok" marks a clean exit.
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
