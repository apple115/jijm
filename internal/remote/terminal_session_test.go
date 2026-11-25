package remote

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

// bothFamiliesBackend serves the personal shell and one run's terminal on the
// same host, which is what the merged session interface has to keep apart.
type bothFamiliesBackend struct {
	*fakeBackend
	shellFrameBackend
	runTerminalBackend
}

func newBothFamiliesBackend() *bothFamiliesBackend {
	base := newFakeBackend()
	return &bothFamiliesBackend{
		fakeBackend:        base,
		shellFrameBackend:  shellFrameBackend{fakeBackend: base},
		runTerminalBackend: runTerminalBackend{fakeBackend: base, attached: map[string]bool{}},
	}
}

// TestServerTerminalFamiliesShareOneConnection is the merged key space: one
// connection streams the personal shell ("") and a run at the same time, each
// in its own event name, and detaching one leaves the other untouched.
func TestServerTerminalFamiliesShareOneConnection(t *testing.T) {
	shortFrameInterval(t)
	backend := newBothFamiliesBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	if resp := client.request(t, "shell.watch", nil); !resp.OK {
		t.Fatalf("shell.watch failed: %+v", resp.Error)
	}
	if resp := client.request(t, "shell.attach", map[string]any{"cols": 90, "rows": 30}); !resp.OK {
		t.Fatalf("shell.attach failed: %+v", resp.Error)
	}
	if resp := client.request(t, "terminal.attach", map[string]any{"run_id": "run-1", "cols": 100, "rows": 40}); !resp.OK {
		t.Fatalf("terminal.attach failed: %+v", resp.Error)
	}

	// One Publish tick fills both screens; each travels in its own event.
	backend.queueFrame([]byte("shell"), 90, 30)
	backend.setFrame(ShellFrame{Data: []byte("run")})
	time.Sleep(2 * time.Millisecond)
	srv.Publish()

	shell := readTerminalFrame(t, client, "shell.frame")
	if string(shell.Data) != "shell" || shell.RunID != "" {
		t.Fatalf("shell.frame = %+v", shell)
	}
	run := readTerminalFrame(t, client, "terminal.frame")
	if string(run.Data) != "run" || run.RunID != "run-1" {
		t.Fatalf("terminal.frame = %+v", run)
	}

	// Detaching the shell frees only the shell: the run is still attached and
	// still streams, and the host was not told to detach the run.
	if resp := client.request(t, "shell.detach", nil); !resp.OK {
		t.Fatalf("shell.detach failed: %+v", resp.Error)
	}
	if _, _, _, shellDetaches := backend.shellFrameBackend.streamState(); len(shellDetaches) != 1 {
		t.Fatalf("shell detaches = %v, want one", shellDetaches)
	}
	if runs := backend.runTerminalBackend.detachCalls(); len(runs) != 0 {
		t.Fatalf("detaching the shell detached runs %v", runs)
	}
	backend.setFrame(ShellFrame{Data: []byte("run2")})
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	if got := readTerminalFrame(t, client, "terminal.frame"); string(got.Data) != "run2" {
		t.Fatalf("terminal.frame after the shell detach = %+v", got)
	}

	// And the other way round: a run detach leaves the shell attachable and
	// silent about the run.
	if resp := client.request(t, "terminal.detach", map[string]any{"run_id": "run-1"}); !resp.OK {
		t.Fatalf("terminal.detach failed: %+v", resp.Error)
	}
	if runs := backend.runTerminalBackend.detachCalls(); len(runs) != 1 || runs[0] != "run-1" {
		t.Fatalf("run detaches = %v", runs)
	}
	backend.setFrame(ShellFrame{Data: []byte("run3")})
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	if _, err := client.readFrame(150 * time.Millisecond); err == nil {
		t.Fatal("a detached run still pushed a frame")
	}

	// Re-attaching the shell works on the same connection.
	if resp := client.request(t, "shell.attach", map[string]any{"cols": 90, "rows": 30}); !resp.OK {
		t.Fatalf("second shell.attach failed: %+v", resp.Error)
	}
	backend.queueFrame([]byte("shell3"), 90, 30)
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	if got := readTerminalFrame(t, client, "shell.frame"); string(got.Data) != "shell3" {
		t.Fatalf("shell.frame after re-attach = %+v", got)
	}
}

func TestServerTerminalPublishDropsFrameFromReplacedAttachment(t *testing.T) {
	backend := newRunTerminalBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	params := map[string]any{"run_id": "run-1", "cols": 100, "rows": 40}
	if resp := client.request(t, "terminal.attach", params); !resp.OK {
		t.Fatalf("terminal.attach: %+v", resp.Error)
	}
	backend.setFrame(ShellFrame{Data: []byte("before detach")})
	batch := srv.CollectPublish()
	if resp := client.request(t, "terminal.detach", params); !resp.OK {
		t.Fatalf("terminal.detach: %+v", resp.Error)
	}
	if resp := client.request(t, "terminal.attach", params); !resp.OK {
		t.Fatalf("terminal.attach after detach: %+v", resp.Error)
	}
	backend.setFrame(ShellFrame{Data: []byte("after attach")})
	srv.FlushPublish(batch)
	srv.Publish()
	if got := readTerminalFrame(t, client, "terminal.frame"); string(got.Data) != "after attach" {
		t.Fatalf("first frame on the new attachment = %q, want after attach", got.Data)
	}
}

// readTerminalFrame reads one frame event of the named family.
func readTerminalFrame(t *testing.T, client *testClient, event string) ShellFrame {
	t.Helper()
	var frame ShellFrame
	raw := client.readEvent(t, event, 2*time.Second)
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("%s: %v", event, err)
	}
	return frame
}

// TestServerShellAttachIgnoresRunID keeps the old alias exact: shell.attach is
// the personal shell whatever extra fields a client sends, because the shell
// family has no run id on the wire.
func TestServerShellAttachIgnoresRunID(t *testing.T) {
	shortFrameInterval(t)
	backend := newBothFamiliesBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	if resp := client.request(t, "shell.attach", map[string]any{
		"run_id": "run-1", "cols": 90, "rows": 30,
	}); !resp.OK {
		t.Fatalf("shell.attach failed: %+v", resp.Error)
	}
	if attaches, _, _, _ := backend.shellFrameBackend.streamState(); len(attaches) != 1 {
		t.Fatalf("the shell attach was not the one called: %+v", attaches)
	}
	if got := backend.runTerminalBackend.attachCount(); got != 0 {
		t.Fatalf("shell.attach attached %d run terminals, want 0", got)
	}

	// The frame still travels as shell.frame with no run id.
	backend.queueFrame([]byte("mirror"), 90, 30)
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	frame := readTerminalFrame(t, client, "shell.frame")
	if string(frame.Data) != "mirror" || frame.RunID != "" {
		t.Fatalf("shell.frame = %+v", frame)
	}
}

// TestServerTerminalFamiliesAreServedSeparately checks the per-family answer a
// client shows: a host that streams only the shell still refuses terminal.*
// with the run-terminal reason, and a host that streams only runs refuses
// shell.* with the shell reason.
func TestServerTerminalFamiliesAreServedSeparately(t *testing.T) {
	shellOnly := &shellFrameBackend{fakeBackend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, shellOnly)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	resp := client.request(t, "terminal.attach", map[string]any{"run_id": "run-1", "cols": 80, "rows": 24})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" ||
		resp.Error.Message != "the host does not stream run terminals" {
		t.Fatalf("terminal.attach on a shell-only host = %+v", resp)
	}
	if resp := client.request(t, "shell.attach", map[string]any{"cols": 80, "rows": 24}); !resp.OK {
		t.Fatalf("shell.attach on a shell-only host failed: %+v", resp.Error)
	}

	runsOnly := newRunTerminalBackend()
	srv2, device2, certPEM2 := newTestServerWith(t, runsOnly)
	client2 := dialTestClient(t, srv2.Addr().String(), certPEM2, device2)
	client2.readEvent(t, "hello", 2*time.Second)
	srv2.Publish()
	client2.readEvent(t, "chats", 2*time.Second)
	client2.readEvent(t, "runs", 2*time.Second)
	client2.readEvent(t, "projects", 2*time.Second)

	resp = client2.request(t, "shell.attach", map[string]any{"cols": 80, "rows": 24})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" ||
		resp.Error.Message != "the host does not stream its shell terminal" {
		t.Fatalf("shell.attach on a runs-only host = %+v", resp)
	}
	if resp := client2.request(t, "terminal.attach", map[string]any{"run_id": "run-1", "cols": 80, "rows": 24}); !resp.OK {
		t.Fatalf("terminal.attach on a runs-only host failed: %+v", resp.Error)
	}
}

// TestServerTerminalFamiliesRejectBadRequests keeps each family's own error
// text for a malformed request, which a client shows verbatim.
func TestServerTerminalFamiliesRejectBadRequests(t *testing.T) {
	shortFrameInterval(t)
	backend := newBothFamiliesBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	cases := []struct {
		method string
		params map[string]any
		code   string
		text   string
	}{
		{"terminal.attach", map[string]any{"cols": 80, "rows": 24}, "bad_request", "run_id required"},
		{"terminal.attach", map[string]any{"run_id": "run-1", "cols": 0, "rows": 24}, "bad_request", "cols and rows must be a terminal size"},
		{"shell.attach", map[string]any{"cols": -1, "rows": 24}, "bad_request", "cols and rows must be a terminal size"},
		{"terminal.raw", map[string]any{"run_id": "run-1"}, "bad_request", "malformed params"},
		{"shell.raw", map[string]any{}, "bad_request", "malformed params"},
		{"terminal.resize", map[string]any{"cols": 80, "rows": 24}, "bad_request", "run_id required"},
		{"shell.resize", map[string]any{"cols": 0, "rows": 24}, "bad_request", "cols and rows must be a terminal size"},
		{"terminal.detach", map[string]any{}, "bad_request", "run_id required"},
	}
	for _, tc := range cases {
		resp := client.request(t, tc.method, tc.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != tc.code || resp.Error.Message != tc.text {
			t.Fatalf("%s %v = %+v, want %s %q", tc.method, tc.params, resp, tc.code, tc.text)
		}
	}

	// A frame split across events still names the size only on the first one
	// and the end only on the last, for both families.
	big := bytes.Repeat([]byte("r"), MaxShellFrameBytes+5)
	if resp := client.request(t, "terminal.attach", map[string]any{"run_id": "run-1", "cols": 100, "rows": 40}); !resp.OK {
		t.Fatalf("terminal.attach failed: %+v", resp.Error)
	}
	exit := 3
	backend.setFrame(ShellFrame{Data: big, Cols: 100, Rows: 40, Closed: true, ExitCode: &exit})
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	var got []byte
	parts := 0
	for len(got) < len(big) {
		frame := readTerminalFrame(t, client, "terminal.frame")
		if parts == 0 && (frame.Cols != 100 || frame.Rows != 40) {
			t.Fatalf("first part size = %dx%d", frame.Cols, frame.Rows)
		}
		if parts > 0 && (frame.Cols != 0 || frame.Rows != 0) {
			t.Fatalf("a continued part named a size: %+v", frame)
		}
		got = append(got, frame.Data...)
		parts++
		if len(got) == len(big) && (!frame.Closed || frame.ExitCode == nil || *frame.ExitCode != 3) {
			t.Fatalf("the end facts are on the last part: %+v", frame)
		}
	}
	if !bytes.Equal(got, big) || parts < 2 {
		t.Fatalf("frame reassembled to %d bytes in %d parts", len(got), parts)
	}
}

// TestServerTerminalRawChecksTheRunBeforeThePayload keeps the validation order
// a client's error text depends on: a terminal.raw without a run id says so
// even when its payload is also empty, exactly as before the two families were
// merged.
func TestServerTerminalRawChecksTheRunBeforeThePayload(t *testing.T) {
	backend := newBothFamiliesBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	resp := client.request(t, "terminal.raw", map[string]any{"data": []byte{}})
	if resp.OK || resp.Error == nil || resp.Error.Message != "run_id required" {
		t.Fatalf("terminal.raw without a run id = %+v", resp)
	}
	// The shell family has no run id, so an empty payload is the malformed
	// part and says so.
	resp = client.request(t, "shell.raw", map[string]any{"data": []byte{}})
	if resp.OK || resp.Error == nil || resp.Error.Message != "malformed params" {
		t.Fatalf("shell.raw with an empty payload = %+v", resp)
	}
}
