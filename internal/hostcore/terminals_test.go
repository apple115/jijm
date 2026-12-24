package hostcore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

type terminalFakeHC struct {
	mu        sync.Mutex
	terms     map[string]hc.Terminal
	list      []hc.Terminal
	listErr   error
	read      hc.ReadResult
	readErr   error
	reads     []string
	runResult hc.RunResult
	runErr    error
	runGate   chan struct{}
	runs      []hc.RunSpec
	kills     []string
	rms       []string
	sends     []string
	keys      [][]string
	interrupt []string
}

func (f *terminalFakeHC) List(context.Context) (hc.ListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return hc.ListResult{}, f.listErr
	}
	return hc.ListResult{Terminals: append([]hc.Terminal(nil), f.list...)}, nil
}

func (f *terminalFakeHC) Get(context.Context, string) (hc.Terminal, error) {
	return hc.Terminal{}, nil
}

func (f *terminalFakeHC) Read(_ context.Context, address string, _ int) (hc.ReadResult, error) {
	f.mu.Lock()
	f.reads = append(f.reads, address)
	result, err := f.read, f.readErr
	f.mu.Unlock()
	return result, err
}

func (f *terminalFakeHC) Send(_ context.Context, address, text string, _ bool) (hc.SendResult, error) {
	f.mu.Lock()
	f.sends = append(f.sends, address+"|"+text)
	f.mu.Unlock()
	return hc.SendResult{}, nil
}

func (f *terminalFakeHC) Keys(_ context.Context, _ string, keys ...string) (hc.KeysResult, error) {
	f.mu.Lock()
	f.keys = append(f.keys, append([]string(nil), keys...))
	f.mu.Unlock()
	return hc.KeysResult{}, nil
}

func (f *terminalFakeHC) Interrupt(_ context.Context, address string) (hc.InterruptResult, error) {
	f.mu.Lock()
	f.interrupt = append(f.interrupt, address)
	f.mu.Unlock()
	return hc.InterruptResult{}, nil
}

func (f *terminalFakeHC) Run(_ context.Context, spec hc.RunSpec) (hc.RunResult, error) {
	f.mu.Lock()
	f.runs = append(f.runs, spec)
	gate := f.runGate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	result, err := f.runResult, f.runErr
	f.mu.Unlock()
	return result, err
}

func (f *terminalFakeHC) Kill(_ context.Context, address string) (hc.Terminal, error) {
	f.mu.Lock()
	f.kills = append(f.kills, address)
	f.mu.Unlock()
	return hc.Terminal{}, nil
}

func (f *terminalFakeHC) Rm(_ context.Context, address string) (hc.RemoveResult, error) {
	f.mu.Lock()
	f.rms = append(f.rms, address)
	f.mu.Unlock()
	return hc.RemoveResult{Removed: address}, nil
}

func (f *terminalFakeHC) counts() (runs, kills, rms int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs), len(f.kills), len(f.rms)
}

type terminalFakeConn struct {
	mu      sync.Mutex
	chunks  [][]byte
	wake    chan struct{}
	done    chan struct{}
	once    sync.Once
	written bytes.Buffer
	resizes [][2]int
	hook    func(uint16, uint16)
	closed  bool
}

func newTerminalFakeConn() *terminalFakeConn {
	return &terminalFakeConn{wake: make(chan struct{}, 1), done: make(chan struct{})}
}

func (c *terminalFakeConn) push(s string) {
	c.mu.Lock()
	c.chunks = append(c.chunks, []byte(s))
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *terminalFakeConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.chunks) > 0 {
			chunk := c.chunks[0]
			n := copy(p, chunk)
			if n == len(chunk) {
				c.chunks = c.chunks[1:]
			} else {
				c.chunks[0] = chunk[n:]
			}
			c.mu.Unlock()
			return n, nil
		}
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return 0, io.EOF
		}
		select {
		case <-c.wake:
		case <-c.done:
		}
	}
}

func (c *terminalFakeConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, io.ErrClosedPipe
	}
	return c.written.Write(p)
}

func (c *terminalFakeConn) Resize(cols, rows int) error {
	c.mu.Lock()
	c.resizes = append(c.resizes, [2]int{cols, rows})
	c.mu.Unlock()
	return nil
}

func (c *terminalFakeConn) Done() <-chan struct{} { return c.done }

func (c *terminalFakeConn) Close() error {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
		select {
		case c.wake <- struct{}{}:
		default:
		}
	})
	return nil
}

func (c *terminalFakeConn) SetResizeHook(fn func(cols, rows uint16)) {
	c.mu.Lock()
	c.hook = fn
	c.mu.Unlock()
}

func (c *terminalFakeConn) fireResize(cols, rows uint16) {
	c.mu.Lock()
	hook := c.hook
	c.mu.Unlock()
	if hook != nil {
		hook(cols, rows)
	}
}

func (c *terminalFakeConn) writtenText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.written.String()
}

func terminalWait(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true")
		}
		time.Sleep(time.Millisecond)
	}
}

func newTerminalHarness(t *testing.T, fake *terminalFakeHC) (*Terminals, func() []*terminalFakeConn, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var conns []*terminalFakeConn
	var addresses []string
	term := NewTerminals(TerminalsConfig{
		NewFrameStream: func(conn core.TerminalConn, cols, rows int) core.TerminalStream {
			return host.NewFrameStream(conn, cols, rows)
		},
		Post: func(fn func()) { fn() },
		Run: func(id string) (core.Run, bool) {
			switch id {
			case "r1":
				return core.Run{ID: "r1", Terminal: "run-1", State: "live"}, true
			case "done":
				return core.Run{ID: "done", Terminal: "run-done", State: "finished"}, true
			}
			return core.Run{}, false
		},
		Active:  func() (string, string) { return "", "/tmp" },
		Shell:   "/bin/sh",
		Changed: func() {},
		Notice:  func(string, bool) {},
	})
	term.hc = fake
	term.attach = func(_ context.Context, address string, _ hc.AttachOptions) (host.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		conn := newTerminalFakeConn()
		conns = append(conns, conn)
		addresses = append(addresses, address)
		return conn, nil
	}
	return term, func() []*terminalFakeConn {
			mu.Lock()
			defer mu.Unlock()
			return append([]*terminalFakeConn(nil), conns...)
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), addresses...)
		}
}

func TestTerminalsShellStartAdoptAndAttach(t *testing.T) {
	fake := &terminalFakeHC{
		list:      []hc.Terminal{{Address: "owned", State: "live", Labels: map[string]string{terminalLabel: "1", terminalNameLabel: "终端 7"}}},
		runResult: hc.RunResult{Terminal: hc.Terminal{Address: "new", State: "live"}},
	}
	term, conns, addresses := newTerminalHarness(t, fake)
	defer term.Stop()

	if err := term.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	terminalWait(t, func() bool { return term.ShellState().State == "connected" })
	if got := term.ShellState().Status; got != "运行中" {
		t.Fatalf("status = %q", got)
	}
	runs, _, _ := fake.counts()
	if runs != 0 {
		t.Fatalf("ShellStart started %d terminals, want adoption", runs)
	}
	if err := term.ShellStart(); err != nil {
		t.Fatalf("second ShellStart: %v", err)
	}

	result, err := term.ShellAttach("c1", 80, 24)
	if err != nil {
		t.Fatalf("ShellAttach: %v", err)
	}
	if result.Cols != 80 || result.Rows != 24 {
		t.Fatalf("attach size = %dx%d", result.Cols, result.Rows)
	}
	terminalWait(t, func() bool { return len(conns()) == 1 })
	conn := conns()[0]
	if addresses()[0] != "owned" {
		t.Fatalf("attached address = %q", addresses()[0])
	}
	terminalWait(t, func() bool { _, ok := term.ShellFrame("c1"); return ok })
	conn.push("hello")
	terminalWait(t, func() bool {
		frame, ok := term.ShellFrame("c1")
		return ok && string(frame.Data) == "hello"
	})
	if err := term.ShellInput("ls", true); err != nil {
		t.Fatalf("ShellInput: %v", err)
	}
	if got := conn.writtenText(); got != "ls\r" {
		t.Fatalf("written = %q", got)
	}
	if err := term.ShellKeys([]string{"ctrl+c"}); err != nil {
		t.Fatalf("ShellKeys: %v", err)
	}
	if got := conn.writtenText(); got != "ls\r\x03" {
		t.Fatalf("written after key = %q", got)
	}
	if err := term.ShellKeys([]string{"nope"}); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("bad key = %v", err)
	}
	if err := term.ShellResize(90, 30); err != nil {
		t.Fatalf("ShellResize: %v", err)
	}
	term.ShellDetach("c1")
}

func TestTerminalsShellStartRunsAndRestarts(t *testing.T) {
	fake := &terminalFakeHC{
		runGate:   make(chan struct{}),
		runResult: hc.RunResult{Terminal: hc.Terminal{Address: "shell-1", State: "live"}},
	}
	term, _, _ := newTerminalHarness(t, fake)
	defer term.Stop()

	if err := term.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	if got := term.ShellState().State; got != "starting" {
		t.Fatalf("state while start = %q", got)
	}
	close(fake.runGate)
	terminalWait(t, func() bool { return term.ShellState().State == "connected" })
	if got := term.ShellState().Cwd; got != "/tmp" {
		t.Fatalf("cwd = %q", got)
	}
	if err := term.ShellRestart(); err != nil {
		t.Fatalf("ShellRestart: %v", err)
	}
	terminalWait(t, func() bool {
		_, kills, rms := fake.counts()
		term.mu.Lock()
		address := term.shell.address
		term.mu.Unlock()
		return kills == 1 && rms == 1 && address == "shell-1"
	})
}

func TestTerminalsShellAttachFailureBecomesClosedFrame(t *testing.T) {
	term, _, _ := newTerminalHarness(t, &terminalFakeHC{})
	term.ApplySnapshot(hc.State{Terminals: map[string]hc.Terminal{
		"s1": {Address: "s1", State: "live", Labels: map[string]string{terminalLabel: "1"}},
	}})
	term.attach = func(context.Context, string, hc.AttachOptions) (host.Conn, error) {
		return nil, errors.New("no route")
	}
	if _, err := term.ShellAttach("c1", 80, 24); err != nil {
		t.Fatalf("ShellAttach: %v", err)
	}
	terminalWait(t, func() bool {
		frame, ok := term.ShellFrame("c1")
		return ok && frame.Closed && frame.Error == "no route"
	})
}

func TestTerminalsRunTerminalStreamAndResize(t *testing.T) {
	fake := &terminalFakeHC{}
	term, conns, addresses := newTerminalHarness(t, fake)
	defer term.Stop()

	if _, err := term.RunTerminalAttach("c1", "nope", 80, 24); !errors.Is(err, remote.ErrUnknownRun) {
		t.Fatalf("unknown run = %v", err)
	}
	result, err := term.RunTerminalAttach("c1", "r1", 80, 24)
	if err != nil {
		t.Fatalf("RunTerminalAttach: %v", err)
	}
	if result.Cols != 80 || result.Rows != 24 || addresses()[0] != "run-1" {
		t.Fatalf("attach = %+v address %q", result, addresses()[0])
	}
	conn := conns()[0]
	terminalWait(t, func() bool { _, ok := term.RunTerminalFrame("c1", "r1"); return ok })
	conn.push("run")
	terminalWait(t, func() bool {
		frame, ok := term.RunTerminalFrame("c1", "r1")
		return ok && frame.RunID == "r1" && string(frame.Data) == "run"
	})
	if err := term.RunTerminalRaw("c1", "r1", []byte("x")); err != nil {
		t.Fatalf("RunTerminalRaw: %v", err)
	}
	if got := conn.writtenText(); got != "x" {
		t.Fatalf("written = %q", got)
	}
	if err := term.RunTerminalResize("c1", "r1", 90, 30); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if err := term.RunTerminalResize("c1", "r1", 5000, 30); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("bad resize = %v", err)
	}
	term.RunTerminalDetach("c1", "r1")
	if err := term.RunTerminalRaw("c1", "r1", []byte("x")); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("raw after detach = %v", err)
	}
}

func TestTerminalsProjectTerminalAddressNeedsSnapshot(t *testing.T) {
	term, _, _ := newTerminalHarness(t, &terminalFakeHC{})
	defer term.Stop()

	if _, err := term.TerminalAddress(context.Background(), host.ProjectRef{TerminalAddress: "term:t7"}); err != nil {
		t.Fatalf("TerminalAddress: %v", err)
	}
	if _, err := term.RunTerminalAttach("c1", "term:t7", 80, 24); !errors.Is(err, remote.ErrUnknownRun) {
		t.Fatalf("unknown term = %v", err)
	}
	term.ApplySnapshot(hc.State{Terminals: map[string]hc.Terminal{"t7": {Address: "t7", State: "live"}}})
	if _, err := term.RunTerminalAttach("c1", "term:t7", 80, 24); err != nil {
		t.Fatalf("known term = %v", err)
	}
}

func TestTerminalsTextReadAndOldScreen(t *testing.T) {
	fake := &terminalFakeHC{read: hc.ReadResult{Text: "hello\nworld", Complete: true}}
	term, _, _ := newTerminalHarness(t, fake)
	defer term.Stop()

	term.RequestTerminal("r1")
	terminalWait(t, func() bool {
		text, ok := term.Terminal("r1")
		return ok && text.Address == "run-1" && text.Text == "hello\nworld" && text.Complete
	})
	text, _ := term.Terminal("r1")
	if text.AtMS == 0 {
		t.Fatal("text has no timestamp")
	}

	term.ApplySnapshot(hc.State{Terminals: map[string]hc.Terminal{
		"s1": {Address: "s1", State: "live", Labels: map[string]string{terminalLabel: "1"}},
	}})
	fake.mu.Lock()
	fake.read = hc.ReadResult{Text: "shell"}
	fake.mu.Unlock()
	terminalWait(t, func() bool {
		result := term.ShellText()
		return result.State == "connected" && result.Text == "shell"
	})
}

func TestTerminalsStopClosesSessions(t *testing.T) {
	term, conns, _ := newTerminalHarness(t, &terminalFakeHC{})
	if _, err := term.RunTerminalAttach("c1", "r1", 80, 24); err != nil {
		t.Fatalf("attach: %v", err)
	}
	conn := conns()[0]
	term.Stop()
	select {
	case <-conn.done:
	case <-time.After(time.Second):
		t.Fatal("Stop left an attach open")
	}
	if err := term.RunTerminalRaw("c1", "r1", []byte("x")); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("raw after Stop = %v", err)
	}
}

func TestTerminalsShellStartIsIdempotentWhileStarting(t *testing.T) {
	fake := &terminalFakeHC{
		runGate:   make(chan struct{}),
		runResult: hc.RunResult{Terminal: hc.Terminal{Address: "shell-1", State: "live"}},
	}
	term, _, _ := newTerminalHarness(t, fake)
	defer term.Stop()

	if err := term.ShellStart(); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := term.ShellStart(); err != nil {
		t.Fatalf("second start: %v", err)
	}
	close(fake.runGate)
	terminalWait(t, func() bool { return term.ShellState().State == "connected" })
	if runs, _, _ := fake.counts(); runs != 1 {
		t.Fatalf("ShellStart ran %d shells, want 1", runs)
	}
}

func TestTerminalsShellRestartWithoutShellUsesActiveTarget(t *testing.T) {
	fake := &terminalFakeHC{
		runResult: hc.RunResult{Terminal: hc.Terminal{Address: "shell-1", State: "live"}},
	}
	term, _, _ := newTerminalHarness(t, fake)
	defer term.Stop()

	if err := term.ShellRestart(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	terminalWait(t, func() bool { return term.ShellState().State == "connected" })
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.runs) != 1 || fake.runs[0].Cwd != "/tmp" {
		t.Fatalf("runs = %+v", fake.runs)
	}
}

func TestTerminalsFrameStreamWakesPublishImmediately(t *testing.T) {
	var wakes atomic.Int32
	woke := make(chan struct{}, 16)
	var mu sync.Mutex
	var conns []*terminalFakeConn
	term := NewTerminals(TerminalsConfig{
		NewFrameStream: func(conn core.TerminalConn, cols, rows int) core.TerminalStream {
			return host.NewFrameStream(conn, cols, rows)
		},
		Post: func(fn func()) { fn() },
		Run: func(id string) (core.Run, bool) {
			if id == "r1" {
				return core.Run{ID: "r1", Terminal: "run-1", State: "live"}, true
			}
			return core.Run{}, false
		},
		Active:  func() (string, string) { return "", "/tmp" },
		Shell:   "/bin/sh",
		Changed: func() {},
		Wake: func() {
			wakes.Add(1)
			select {
			case woke <- struct{}{}:
			default:
			}
		},
		Notice: func(string, bool) {},
	})
	term.hc = &terminalFakeHC{}
	term.attach = func(context.Context, string, hc.AttachOptions) (host.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		conn := newTerminalFakeConn()
		conns = append(conns, conn)
		return conn, nil
	}
	defer term.Stop()

	if _, err := term.RunTerminalAttach("c1", "r1", 80, 24); err != nil {
		t.Fatalf("RunTerminalAttach: %v", err)
	}
	drain := func() {
		for {
			select {
			case <-woke:
			default:
				return
			}
		}
	}
	awaitWake := func(label string) {
		t.Helper()
		select {
		case <-woke:
		case <-time.After(time.Second):
			t.Fatalf("Wake did not fire on %s", label)
		}
	}
	drain()
	before := wakes.Load()
	conns[0].push("run-bytes")
	awaitWake("RunTerminalAttach data")
	if wakes.Load() <= before {
		t.Fatalf("expected Wake count increment for run attach")
	}

	term.ApplySnapshot(hc.State{Terminals: map[string]hc.Terminal{
		"s1": {Address: "s1", State: "live", Labels: map[string]string{terminalLabel: "1"}},
	}})
	if _, err := term.ShellAttach("c1", 80, 24); err != nil {
		t.Fatalf("ShellAttach: %v", err)
	}
	terminalWait(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(conns) == 2
	})
	terminalWait(t, func() bool {
		return term.anyShellStream() != nil
	})
	drain()
	before = wakes.Load()
	conns[1].push("shell-bytes")
	awaitWake("ShellAttach data")
	if wakes.Load() <= before {
		t.Fatalf("expected Wake count increment for shell attach")
	}
}
