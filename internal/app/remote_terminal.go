package app

import (
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

// The Terminal tab on a remote chat (spec 11.2). The run executes on the
// chat's host, so the tab attaches that run's terminal through
// host.Terminal().Attach and draws it as a real terminal: the host frames its
// own screen with terminal.Mirror and the client's emulator shows the same
// cells, with the keyboard written back to the run's pty and the size it lays
// out as the attachment's Resize. A chat with no run shows the one state that
// says so; the person's own terminals live in the sidebar's 终端 section.
//
// There is no plain-text projection for a run terminal any more. An older host
// shows the one upgrade state; a same-version host without the Terminal domain
// shows one disabled state.
const (
	// remotePanelCallTimeout bounds one panel request on the live link, so
	// a half-open host cannot keep a watch queued forever.
	remotePanelCallTimeout = 5 * time.Second
)

func (a *App) remoteTerminalDomainMissing() bool {
	return a.hostMissingDomain(host.DomainTerminal)
}

// remotePanelCaller sends one panel request. Production uses the link; a
// test replaces it to record the wire contract without a host.
type remotePanelCaller func(method string, params, result any) error

// remotePanelQueueMax bounds the requests a panel may have waiting, so a
// slow link cannot grow the backlog without bound.
const remotePanelQueueMax = 64

// remotePanelQueueCall is one request waiting for the link.
type remotePanelQueueCall struct {
	method  string
	send    func()
	dropped func()
}

// remotePanelQueue runs panel requests one at a time, in the order they were
// queued, so a watch always precedes the keys it enables and a stop can unwind
// what it started.
type remotePanelQueue struct {
	mu      sync.Mutex
	calls   []*remotePanelQueueCall
	running bool
}

func (q *remotePanelQueue) push(fn func()) bool {
	return q.pushDropping(fn, nil)
}

func (q *remotePanelQueue) pushDropping(fn, dropped func()) bool {
	return q.pushCall(&remotePanelQueueCall{send: fn, dropped: dropped})
}

func (q *remotePanelQueue) pushCall(call *remotePanelQueueCall) bool {
	q.mu.Lock()
	var dropped func()
	start := false
	if len(q.calls) >= remotePanelQueueMax {
		// A full queue drops its newest request and reports it, instead of
		// growing without bound.
		evict := len(q.calls) - 1
		dropped = q.calls[evict].dropped
		q.calls = q.calls[:evict]
	}
	q.calls = append(q.calls, call)
	if !q.running {
		q.running = true
		start = true
	}
	q.mu.Unlock()
	if dropped != nil {
		dropped()
	}
	if start {
		go q.drain()
	}
	return true
}

// pending reports how many requests are waiting (not counting the one being
// sent), so a test can assert the bound.
func (q *remotePanelQueue) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.calls)
}

// idle reports that no request is queued or running.
func (q *remotePanelQueue) idle() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return !q.running && len(q.calls) == 0
}

func (q *remotePanelQueue) drain() {
	for {
		q.mu.Lock()
		if len(q.calls) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		call := q.calls[0]
		q.calls = q.calls[1:]
		q.mu.Unlock()
		call.send()
	}
}

// remoteTerminalState is the Terminal tab's remote attachment. It lives on the
// UI thread; the Conn and the terminal run on their own goroutines.
type remoteTerminalState struct {
	link   *remoteChatLink
	chatID string
	runID  string
	// started means an attach was attempted for link+run, so a failure is not
	// retried every frame; the retry button clears it.
	started bool
	// vt is the attached terminal, vtErr why no terminal arrived, and
	// vtWantFocus its own request for the keyboard. vtCols and vtRows are the
	// last size it drew at.
	vt          *remoteShellVT
	vtErr       string
	vtWantFocus bool
	vtCols      int
	vtRows      int
	// exitErr is how the run's terminal ended, shown over its last screen.
	exitErr error
	gen     int

	// newTerm builds the terminal that shows the frames; nil uses mygo's.
	newTerm func(io.ReadWriteCloser) (terminalScreen, error)
}

// remoteTerminalRunID is the run the Terminal tab follows.
func (a *App) remoteTerminalRunID(l *remoteChatLink) string {
	return a.remoteRunID(l, a.active())
}

// remoteRunID is the run a chat's live connection currently claims: the
// newest run in its pushed projection, else the newest live run row the chat
// already shows. Until the connection delivers its first projection it
// claims nothing, because the old snapshot and the rows it left behind may
// name a run that died with the host.
func (a *App) remoteRunID(l *remoteChatLink, c *chatState) string {
	if l != nil {
		if !l.projected() {
			return ""
		}
		if runID := l.latestRunID(); runID != "" {
			return runID
		}
	}
	if c == nil {
		return ""
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		item := c.items[i]
		if item.Kind == ChatRun && item.RunID != "" {
			return item.RunID
		}
	}
	return ""
}

// syncRemoteLivePanels follows the active chat's live projections for the
// Terminal tab. The inspector builds it every frame while it shows, so this is
// where a reconnect, a run change or a closed tab is noticed without a timer.
func (a *App) syncRemoteLivePanels() {
	a.syncRemoteTerminal()
}

// syncRemoteTerminal attaches the newest run of the active remote chat while
// the Terminal tab is open and the link is online, re-attaches when the run or
// the connection changes, and stops when the tab, the chat or the link goes
// away.
func (a *App) syncRemoteTerminal() {
	st := &a.terminal.remote
	if !a.chatIsRemote(a.active()) {
		a.stopRemoteTerminal()
		return
	}
	l := a.remoteChatLink()
	if l == nil || l.State() != remoteChatOnline || !a.git.open || a.inspector.tab != inspectorTerminal {
		a.stopRemoteTerminal()
		return
	}
	runID := a.remoteTerminalRunID(l)
	if runID == "" {
		a.stopRemoteTerminal()
		return
	}
	if st.link == l && st.runID == runID && st.started {
		return
	}
	if st.link != nil {
		// Another run or a replaced link: the old attachment ends first.
		a.stopRemoteTerminal()
	}
	a.startRemoteTerminalAttach(l, runID)
}

// remoteTerminalNewTermFunc builds the terminal that shows a run's frames.
func (a *App) remoteTerminalNewTermFunc() func(io.ReadWriteCloser) (terminalScreen, error) {
	if newTerm := a.terminal.remote.newTerm; newTerm != nil {
		return newTerm
	}
	return newRemoteTerminalEmulator
}

// startRemoteTerminalAttach attaches one terminal to a run's screen. The
// attach is a request and the emulator starts a reader, so both run off the UI
// thread; the shared attachment driver owns them.
func (a *App) startRemoteTerminalAttach(l *remoteChatLink, runID string) {
	st := &a.terminal.remote
	st.gen++
	gen := st.gen
	st.link, st.chatID, st.runID = l, l.ChatID(), runID
	st.started = true
	st.vtErr = ""
	st.exitErr = nil
	// An old host and a host without the Terminal domain are named once by
	// the tab's own state; attaching would only fail per frame.
	if a.hostNeedsUpgrade() || a.hostMissingDomain(host.DomainTerminal) {
		return
	}
	cols, rows := st.vtCols, st.vtRows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	a.startRemoteVTAttachment(l, host.ProjectRef{RunID: runID}, cols, rows, remoteVTAttach{
		gen:   gen,
		store: func(vt *remoteShellVT) { st.vt = vt },
		stale: func(vt *remoteShellVT, gen int) bool { return st.vt != vt || gen != st.gen },
		install: func(_ *remoteShellVT, _ host.Conn, _ terminalScreen) {
			st.vtWantFocus = true
		},
		fail: func(err error) {
			st.vt = nil
			st.vtErr = err.Error()
		},
		// A run's screen ends when the run does: record how, so the tab keeps
		// the last screen with its exit state.
		exit: func(err error) { st.exitErr = err },
	}, a.remoteTerminalNewTermFunc())
}

// remoteTerminalExitError shapes a host Conn's end facts like hc's own close
// reason, so the panel's exit text works for a local and a remote run alike.
func remoteTerminalExitError(conn host.Conn) error {
	info, ok := conn.(host.ExitInfo)
	if !ok {
		return nil
	}
	code, hasCode, message := info.Exit()
	if hasCode {
		exit := int32(code)
		return &hc.AttachCloseError{ExitCode: &exit, Reason: message}
	}
	if message != "" {
		return errors.New(message)
	}
	return nil
}

// stopRemoteTerminal ends the attachment and drops the tab's claim on the run.
func (a *App) stopRemoteTerminal() {
	st := &a.terminal.remote
	vt := st.vt
	st.gen++
	st.link, st.chatID, st.runID = nil, "", ""
	st.started = false
	st.vtErr = ""
	st.exitErr = nil
	st.vt = nil
	st.vtWantFocus = false
	a.closeRemoteAttach(vt)
}

// closeRemoteAttach ends one attachment: its pending attach, its Conn (which
// frees the host's screen) and its terminal.
func (a *App) closeRemoteAttach(vt *remoteShellVT) {
	if vt == nil {
		return
	}
	if vt.cancel != nil {
		vt.cancel()
	}
	if vt.conn != nil {
		_ = vt.conn.Close()
	}
	if vt.term != nil {
		_ = vt.term.Close()
	}
}

// closeRemoteAttachParts closes an attachment that never reached the UI state.
func closeRemoteAttachParts(conn host.Conn, screen terminalScreen) {
	if screen != nil {
		_ = screen.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

// retryRemoteTerminal re-attaches the current run after a failure.
func (a *App) retryRemoteTerminal() {
	a.stopRemoteTerminal()
	a.syncRemoteTerminal()
}

// remoteChatHostLabel names one chat's host for the panel heads and the
// shell entry. The chat's own name wins, then the workspace's host row, then
// the id.
func (a *App) remoteChatHostLabel(c *chatState) string {
	if c == nil {
		return ""
	}
	if name := strings.TrimSpace(c.meta.Host); name != "" {
		return name
	}
	if name := a.hostDisplayName(c.meta.HostID); name != "" {
		return name
	}
	return strings.TrimSpace(c.meta.HostID)
}
