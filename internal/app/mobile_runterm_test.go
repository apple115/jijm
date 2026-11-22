package app

import (
	"context"
	"io"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

// The host side of a run-terminal attachment: this Mac opens the run's hc
// stream, mirrors its own emulator of it, and turns typing, resizing, ending and
// detaching into the same facts the client's terminal needs.

// runTerminalAttachHost drives one host-side attach while the harness drains the
// UI-loop posts it needs.
func (h *shellHarness) runTerminalAttachHost(id, runID string, cols, rows int) (remote.ShellAttachResult, error) {
	h.t.Helper()
	type result struct {
		reply remote.ShellAttachResult
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		reply, err := h.app.RunTerminalAttach(id, runID, cols, rows)
		ch <- result{reply: reply, err: err}
	}()
	var got result
	h.waitFor("the host-side run terminal attach", func() bool {
		select {
		case got = <-ch:
			return true
		default:
			return false
		}
	})
	return got.reply, got.err
}

func newRunTerminalHostHarness(t *testing.T) *shellHarness {
	t.Helper()
	h := newShellHarness(t)
	a := h.app
	a.terminal.attach = h.attach
	a.post = func(fn func()) { h.posted <- fn }
	a.runs = []Run{{ID: "run1", Terminal: "t7", State: "live"}}
	t.Cleanup(a.closeRunTerminals)
	return h
}

// TestRunTerminalHostStreamsTheRunScreen: terminal.attach opens the run's hc
// stream, and the mirror's frames carry the screen the run wrote. Typing and a
// resize reach that same stream, and detach closes it.
func TestRunTerminalHostStreamsTheRunScreen(t *testing.T) {
	h := newRunTerminalHostHarness(t)
	a := h.app

	reply, err := h.runTerminalAttachHost("c1", "run1", 90, 30)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if reply.Cols != 90 || reply.Rows != 30 {
		t.Fatalf("attach size = %dx%d, want 90x30", reply.Cols, reply.Rows)
	}
	calls := h.attachCalls()
	if len(calls) != 1 || calls[0].address != "t7" {
		t.Fatalf("the host attached %+v, want the run's t7", calls)
	}
	pty := h.connFor("t7")
	if pty == nil {
		t.Fatal("the run has no host stream")
	}

	// The run writes; the next frame carries what brings a client's terminal
	// to the same screen.
	pty.feed("\x1b[32m$ go test\x1b[0m\r\nok\r\n")
	deadline := time.Now().Add(5 * time.Second)
	for {
		frame, ok := a.RunTerminalFrame("c1", "run1")
		if ok && len(frame.Data) > 0 {
			if frame.RunID != "run1" {
				t.Fatalf("frame names run %q", frame.RunID)
			}
			if frame.Cols != 90 || frame.Rows != 30 {
				t.Fatalf("frame size = %dx%d, want the screen's", frame.Cols, frame.Rows)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the mirrored screen never produced a frame")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Typing goes to the same pty.
	if err := a.RunTerminalRaw("c1", "run1", []byte("ls\r")); err != nil {
		t.Fatalf("raw: %v", err)
	}
	pty.mu.Lock()
	written := string(pty.written)
	pty.mu.Unlock()
	if written != "ls\r" {
		t.Fatalf("the run's pty received %q", written)
	}

	// A resize reaches the pty too.
	if err := a.RunTerminalResize("c1", "run1", 120, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	// The terminal tells its Conn from its own goroutine, so the size lands a
	// moment later.
	deadline = time.Now().Add(5 * time.Second)
	for {
		pty.mu.Lock()
		resizes := append([][2]int(nil), pty.resizes...)
		pty.mu.Unlock()
		if len(resizes) > 0 && resizes[len(resizes)-1] == [2]int{120, 40} {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run's pty resizes = %v, want 120x40", resizes)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Detach closes the screen and the stream it reads.
	a.RunTerminalDetach("c1", "run1")
	if _, ok := a.RunTerminalFrame("c1", "run1"); ok {
		t.Fatal("a detached screen still produces frames")
	}
	if !pty.isClosed() {
		t.Fatal("detach left the run's hc stream open")
	}
}

// TestRunTerminalHostReportsTheExit: a run whose stream ends sends its last
// screen and then the end with the exit code, once.
func TestRunTerminalHostReportsTheExit(t *testing.T) {
	h := newRunTerminalHostHarness(t)
	a := h.app

	if _, err := h.runTerminalAttachHost("c1", "run1", 80, 24); err != nil {
		t.Fatalf("attach: %v", err)
	}
	pty := h.connFor("t7")
	pty.feed("$ exit\r\n")
	code := int32(7)
	closeErr := &hc.AttachCloseError{ExitCode: &code, Reason: "程序已退出"}
	pty.end(closeErr)
	// The host records the end on the UI thread, as the stream's watcher does.
	h.waitFor("the run's end", func() bool {
		screen := a.runTerminalScreens()[runTerminalKey("c1", "run1")]
		return screen != nil && screen.closed
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		frame, ok := a.RunTerminalFrame("c1", "run1")
		if ok && frame.Closed {
			if frame.ExitCode == nil || *frame.ExitCode != 7 {
				t.Fatalf("the closed frame carries exit %v, want 7", frame.ExitCode)
			}
			if frame.Error != "程序已退出" {
				t.Fatalf("the closed frame reason = %q", frame.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the run's end never reached the client's frame")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, ok := a.RunTerminalFrame("c1", "run1"); ok {
		t.Fatal("the run's end was reported twice")
	}
}

// TestRunTerminalHostKeepsTheAttachAlive: an hc attach stream ends when its
// context does, so a successful attach must keep that context until the
// attachment is freed. Cancelling it with the attach request would show a
// live run's screen as ended at once.
func TestRunTerminalHostKeepsTheAttachAlive(t *testing.T) {
	h := newRunTerminalHostHarness(t)
	a := h.app
	// A seam whose stream ends with its context, exactly as hc.Attach's does.
	a.terminal.attach = func(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
		conn := newFakeTermConn(address, opts.Cols, opts.Rows)
		go func() {
			<-ctx.Done()
			conn.end(ctx.Err())
		}()
		h.mu.Lock()
		h.conns = append(h.conns, conn)
		h.mu.Unlock()
		return conn, nil
	}
	if _, err := h.runTerminalAttachHost("c1", "run1", 80, 24); err != nil {
		t.Fatalf("attach: %v", err)
	}
	pty := h.connFor("t7")
	if pty == nil {
		t.Fatal("the run has no host stream")
	}
	// Give the stream's watcher and the UI loop every chance to record an end
	// that must not happen.
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case fn := <-h.posted:
			fn()
		case <-time.After(5 * time.Millisecond):
		}
	}
	screen := a.runTerminalScreens()[runTerminalKey("c1", "run1")]
	if screen == nil {
		t.Fatal("the attach did not install its screen")
	}
	if screen.closed || pty.isClosed() {
		t.Fatal("a successful run attach ended immediately")
	}
	if frame, ok := a.RunTerminalFrame("c1", "run1"); ok && frame.Closed {
		t.Fatal("the client was told the live run's screen ended")
	}
	// Detach is what frees it.
	a.RunTerminalDetach("c1", "run1")
	if !pty.isClosed() {
		t.Fatal("detach left the run's stream open")
	}
}

// TestRunTerminalHostRefusesAnUnmirrorableScreen: a screen that cannot be
// mirrored leaves the client one disabled state rather than a broken stream.
func TestRunTerminalHostRefusesAnUnmirrorableScreen(t *testing.T) {
	h := newRunTerminalHostHarness(t)
	a := h.app
	a.terminal.newTerm = func(io.ReadWriteCloser, bool) (terminalScreen, error) {
		return newFakeTermScreen(), nil
	}
	if _, err := h.runTerminalAttachHost("c1", "run1", 80, 24); err == nil {
		t.Fatal("an unmirrorable screen produced an attachment")
	}
	if got := a.runTerminalScreens(); len(got) != 0 {
		t.Fatalf("a refused attach left %d screens", len(got))
	}
	if !h.connFor("t7").isClosed() {
		t.Fatal("a refused attach left the run's hc stream open")
	}
}

// TestRunTerminalHostStreamsProjectTerminalByAddress: terminal.attach also
// resolves `term:<address>` for project terminals, streaming colored VT frames
// and forwarding raw input and resizes to that terminal's hc stream.
func TestRunTerminalHostStreamsProjectTerminalByAddress(t *testing.T) {
	h := newRunTerminalHostHarness(t)
	a := h.app
	a.state.Terminals["pt-42"] = hc.Terminal{
		Address: "pt-42",
		State:   "live",
		Labels:  map[string]string{terminalProjectLabel: "proj-1"},
	}

	reply, err := h.runTerminalAttachHost("c1", "term:pt-42", 80, 24)
	if err != nil {
		t.Fatalf("project terminal attach: %v", err)
	}
	if reply.Cols != 80 || reply.Rows != 24 {
		t.Fatalf("attach size = %dx%d, want 80x24", reply.Cols, reply.Rows)
	}
	pty := h.connFor("pt-42")
	if pty == nil {
		t.Fatal("project terminal has no host stream")
	}
	pty.feed("\x1b[36mhello\x1b[0m\r\n")
	deadline := time.Now().Add(5 * time.Second)
	for {
		frame, ok := a.RunTerminalFrame("c1", "term:pt-42")
		if ok && len(frame.Data) > 0 {
			if frame.RunID != "term:pt-42" {
				t.Fatalf("frame run_id = %q, want term:pt-42", frame.RunID)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("project terminal mirror never produced a frame")
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.RunTerminalDetach("c1", "term:pt-42")
	if !pty.isClosed() {
		t.Fatal("detach left the project terminal stream open")
	}
}
