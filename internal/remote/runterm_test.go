package remote

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// runTerminalBackend is the live-link fixture plus a host that streams one run's
// terminal as VT frames, the way the desktop App does.
type runTerminalBackend struct {
	*fakeBackend
	mu       sync.Mutex
	attached map[string]bool
	raw      [][]byte
	resizes  [][2]int
	detaches []string
	frame    ShellFrame
	// refuse answers terminal.attach with ErrNotReady, as a host whose run has
	// no terminal would.
	refuse bool
}

func newRunTerminalBackend() *runTerminalBackend {
	return &runTerminalBackend{fakeBackend: newFakeBackend(), attached: make(map[string]bool)}
}

func (b *runTerminalBackend) setFrame(frame ShellFrame) {
	b.mu.Lock()
	b.frame = frame
	b.mu.Unlock()
}

func (b *runTerminalBackend) rawBytes() [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][]byte(nil), b.raw...)
}

func (b *runTerminalBackend) resizeCalls() [][2]int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][2]int(nil), b.resizes...)
}

func (b *runTerminalBackend) detachCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.detaches...)
}

func (b *runTerminalBackend) attachCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.attached)
}

func (b *runTerminalBackend) RunTerminalAttach(id, runID string, cols, rows int) (ShellAttachResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refuse {
		return ShellAttachResult{}, ErrNotReady
	}
	b.attached[id+"\x00"+runID] = true
	return ShellAttachResult{Cols: cols, Rows: rows}, nil
}

func (b *runTerminalBackend) RunTerminalFrame(id, runID string) (ShellFrame, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.attached[id+"\x00"+runID] {
		return ShellFrame{}, false
	}
	frame := b.frame
	frame.RunID = runID
	b.frame.Data = nil
	if frame.Closed {
		// The end travels once, as the app's screen reports it.
		closed := frame.Closed
		b.frame = ShellFrame{}
		frame.Closed = closed
	}
	if len(frame.Data) == 0 && !frame.Closed {
		return ShellFrame{}, false
	}
	return frame, true
}

func (b *runTerminalBackend) RunTerminalRaw(id, runID string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.raw = append(b.raw, append([]byte(nil), data...))
	return nil
}

func (b *runTerminalBackend) RunTerminalResize(id, runID string, cols, rows int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resizes = append(b.resizes, [2]int{cols, rows})
	return nil
}

func (b *runTerminalBackend) RunTerminalDetach(id, runID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.attached, id+"\x00"+runID)
	b.detaches = append(b.detaches, runID)
}

// shortFrameInterval makes the publish tick deliver a frame on the next call.
func shortFrameInterval(t *testing.T) {
	t.Helper()
	old := shellFrameInterval
	shellFrameInterval = time.Millisecond
	t.Cleanup(func() { shellFrameInterval = old })
}

// TestServerRunTerminalAttachStreamsAndTakesInput covers the terminal.* family:
// attach names the run and answers its size, frames arrive as terminal.frame,
// and input and a resize reach the host's screen.
func TestServerRunTerminalAttachStreamsAndTakesInput(t *testing.T) {
	shortFrameInterval(t)
	backend := newRunTerminalBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "terminal.attach", map[string]any{
		"run_id": "run-1", "cols": 90, "rows": 30,
	})
	if !resp.OK {
		t.Fatalf("terminal.attach failed: %+v", resp.Error)
	}
	var size ShellAttachResult
	if err := json.Unmarshal(resp.Result, &size); err != nil || size.Cols != 90 || size.Rows != 30 {
		t.Fatalf("attach result = %s (%v)", resp.Result, err)
	}

	backend.setFrame(ShellFrame{Cols: 90, Rows: 30, Data: []byte("hello"), AtMS: 7})
	srv.Publish()
	var frame ShellFrame
	if err := json.Unmarshal(client.readEvent(t, "terminal.frame", 2*time.Second), &frame); err != nil {
		t.Fatal(err)
	}
	if frame.RunID != "run-1" || string(frame.Data) != "hello" || frame.Cols != 90 {
		t.Fatalf("frame = %+v", frame)
	}

	if resp = client.request(t, "terminal.raw", map[string]any{"run_id": "run-1", "data": []byte("ls\r")}); !resp.OK {
		t.Fatalf("terminal.raw failed: %+v", resp.Error)
	}
	raw := backend.rawBytes()
	if len(raw) != 1 || string(raw[0]) != "ls\r" {
		t.Fatalf("raw = %q", raw)
	}
	if resp = client.request(t, "terminal.resize", map[string]any{"run_id": "run-1", "cols": 120, "rows": 40}); !resp.OK {
		t.Fatalf("terminal.resize failed: %+v", resp.Error)
	}
	if got := backend.resizeCalls(); len(got) != 1 || got[0] != [2]int{120, 40} {
		t.Fatalf("resizes = %v", got)
	}

	// A refused size or a missing run id is bad_request, not a silent no-op.
	if resp = client.request(t, "terminal.resize", map[string]any{"run_id": "run-1", "cols": 0, "rows": 40}); resp.OK || resp.Error.Code != "bad_request" {
		t.Fatalf("zero size = %+v", resp)
	}
	if resp = client.request(t, "terminal.raw", map[string]any{"data": []byte("x")}); resp.OK || resp.Error.Code != "bad_request" {
		t.Fatalf("raw without a run = %+v", resp)
	}

	if resp = client.request(t, "terminal.detach", map[string]any{"run_id": "run-1"}); !resp.OK {
		t.Fatalf("terminal.detach failed: %+v", resp.Error)
	}
	if got := backend.detachCalls(); len(got) != 1 || got[0] != "run-1" {
		t.Fatalf("detaches = %v", got)
	}
}

// TestServerRunTerminalEndCarriesTheExit: a screen the host closes travels with
// its exit code, once, so the client's terminal can show the run's state.
func TestServerRunTerminalEndCarriesTheExit(t *testing.T) {
	shortFrameInterval(t)
	backend := newRunTerminalBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	if resp := client.request(t, "terminal.attach", map[string]any{
		"run_id": "run-1", "cols": 80, "rows": 24,
	}); !resp.OK {
		t.Fatalf("terminal.attach failed: %+v", resp.Error)
	}
	code := 3
	backend.setFrame(ShellFrame{Closed: true, ExitCode: &code, Error: "程序已退出", AtMS: 9})

	srv.Publish()
	var frame ShellFrame
	if err := json.Unmarshal(client.readEvent(t, "terminal.frame", 2*time.Second), &frame); err != nil {
		t.Fatal(err)
	}
	if !frame.Closed || frame.ExitCode == nil || *frame.ExitCode != 3 || frame.Error != "程序已退出" {
		t.Fatalf("end frame = %+v", frame)
	}
}

// TestServerRunTerminalNeedsTheBackend: a host that does not stream run
// terminals answers unsupported instead of pretending.
func TestServerRunTerminalNeedsTheBackend(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	for _, method := range []string{"terminal.attach", "terminal.raw", "terminal.resize", "terminal.detach"} {
		resp := client.request(t, method, map[string]any{
			"run_id": "run-1", "cols": 80, "rows": 24, "data": []byte("x"),
		})
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
			t.Fatalf("%s = %+v, want unsupported", method, resp)
		}
	}
}

// TestServerRunTerminalAttachFailure: a run the host cannot attach answers its
// own code, so the client shows the reason instead of an empty screen.
func TestServerRunTerminalAttachFailure(t *testing.T) {
	backend := newRunTerminalBackend()
	backend.refuse = true
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	resp := client.request(t, "terminal.attach", map[string]any{
		"run_id": "run-1", "cols": 80, "rows": 24,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "not_ready" {
		t.Fatalf("attach = %+v, want not_ready", resp)
	}
}

// TestServerRunTerminalFreesOnDisconnect: a connection that goes away frees the
// run screen it was streaming, so the host holds no mirror for a dead client.
func TestServerRunTerminalFreesOnDisconnect(t *testing.T) {
	backend := newRunTerminalBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	if resp := client.request(t, "terminal.attach", map[string]any{
		"run_id": "run-1", "cols": 80, "rows": 24,
	}); !resp.OK {
		t.Fatalf("terminal.attach failed: %+v", resp.Error)
	}
	if got := backend.attachCount(); got != 1 {
		t.Fatalf("attachments = %d, want 1", got)
	}
	client.close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if got := backend.detachCalls(); len(got) == 1 && got[0] == "run-1" && backend.attachCount() == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("disconnect left %d attachments and %d detaches",
				backend.attachCount(), len(backend.detachCalls()))
		}
		time.Sleep(5 * time.Millisecond)
	}
}
