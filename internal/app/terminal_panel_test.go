package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// fakeTermConn stands in for AttachStream: it records what the panel
// sends, and ends when the test says so.
type fakeTermConn struct {
	mu      sync.Mutex
	address string
	size    [2]uint16
	hook    func(cols, rows uint16)
	pending []byte
	written []byte
	resizes [][2]int
	closed  bool
	closes  int
	err     error
	done    chan struct{}
	once    sync.Once

	readable chan struct{}
}

func newFakeTermConn(address string, cols, rows uint16) *fakeTermConn {
	return &fakeTermConn{
		address:  address,
		size:     [2]uint16{cols, rows},
		done:     make(chan struct{}),
		readable: make(chan struct{}, 1),
	}
}

func (c *fakeTermConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.pending) > 0 {
			n := copy(p, c.pending)
			c.pending = c.pending[n:]
			c.mu.Unlock()
			return n, nil
		}
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return 0, io.EOF
		}
		select {
		case <-c.readable:
		case <-c.done:
		}
	}
}

func (c *fakeTermConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, hc.ErrStreamClosed
	}
	c.written = append(c.written, p...)
	return len(p), nil
}

func (c *fakeTermConn) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return hc.ErrStreamClosed
	}
	c.resizes = append(c.resizes, [2]int{cols, rows})
	c.size = [2]uint16{uint16(cols), uint16(rows)}
	return nil
}

func (c *fakeTermConn) Done() <-chan struct{} { return c.done }

func (c *fakeTermConn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *fakeTermConn) Size() (uint16, uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size[0], c.size[1]
}

func (c *fakeTermConn) SetResizeHook(fn func(cols, rows uint16)) {
	c.mu.Lock()
	c.hook = fn
	c.mu.Unlock()
}

func (c *fakeTermConn) feed(s string) {
	c.mu.Lock()
	c.pending = append(c.pending, s...)
	c.mu.Unlock()
	select {
	case c.readable <- struct{}{}:
	default:
	}
}

// end closes the stream from the core's side, with its reason.
func (c *fakeTermConn) end(err error) {
	c.once.Do(func() {
		c.mu.Lock()
		c.err = err
		c.closed = true
		c.mu.Unlock()
		close(c.done)
	})
}

func (c *fakeTermConn) Close() error {
	c.mu.Lock()
	c.closes++
	c.mu.Unlock()
	c.end(nil)
	return nil
}

func (c *fakeTermConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *fakeTermConn) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closes
}

func (c *fakeTermConn) resizeHook() func(cols, rows uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hook
}

func (c *fakeTermConn) resized() [][2]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][2]int(nil), c.resizes...)
}

func (c *fakeTermConn) remoteResize(cols, rows uint16) {
	c.mu.Lock()
	c.size = [2]uint16{cols, rows}
	hook := c.hook
	c.mu.Unlock()
	if hook != nil {
		hook(cols, rows)
	}
}

// fakeTermScreen stands in for the mygo terminal, so the lifecycle tests
// need no native library.
type fakeTermScreen struct {
	mu      sync.Mutex
	size    [2]int
	resizes [][2]int
	text    string
	closed  bool
	done    chan struct{}
}

func newFakeTermScreen() *fakeTermScreen {
	return &fakeTermScreen{done: make(chan struct{})}
}

func (s *fakeTermScreen) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text
}

func (s *fakeTermScreen) setText(text string) {
	s.mu.Lock()
	s.text = text
	s.mu.Unlock()
}

func (s *fakeTermScreen) Resize(cols, rows int) {
	s.mu.Lock()
	s.resizes = append(s.resizes, [2]int{cols, rows})
	s.size = [2]int{cols, rows}
	s.mu.Unlock()
}

func (s *fakeTermScreen) Size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size[0], s.size[1]
}

func (s *fakeTermScreen) Done() <-chan struct{} { return s.done }

func (s *fakeTermScreen) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *fakeTermScreen) View(c *ui.Context) ui.Element { return ui.Text(c, "fake terminal") }

func (s *fakeTermScreen) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// terminalHarness drives the panel with an attach stream that never
// touches the network and posts results on the test goroutine.
type terminalHarness struct {
	t      *testing.T
	app    *App
	posted chan func()

	mu      sync.Mutex
	calls   []terminalAttachRecord
	conns   []*fakeTermConn
	screens map[*fakeTermConn]*fakeTermScreen
	observe []bool
	fail    error
	gate    chan struct{}

	// overlaps counts attaches that started while an earlier conn was still
	// open; the panel must never hold two streams at once.
	overlaps int
}

type terminalAttachRecord struct {
	address string
	opts    hc.AttachOptions
}

func newTerminalHarness(t *testing.T) *terminalHarness {
	t.Helper()
	h := &terminalHarness{
		t:       t,
		app:     New(""),
		posted:  make(chan func(), 32),
		screens: make(map[*fakeTermConn]*fakeTermScreen),
	}
	a := h.app
	a.git.open = true
	a.terminal.attach = h.attach
	a.terminal.newTerm = h.newTerm
	a.terminal.post = func(fn func()) { h.posted <- fn }
	t.Cleanup(a.stopTerminal)
	return h
}

func (h *terminalHarness) attach(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
	h.mu.Lock()
	h.calls = append(h.calls, terminalAttachRecord{address: address, opts: opts})
	fail, gate := h.fail, h.gate
	h.mu.Unlock()

	if gate != nil {
		<-gate // a late result the test releases after switching runs
	}
	if fail != nil {
		return nil, fail
	}
	conn := newFakeTermConn(address, opts.Cols, opts.Rows)
	h.mu.Lock()
	for _, prev := range h.conns {
		if !prev.isClosed() {
			h.overlaps++
		}
	}
	h.conns = append(h.conns, conn)
	h.mu.Unlock()
	return conn, nil
}

func (h *terminalHarness) newTerm(conn io.ReadWriteCloser, observe bool) (terminalScreen, error) {
	if w, ok := conn.(publishWakeConn); ok {
		conn = w.terminalConn
	}
	screen := newFakeTermScreen()
	h.mu.Lock()
	h.observe = append(h.observe, observe)
	if fc, ok := conn.(*fakeTermConn); ok {
		h.screens[fc] = screen
	}
	h.mu.Unlock()
	return screen, nil
}

func (h *terminalHarness) withRuns(terms ...hc.Terminal) {
	h.t.Helper()
	h.app.applySnapshot(hc.Snapshot{Seq: 1, Terminals: terms})
}

// waitFor runs posted results until cond holds. Results from a stream the
// panel already stopped are no-ops, and are skipped here.
func (h *terminalHarness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		select {
		case fn := <-h.posted:
			fn()
		case <-time.After(time.Millisecond):
		}
	}
}

func (h *terminalHarness) waitCalls(n int) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.attachCount() < n {
		if time.Now().After(deadline) {
			h.t.Fatalf("attach calls = %d, want %d", h.attachCount(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func (h *terminalHarness) attachCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

func (h *terminalHarness) call(i int) terminalAttachRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[i]
}

func (h *terminalHarness) connAt(i int) *fakeTermConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i < 0 || i >= len(h.conns) {
		return nil
	}
	return h.conns[i]
}

func (h *terminalHarness) overlapCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.overlaps
}

// settle keeps running posted results for d, so a scheduled reconnect has a
// chance to start when the test wants to prove it does not.
func (h *terminalHarness) settle(d time.Duration) {
	h.t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		select {
		case fn := <-h.posted:
			fn()
		case <-time.After(time.Millisecond):
		}
	}
}

func setTerminalRetryDelays(t *testing.T, delays ...time.Duration) {
	t.Helper()
	old := terminalRetryDelays
	terminalRetryDelays = delays
	t.Cleanup(func() { terminalRetryDelays = old })
}

func (h *terminalHarness) connFor(address string) *fakeTermConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.conns) - 1; i >= 0; i-- {
		if h.conns[i].address == address {
			return h.conns[i]
		}
	}
	return nil
}

func (h *terminalHarness) screenFor(conn *fakeTermConn) *fakeTermScreen {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.screens[conn]
}

func (h *terminalHarness) setFail(err error) {
	h.mu.Lock()
	h.fail = err
	h.mu.Unlock()
}

func (h *terminalHarness) setGate(ch chan struct{}) {
	h.mu.Lock()
	h.gate = ch
	h.mu.Unlock()
}

func (h *terminalHarness) observeModes() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bool(nil), h.observe...)
}

func i32(v int32) *int32 { return &v }

func TestTerminalAttachesOnlyOnItsOpenTab(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))

	// Selected tab, but the inspector is closed.
	h.app.git.open = false
	h.app.inspector.tab = inspectorTerminal
	h.app.syncTerminalPanel()
	if n := h.attachCount(); n != 0 {
		t.Fatalf("attached with the inspector closed: %d calls", n)
	}

	// Open on the Git tab.
	h.app.git.open = true
	h.app.inspector.tab = inspectorGit
	h.app.syncTerminalPanel()
	if n := h.attachCount(); n != 0 {
		t.Fatalf("attached on the Git tab: %d calls", n)
	}

	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })
	if n := h.attachCount(); n != 1 {
		t.Fatalf("attach calls = %d, want 1", n)
	}
	call := h.call(0)
	if call.address != "t7" || call.opts.Observe {
		t.Fatalf("attach = %+v, want t7 with input", call)
	}
	if call.opts.Cols != terminalDefaultCols || call.opts.Rows != terminalDefaultRows {
		t.Fatalf("attach size = %dx%d, want %dx%d",
			call.opts.Cols, call.opts.Rows, terminalDefaultCols, terminalDefaultRows)
	}
	if h.app.terminal.phase != terminalLive {
		t.Fatalf("phase = %d, want live", h.app.terminal.phase)
	}

	conn := h.connFor("t7")
	if screen := h.screenFor(conn); screen == nil {
		t.Fatal("no screen was built")
	}

	h.app.selectInspectorTab(inspectorFiles)
	if !conn.isClosed() {
		t.Fatal("conn stayed open after leaving the tab")
	}
	if !h.screenFor(conn).isClosed() {
		t.Fatal("screen stayed open after leaving the tab")
	}
	if h.app.terminal.phase != terminalIdle {
		t.Fatalf("phase = %d, want idle", h.app.terminal.phase)
	}
}

func TestTerminalReconnectsOnRunSwitch(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(
		workingTerminal("t7", "fix", "claude", "run1"),
		workingTerminal("t8", "review", "codex", "run2"),
	)
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("t7 live", func() bool {
		return h.app.terminal.address == "t7" && h.app.terminal.phase == terminalLive
	})
	if h.app.terminal.address != "t7" {
		t.Fatalf("address = %q, want t7", h.app.terminal.address)
	}

	h.app.selectRun("run2")
	h.waitFor("t8 live", func() bool {
		return h.app.terminal.address == "t8" && h.app.terminal.phase == terminalLive
	})
	if n := h.attachCount(); n != 2 {
		t.Fatalf("attach calls = %d, want 2", n)
	}
	if got := h.call(1).address; got != "t8" {
		t.Fatalf("second attach = %q, want t8", got)
	}
	if !h.connFor("t7").isClosed() {
		t.Fatal("the old run's conn stayed open")
	}
	if h.app.terminal.address != "t8" || h.app.terminal.runID != "run2" {
		t.Fatalf("panel = %+v", h.app.terminal)
	}
	if h.app.terminal.phase != terminalLive {
		t.Fatalf("phase = %d, want live", h.app.terminal.phase)
	}
}

func TestTerminalTabAwayClosesTheStream(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })
	conn := h.connFor("t7")

	h.app.selectInspectorTab(inspectorGit)
	if !conn.isClosed() {
		t.Fatal("conn stayed open after selecting Git")
	}

	// Closing the inspector stops it too.
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live again", func() bool {
		return h.app.terminal.phase == terminalLive && h.attachCount() == 2
	})
	conn = h.connFor("t7")
	h.app.git.open = false
	h.app.syncTerminalPanel()
	if !conn.isClosed() {
		t.Fatal("conn stayed open after closing the inspector")
	}
}

func TestTerminalFailureOffersRetry(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.setFail(errors.New("dial failed"))

	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("failed", func() bool { return h.app.terminal.phase == terminalFailed })
	if h.app.terminal.phase != terminalFailed {
		t.Fatalf("phase = %d, want failed", h.app.terminal.phase)
	}
	if !strings.Contains(h.app.terminal.err, "dial failed") {
		t.Fatalf("err = %q", h.app.terminal.err)
	}

	h.setFail(nil)
	h.app.retryTerminal()
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })
	if h.app.terminal.phase != terminalLive {
		t.Fatalf("phase after retry = %d, want live", h.app.terminal.phase)
	}
	if n := h.attachCount(); n != 2 {
		t.Fatalf("attach calls = %d, want 2", n)
	}
}

func TestTerminalLockUsesObserve(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })

	h.app.toggleTerminalObserve()
	h.waitFor("locked live", func() bool {
		return h.attachCount() == 2 && h.app.terminal.phase == terminalLive
	})
	if !h.call(1).opts.Observe {
		t.Fatal("locked attach did not set Observe")
	}
	if modes := h.observeModes(); len(modes) < 2 || !modes[1] {
		t.Fatalf("newTerm observe modes = %v, want the locked one true", modes)
	}
	conn := h.connFor("t7")
	if conn == nil {
		t.Fatal("no locked conn")
	}
	conn.mu.Lock()
	hasHook := conn.hook != nil
	conn.mu.Unlock()
	if !hasHook {
		t.Fatal("the observe stream has no resize hook")
	}
	conn.remoteResize(132, 43)
	if cols, rows := h.screenFor(conn).Size(); cols != 132 || rows != 43 {
		t.Fatalf("observe screen size = %dx%d, want 132x43", cols, rows)
	}

	h.app.toggleTerminalObserve()
	h.waitFor("unlocked live", func() bool {
		return h.attachCount() == 3 && h.app.terminal.phase == terminalLive
	})
	if h.call(2).opts.Observe {
		t.Fatal("unlocked attach still uses Observe")
	}
}

func TestTerminalDropsLateAttachResults(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(
		workingTerminal("t7", "fix", "claude", "run1"),
		workingTerminal("t8", "review", "codex", "run2"),
	)
	gate := make(chan struct{})
	h.setGate(gate)

	h.app.selectInspectorTab(inspectorTerminal)
	h.waitCalls(1) // the first attach is held in the gate

	// The second run starts while the first attach is still in flight.
	h.setGate(nil)
	h.app.selectRun("run2")
	h.waitFor("t8 live", func() bool {
		return h.app.terminal.address == "t8" && h.app.terminal.phase == terminalLive
	})
	if h.app.terminal.address != "t8" {
		t.Fatalf("address = %q, want t8", h.app.terminal.address)
	}

	close(gate)
	h.waitFor("the stale conn closed", func() bool {
		stale := h.connFor("t7")
		return stale != nil && stale.isClosed()
	})
	stale := h.connFor("t7")
	if stale == nil {
		t.Fatal("the first attach never produced a conn")
	}
	if !stale.isClosed() {
		t.Fatal("a late attach conn was installed instead of closed")
	}
	if screen := h.screenFor(stale); screen != nil {
		t.Fatal("a late attach built a screen for the abandoned run")
	}
	if h.app.terminal.address != "t8" || h.app.terminal.phase != terminalLive {
		t.Fatalf("panel = %+v", h.app.terminal)
	}
	if h.app.terminal.conn != h.connFor("t8") {
		t.Fatal("the panel installed the wrong stream")
	}
}

func TestFinishTerminalAttachDiscardsStaleResults(t *testing.T) {
	h := newTerminalHarness(t)
	a := h.app
	a.terminal.gen = 5
	a.terminal.runID = "run2"
	a.terminal.address = "t8"

	for _, stale := range []struct {
		name    string
		gen     int
		runID   string
		address string
	}{
		{"older generation", 4, "run2", "t8"},
		{"older run", 5, "run1", "t7"},
		{"older address", 5, "run2", "t7"},
	} {
		conn := newFakeTermConn(stale.address, 80, 24)
		screen := newFakeTermScreen()
		a.finishTerminalAttach(stale.gen, stale.runID, stale.address, conn, screen, nil)
		if !conn.isClosed() {
			t.Errorf("%s: conn stayed open", stale.name)
		}
		if !screen.isClosed() {
			t.Errorf("%s: screen stayed open", stale.name)
		}
	}
	if a.terminal.conn != nil || a.terminal.screen != nil || a.terminal.phase != terminalIdle {
		t.Fatalf("a stale result was installed: %+v", a.terminal)
	}
}

func TestTerminalReportsRemoteClose(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })
	conn := h.connFor("t7")

	conn.end(&hc.AttachCloseError{Reason: "exited", ExitCode: i32(3)})
	h.waitFor("exited", func() bool { return h.app.terminal.phase == terminalExited })
	if h.app.terminal.phase != terminalExited {
		t.Fatalf("phase = %d, want exited", h.app.terminal.phase)
	}
	var closeErr *hc.AttachCloseError
	if !errors.As(h.app.terminal.exitErr, &closeErr) || closeErr.ExitCode == nil || *closeErr.ExitCode != 3 {
		t.Fatalf("exit error = %v", h.app.terminal.exitErr)
	}
}

func TestTerminalCoreCloseIsNotRetried(t *testing.T) {
	setTerminalRetryDelays(t, 10*time.Millisecond)
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })

	h.connAt(0).end(&hc.AttachCloseError{Reason: "exited", ExitCode: i32(0)})
	h.waitFor("exited", func() bool { return h.app.terminal.phase == terminalExited })
	h.settle(50 * time.Millisecond)

	if n := h.attachCount(); n != 1 {
		t.Fatalf("attach calls = %d, want no reconnect after a core close", n)
	}
	if h.app.terminal.phase != terminalExited {
		t.Fatalf("phase = %d, want exited", h.app.terminal.phase)
	}
	if h.app.terminal.retrying || h.app.terminal.retryTimer != nil {
		t.Fatal("a core close scheduled a reconnect")
	}
}

func TestTerminalTransportLossReconnects(t *testing.T) {
	setTerminalRetryDelays(t, 50*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond)
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })
	first := h.connAt(0)
	firstScreen := h.screenFor(first)

	first.end(errors.New("hc: attach read: connection reset"))
	h.waitFor("reconnecting", func() bool { return h.app.terminal.phase == terminalRetrying })
	if !first.isClosed() || first.closeCount() == 0 {
		t.Fatal("the lost stream was not closed")
	}
	if firstScreen == nil || !firstScreen.isClosed() {
		t.Fatal("the failed screen stayed open")
	}
	if h.app.terminal.retryTimer == nil {
		t.Fatal("no backoff timer was armed")
	}

	h.waitFor("live again", func() bool {
		return h.app.terminal.phase == terminalLive && h.attachCount() == 2
	})
	second := h.connAt(1)
	if second == nil || h.app.terminal.conn != second {
		t.Fatal("the panel did not install the reconnected stream")
	}
	if second.isClosed() {
		t.Fatal("the reconnected stream is already closed")
	}
	if h.overlapCount() != 0 {
		t.Fatalf("%d connects started while an older stream was open", h.overlapCount())
	}
	if h.call(1).opts.Cols != h.call(0).opts.Cols || h.call(1).opts.Rows != h.call(0).opts.Rows {
		t.Fatalf("retry size = %dx%d, want the original %dx%d",
			h.call(1).opts.Cols, h.call(1).opts.Rows, h.call(0).opts.Cols, h.call(0).opts.Rows)
	}
	if h.app.terminal.retrying || h.app.terminal.retries != 0 {
		t.Fatalf("retry state after success = retrying:%v retries:%d",
			h.app.terminal.retrying, h.app.terminal.retries)
	}
}

func TestTerminalReconnectExhaustsBudgetThenManualRetry(t *testing.T) {
	setTerminalRetryDelays(t, 10*time.Millisecond, 10*time.Millisecond, 10*time.Millisecond)
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })

	h.setFail(errors.New("still down"))
	h.connAt(0).end(errors.New("hc: attach read: EOF"))
	h.waitFor("failed after retries", func() bool { return h.app.terminal.phase == terminalFailed })

	if n := h.attachCount(); n != 1+len(terminalRetryDelays) {
		t.Fatalf("attach calls = %d, want 1 initial + %d retries", n, len(terminalRetryDelays))
	}
	if !strings.Contains(h.app.terminal.err, "still down") {
		t.Fatalf("err = %q, want the last attach error", h.app.terminal.err)
	}
	if h.app.terminal.retryTimer != nil {
		t.Fatal("a timer is still armed after the budget ran out")
	}

	// A manual retry is immediate and starts a fresh budget.
	h.setFail(nil)
	h.app.retryTerminal()
	h.waitFor("live after manual retry", func() bool {
		return h.app.terminal.phase == terminalLive && h.attachCount() == 1+len(terminalRetryDelays)+1
	})
	if h.app.terminal.retrying || h.app.terminal.retries != 0 {
		t.Fatalf("manual retry kept the old budget: retrying:%v retries:%d",
			h.app.terminal.retrying, h.app.terminal.retries)
	}
}

func TestTerminalReconnectReplacesObserveStream(t *testing.T) {
	setTerminalRetryDelays(t, 20*time.Millisecond)
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })

	h.app.toggleTerminalObserve()
	h.waitFor("locked live", func() bool {
		return h.app.terminal.phase == terminalLive && h.attachCount() == 2
	})
	locked := h.connAt(1)
	if locked.resizeHook() == nil {
		t.Fatal("the observe stream has no resize hook")
	}

	locked.end(errors.New("hc: attach read: use of closed network connection"))
	h.waitFor("live after observe retry", func() bool {
		return h.app.terminal.phase == terminalLive && h.attachCount() == 3
	})

	if n := locked.closeCount(); n == 0 {
		t.Fatal("the lost observe stream was never closed")
	}
	if hook := locked.resizeHook(); hook != nil {
		t.Fatal("the lost observe stream kept its resize hook")
	}
	reconnected := h.connAt(2)
	if reconnected == nil || h.app.terminal.conn != reconnected {
		t.Fatal("the panel did not install the reconnected stream")
	}
	if !h.call(2).opts.Observe {
		t.Fatal("the reconnected stream lost observe mode")
	}
	if reconnected.resizeHook() == nil {
		t.Fatal("the reconnected observe stream has no resize hook")
	}
	if h.overlapCount() != 0 {
		t.Fatalf("%d connects overlapped an older stream", h.overlapCount())
	}
}

// TestTerminalPanelRendersHeadless builds a real mygo terminal around a
// fake Conn and renders the inspector, so the native library and the view
// wiring are exercised without a window or a network.
func TestTerminalPanelRendersHeadless(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix", "claude", "run1"),
	}})
	a.git.open = true
	a.inspector.tab = inspectorTerminal

	conn := newFakeTermConn("t7", 80, 24)
	conn.feed("hello from hc\r\n")
	a.terminal.attach = func(context.Context, string, hc.AttachOptions) (terminalConn, error) {
		return conn, nil
	}
	posted := make(chan func(), 4)
	a.terminal.post = func(fn func()) { posted <- fn }
	defer a.stopTerminal()

	a.syncTerminalPanel()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(10 * time.Second):
		t.Fatal("the real terminal never finished attaching")
	}
	if a.terminal.phase != terminalLive {
		t.Fatalf("phase = %d, err %q", a.terminal.phase, a.terminal.err)
	}

	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("t7") {
		// The header shows the address; the screen paints cells rather
		// than text, so only the header's word is visible here.
		t.Fatalf("terminal header missing: %q", tt.Texts())
	}
	cols, rows := a.terminal.screen.Size()
	t.Logf("terminal size %dx%d", cols, rows)
	if cols <= 0 || rows <= 0 {
		t.Fatalf("terminal size = %dx%d", cols, rows)
	}
	if rows > 200 {
		t.Fatalf("terminal rows = %d, the view did not fit the panel", rows)
	}
}
