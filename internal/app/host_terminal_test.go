package app

import (
	"context"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

// hostTerminalAttach runs one attachment through the local host while the
// harness keeps draining the UI-loop posts the shell's start needs.
func (h *shellHarness) hostTerminalAttach(t *testing.T, ref host.ProjectRef, cols, rows int) (host.Conn, error) {
	t.Helper()
	type result struct {
		conn host.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := h.app.localTerminalHost().Terminal().Attach(context.Background(), ref, cols, rows)
		ch <- result{conn: conn, err: err}
	}()
	var got result
	h.waitFor("the host attachment", func() bool {
		select {
		case got = <-ch:
			return true
		default:
			return false
		}
	})
	return got.conn, got.err
}

// TestLocalTerminalHostAttachesThePersonalShell is the local half of the
// interface: an attachment with no run id starts (or adopts) the same personal
// terminal the sidebar lists, follows the same hc address, carries the size it
// asked for, and writes what the terminal produces to that pty.
func TestLocalTerminalHostAttachesThePersonalShell(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.terminal.attach = h.attach
	a.post = func(fn func()) { h.posted <- fn }
	a.cwd = "/w"

	conn, err := h.hostTerminalAttach(t, host.ProjectRef{}, 90, 30)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer conn.Close()
	h.waitFor("the personal terminal to go live", func() bool {
		item := a.terminals.selected
		return item != nil && item.phase == shellLive
	})

	calls := h.attachCalls()
	if len(calls) == 0 {
		t.Fatal("the attach never reached hc")
	}
	last := calls[len(calls)-1]
	if item := a.terminals.selected; item == nil || last.address != item.address {
		t.Fatalf("the attachment used %q, the sidebar terminal uses %+v", last.address, item)
	}
	if last.opts.Cols != 90 || last.opts.Rows != 30 {
		t.Fatalf("attach size = %dx%d, want 90x30", last.opts.Cols, last.opts.Rows)
	}

	if _, err := conn.Write([]byte("pwd\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	pty := h.connFor(last.address)
	if pty == nil {
		t.Fatal("the attach left no stream on the shell's address")
	}
	pty.mu.Lock()
	written := string(pty.written)
	pty.mu.Unlock()
	if written != "pwd\r" {
		t.Fatalf("the pty received %q, want the typed bytes", written)
	}

	if err := conn.Resize(120, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	pty.mu.Lock()
	resizes := append([][2]int(nil), pty.resizes...)
	pty.mu.Unlock()
	if len(resizes) == 0 || resizes[len(resizes)-1] != [2]int{120, 40} {
		t.Fatalf("pty resizes = %v, want the attachment's size", resizes)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("Close did not end the attachment")
	}
	if !pty.isClosed() {
		t.Fatal("closing the attachment left the hc stream open")
	}
}

// TestLocalTerminalHostReportsTheShellState: a shell that failed is not waited
// on forever; the attachment says the host has no screen.
func TestLocalTerminalHostReportsTheShellState(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	h.runner.runErr = context.DeadlineExceeded
	a.post = func(fn func()) { h.posted <- fn }
	a.cwd = "/w"

	if _, err := h.hostTerminalAttach(t, host.ProjectRef{}, 80, 24); err == nil {
		t.Fatal("a failed shell still produced an attachment")
	}
}

// TestLocalTerminalHostAttachesOneRun: a run id resolves that run's own hc
// address instead of the personal shell.
func TestLocalTerminalHostAttachesOneRun(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.terminal.attach = h.attach
	a.post = func(fn func()) { h.posted <- fn }
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellRunTerminal("t7", "run1", "/srv/run"),
	}})
	a.runs = []Run{{ID: "run1", Terminal: "t7", State: "live"}}

	conn, err := h.hostTerminalAttach(t, host.ProjectRef{RunID: "run1"}, 80, 24)
	if err != nil {
		t.Fatalf("run attach: %v", err)
	}
	defer conn.Close()
	calls := h.attachCalls()
	if got := calls[len(calls)-1].address; got != "t7" {
		t.Fatalf("the run attachment used %q, want t7", got)
	}
	if item := a.terminals.selected; item != nil {
		t.Fatalf("attaching a run started a personal terminal: %+v", item)
	}
}
