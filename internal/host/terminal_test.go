package host

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

// fakeTerminalConn is one attached screen a test drives by hand: it records the
// bytes the terminal wrote, the sizes it asked for and whether it was closed.
type fakeTerminalConn struct {
	mu      sync.Mutex
	writes  [][]byte
	resizes [][2]int
	closed  bool
	done    chan struct{}
	// hostFeed is what reading the screen returns, as a pty's VT would.
	hostFeed *bytes.Buffer
}

func newFakeTerminalConn() *fakeTerminalConn {
	return &fakeTerminalConn{done: make(chan struct{}), hostFeed: &bytes.Buffer{}}
}

func (c *fakeTerminalConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hostFeed.Len() > 0 {
		return c.hostFeed.Read(p)
	}
	if c.closed {
		return 0, io.EOF
	}
	return 0, nil
}

func (c *fakeTerminalConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, io.ErrClosedPipe
	}
	c.writes = append(c.writes, append([]byte(nil), p...))
	return len(p), nil
}

func (c *fakeTerminalConn) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resizes = append(c.resizes, [2]int{cols, rows})
	return nil
}

func (c *fakeTerminalConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	close(c.done)
	return nil
}

func (c *fakeTerminalConn) Done() <-chan struct{} { return c.done }

func (c *fakeTerminalConn) written() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Join(c.writes, nil)
}

func (c *fakeTerminalConn) lastResize() ([2]int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.resizes) == 0 {
		return [2]int{}, false
	}
	return c.resizes[len(c.resizes)-1], true
}

// fakeTerminalConnector is the app's hc attach path as internal/host sees it.
type fakeTerminalConnector struct {
	mu        sync.Mutex
	addresses []ProjectRef
	asked     []string
	attachOn  []string
	sizes     [][2]int
	conns     []*fakeTerminalConn
	err       error
	address   string
}

func (c *fakeTerminalConnector) TerminalAddress(_ context.Context, target ProjectRef) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.addresses = append(c.addresses, target)
	if c.err != nil {
		return "", c.err
	}
	if c.address != "" {
		return c.address, nil
	}
	if target.RunID != "" {
		return "run-" + target.RunID, nil
	}
	return "t-shell", nil
}

func (c *fakeTerminalConnector) AttachTerminal(_ context.Context, on, address string, cols, rows int) (Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attachOn = append(c.attachOn, on)
	c.asked = append(c.asked, address)
	c.sizes = append(c.sizes, [2]int{cols, rows})
	if c.err != nil {
		return nil, c.err
	}
	conn := newFakeTerminalConn()
	c.conns = append(c.conns, conn)
	return conn, nil
}

func (c *fakeTerminalConnector) lastConn() *fakeTerminalConn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.conns) == 0 {
		return nil
	}
	return c.conns[len(c.conns)-1]
}

// TestLocalTerminalAttachReachesThePty is the local half of the contract: the
// personal shell and one run resolve to their own hc addresses, input bytes
// reach the pty, a resize reaches it, and closing the Conn closes the stream.
func TestLocalTerminalAttachReachesThePty(t *testing.T) {
	connector := &fakeTerminalConnector{}
	local := NewLocalHost("local", nil, nil, Caps{}).WithTerminal(connector)
	ctx := context.Background()

	conn, err := local.Terminal().Attach(ctx, ProjectRef{ProjectID: "p1"}, 120, 40)
	if err != nil {
		t.Fatalf("personal shell attach: %v", err)
	}
	if len(connector.asked) != 1 || connector.asked[0] != "t-shell" {
		t.Fatalf("attached to %v, want the personal shell's address", connector.asked)
	}
	if got := connector.sizes[0]; got != [2]int{120, 40} {
		t.Fatalf("attach size = %v, want 120x40", got)
	}
	if _, err := conn.Write([]byte("ls\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := string(connector.lastConn().written()); got != "ls\r" {
		t.Fatalf("the pty received %q, want the typed bytes", got)
	}
	if err := conn.Resize(90, 30); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if got, ok := connector.lastConn().lastResize(); !ok || got != [2]int{90, 30} {
		t.Fatalf("pty resize = %v (ok=%v), want 90x30", got, ok)
	}
	select {
	case <-conn.Done():
		t.Fatal("a live attachment reports Done")
	default:
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("Close did not end the attachment")
	}
	if !connector.lastConn().closed {
		t.Fatal("closing the Conn did not close the hc stream")
	}

	// A run id attaches that run's terminal, not the personal shell.
	runConn, err := local.Terminal().Attach(ctx, ProjectRef{RunID: "run-9"}, 0, 0)
	if err != nil {
		t.Fatalf("run attach: %v", err)
	}
	defer runConn.Close()
	if got := connector.asked[len(connector.asked)-1]; got != "run-run-9" {
		t.Fatalf("run attach used %q, want the run's terminal", got)
	}
	if got := connector.sizes[len(connector.sizes)-1]; got != [2]int{DefaultTerminalCols, DefaultTerminalRows} {
		t.Fatalf("a missing size attached at %v, want the default grid", got)
	}
}

// TestLocalTerminalAttachReportsAnAbsentScreen: a host without an hc client or
// with no shell to attach answers the one sentinel its panels show.
func TestLocalTerminalAttachReportsAnAbsentScreen(t *testing.T) {
	ctx := context.Background()
	if _, err := NewLocalHost("local", nil, nil, Caps{}).Terminal().Attach(ctx, ProjectRef{}, 80, 24); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a host without a connector = %v, want ErrNotReady", err)
	}
	connector := &fakeTerminalConnector{err: ErrTerminalUnavailable}
	local := NewLocalHost("local", nil, nil, Caps{}).WithTerminal(connector)
	if _, err := local.Terminal().Attach(ctx, ProjectRef{}, 80, 24); !errors.Is(err, ErrTerminalUnavailable) {
		t.Fatalf("a host with no screen = %v, want ErrTerminalUnavailable", err)
	}
}

// terminalLink answers the terminal wire methods and pushes frames, so a
// RemoteHost can be driven without a network.
type terminalLink struct {
	mu       sync.Mutex
	methods  []string
	params   []map[string]any
	subs     map[int]func(name string, data []byte)
	nextSub  int
	attachAt TerminalAttachResult
	failWith error
}

func newTerminalLink() *terminalLink {
	return &terminalLink{subs: make(map[int]func(name string, data []byte)), attachAt: TerminalAttachResult{Cols: 100, Rows: 30}}
}

func (l *terminalLink) Call(_ context.Context, method string, params, result any) error {
	l.mu.Lock()
	l.methods = append(l.methods, method)
	if p, ok := params.(map[string]any); ok {
		l.params = append(l.params, p)
	}
	fail := l.failWith
	reply := l.attachAt
	l.mu.Unlock()
	if fail != nil {
		return fail
	}
	if replyOut, ok := result.(*TerminalAttachResult); ok {
		*replyOut = reply
	}
	return nil
}

func (l *terminalLink) SubscribeFrames(fn func(name string, data []byte)) (stop func()) {
	l.mu.Lock()
	id := l.nextSub
	l.nextSub++
	l.subs[id] = fn
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		delete(l.subs, id)
		l.mu.Unlock()
	}
}

func (l *terminalLink) pushFrame(name string, data string) {
	l.mu.Lock()
	subs := make([]func(name string, data []byte), 0, len(l.subs))
	for _, fn := range l.subs {
		subs = append(subs, fn)
	}
	l.mu.Unlock()
	for _, fn := range subs {
		fn(name, []byte(data))
	}
}

func (l *terminalLink) calls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.methods...)
}

func (l *terminalLink) lastParams() map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.params) == 0 {
		return nil
	}
	return l.params[len(l.params)-1]
}

// encodeFrame is one VT frame as the wire's JSON carries it: base64.
func encodeFrame(screen string) string {
	return base64.StdEncoding.EncodeToString([]byte(screen))
}

// readN reads up to n bytes from conn, failing the test on a timeout.
func readN(t *testing.T, conn Conn, n int) string {
	t.Helper()
	got := make([]byte, 0, n)
	buf := make([]byte, n)
	deadline := time.Now().Add(2 * time.Second)
	for len(got) < n {
		read, err := conn.Read(buf[:n-len(got)])
		if err != nil {
			t.Fatalf("read: %v (after %q)", err, got)
		}
		got = append(got, buf[:read]...)
		if time.Now().After(deadline) {
			t.Fatalf("read timed out after %q, want %d bytes", got, n)
		}
	}
	return string(got)
}

// TestRemoteTerminalAttachSpeaksTheShellFamily is the remote half: the personal
// shell attaches with shell.attach, its frames arrive as the screen's bytes,
// input and resize travel back as shell.raw and shell.resize, and Close sends
// shell.detach.
func TestRemoteTerminalAttachSpeaksTheShellFamily(t *testing.T) {
	link := newTerminalLink()
	remote := NewRemoteHost("box", link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ctx := context.Background()

	conn, err := remote.Terminal().Attach(ctx, ProjectRef{}, 90, 30)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if got := link.calls(); len(got) == 0 || got[0] != "shell.attach" {
		t.Fatalf("attach spoke %v, want shell.attach", got)
	}
	params := link.lastParams()
	if params["cols"] != 90 || params["rows"] != 30 {
		t.Fatalf("attach params = %+v", params)
	}
	if _, ok := params["run_id"]; ok {
		t.Fatalf("the personal shell's attach names a run: %+v", params)
	}

	// The binding goes in before the reader takes its first sized frame.
	frames := make(chan [2]int, 4)
	conn.(FrameResizer).BindFrameSize(func(cols, rows int) {
		select {
		case frames <- [2]int{cols, rows}:
		default:
		}
	})
	link.pushFrame("shell.frame", `{"cols":80,"rows":24,"data":"aGVsbG8="}`)
	if got := readN(t, conn, 5); got != "hello" {
		t.Fatalf("the screen read %q, want the host's frame", got)
	}
	// The attach reply's own size arrives first, as a size-only frame; the
	// host's first frame then sets the size it was drawn at.
	want := [][2]int{{100, 30}, {80, 24}}
	var got [][2]int
	for len(got) < len(want) {
		select {
		case size := <-frames:
			got = append(got, size)
		case <-time.After(time.Second):
			t.Fatalf("frame sizes = %v, want %v", got, want)
		}
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("frame sizes = %v, want %v", got, want)
		}
	}

	// A frame for another run is not this screen.
	link.pushFrame("terminal.frame", `{"run_id":"other","data":"d3Jvbmc="}`)

	if _, err := conn.Write([]byte("hi")); err != nil {
		t.Fatalf("write: %v", err)
	}
	last := link.calls()[len(link.calls())-1]
	if last != "shell.raw" {
		t.Fatalf("a write spoke %q, want shell.raw", last)
	}
	if got, _ := link.lastParams()["data"].([]byte); string(got) != "hi" {
		t.Fatalf("shell.raw carried %q", got)
	}
	if err := conn.Resize(100, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if got := link.calls()[len(link.calls())-1]; got != "shell.resize" {
		t.Fatalf("a resize spoke %q, want shell.resize", got)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("Close did not end the attachment")
	}
	deadline := time.Now().Add(time.Second)
	for {
		seen := false
		for _, method := range link.calls() {
			if method == "shell.detach" {
				seen = true
			}
		}
		if seen {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Close spoke %v, want shell.detach", link.calls())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestRemoteTerminalAttachCarriesTheRun: one run's terminal attaches with the
// terminal.* family and names the run in attach, raw, resize and detach.
func TestRemoteTerminalAttachCarriesTheRun(t *testing.T) {
	link := newTerminalLink()
	remote := NewRemoteHost("box", link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	conn, err := remote.Terminal().Attach(context.Background(), ProjectRef{RunID: "r1"}, 80, 24)
	if err != nil {
		t.Fatalf("run attach: %v", err)
	}
	defer conn.Close()
	if got := link.calls()[0]; got != "terminal.attach" {
		t.Fatalf("run attach spoke %q, want terminal.attach", got)
	}
	if got := link.lastParams()["run_id"]; got != "r1" {
		t.Fatalf("run attach params = %+v", link.lastParams())
	}
	conn.(FrameResizer).BindFrameSize(func(int, int) {})
	link.pushFrame("terminal.frame", `{"run_id":"r1","data":"b2s="}`)
	if got := readN(t, conn, 2); got != "ok" {
		t.Fatalf("the run screen read %q", got)
	}
	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := link.calls()[len(link.calls())-1]; got != "terminal.raw" {
		t.Fatalf("a run write spoke %q, want terminal.raw", got)
	}
}

// TestRemoteTerminalRunEnd: a run's screen that ends closes the Conn and
// reports the exit through ExitInfo, so a panel can keep the last screen with
// the run's state.
func TestRemoteTerminalRunEnd(t *testing.T) {
	link := newTerminalLink()
	remote := NewRemoteHost("box", link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	conn, err := remote.Terminal().Attach(context.Background(), ProjectRef{RunID: "r1"}, 80, 24)
	if err != nil {
		t.Fatalf("run attach: %v", err)
	}
	defer conn.Close()
	conn.(FrameResizer).BindFrameSize(func(int, int) {})
	link.pushFrame("terminal.frame", `{"run_id":"r1","closed":true,"exit_code":7,"error":"done"}`)

	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("the host's end did not close the attachment")
	}
	info, ok := conn.(ExitInfo)
	if !ok {
		t.Fatal("a Conn that ends reports no exit facts")
	}
	code, hasCode, message := info.Exit()
	if !hasCode || code != 7 || message != "done" {
		t.Fatalf("exit = %d (%v) %q, want 7 done", code, hasCode, message)
	}
}

// TestAttachParity: one host screen fed the same frames yields the same bytes
// through a local Conn and a remote one. Only the transport differs.
func TestAttachParity(t *testing.T) {
	ctx := context.Background()
	connector := &fakeTerminalConnector{address: "t-parity"}
	local := NewLocalHost("local", nil, nil, Caps{}).WithTerminal(connector)
	localConn, err := local.Terminal().Attach(ctx, ProjectRef{}, 80, 24)
	if err != nil {
		t.Fatalf("local attach: %v", err)
	}
	defer localConn.Close()

	link := newTerminalLink()
	remote := NewRemoteHost("box", link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	remoteConn, err := remote.Terminal().Attach(ctx, ProjectRef{}, 80, 24)
	if err != nil {
		t.Fatalf("remote attach: %v", err)
	}
	defer remoteConn.Close()
	remoteConn.(FrameResizer).BindFrameSize(func(int, int) {})

	const screen = "\x1b[32m$ echo hi\x1b[0m\r\nhi\r\n$ "
	connector.lastConn().hostFeed.WriteString(screen)
	link.pushFrame("shell.frame", `{"data":"`+encodeFrame(screen)+`"}`)

	if got := readN(t, localConn, len(screen)); got != screen {
		t.Fatalf("local screen = %q", got)
	}
	if got := readN(t, remoteConn, len(screen)); got != screen {
		t.Fatalf("remote screen = %q", got)
	}

	if _, err := localConn.Write([]byte("pwd\r")); err != nil {
		t.Fatalf("local write: %v", err)
	}
	if _, err := remoteConn.Write([]byte("pwd\r")); err != nil {
		t.Fatalf("remote write: %v", err)
	}
	if got := string(connector.lastConn().written()); got != "pwd\r" {
		t.Fatalf("local pty received %q", got)
	}
	if got, _ := link.lastParams()["data"].([]byte); string(got) != "pwd\r" {
		t.Fatalf("host pty received %q", got)
	}
}
