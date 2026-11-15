package remote

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The shell methods make fakeBackend a full Backend again. They are here
// rather than in server_test.go so the personal-shell coverage stays in one
// file.
func (b *fakeBackend) ShellState() ShellStatusResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shellStatus
}

func (b *fakeBackend) ShellStart() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shellStarts++
	return b.shellStartErr
}

func (b *fakeBackend) ShellRestart() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shellRestarts++
	return b.shellRestartErr
}

func (b *fakeBackend) ShellText() ShellTextResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shellTextReads++
	return ShellTextResult{
		ShellStatusResult: b.shellStatus,
		Text:              b.shellText,
		AtMS:              b.shellAtMS,
	}
}

func (b *fakeBackend) ShellInput(text string, enter bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shellInputErr != nil {
		return b.shellInputErr
	}
	b.shellInputs = append(b.shellInputs, shellInputCall{text: text, enter: enter})
	return nil
}

func (b *fakeBackend) ShellKeys(keys []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shellKeysErr != nil {
		return b.shellKeysErr
	}
	b.shellKeyCalls = append(b.shellKeyCalls, append([]string(nil), keys...))
	return nil
}

func (b *fakeBackend) shellInputCalls() []shellInputCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]shellInputCall(nil), b.shellInputs...)
}

func (b *fakeBackend) shellKeyRequests() [][]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([][]string, len(b.shellKeyCalls))
	for i, keys := range b.shellKeyCalls {
		out[i] = append([]string(nil), keys...)
	}
	return out
}

func (b *fakeBackend) setShellStatus(status ShellStatusResult) {
	b.mu.Lock()
	b.shellStatus = status
	b.mu.Unlock()
}

func (b *fakeBackend) setShellText(text string) {
	b.mu.Lock()
	b.shellText = text
	b.mu.Unlock()
}

func (b *fakeBackend) shellCounts() (starts, restarts, reads int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shellStarts, b.shellRestarts, b.shellTextReads
}

func TestServerShellStatusStartRestart(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "shell.status", nil)
	if !resp.OK {
		t.Fatalf("shell.status failed: %+v", resp.Error)
	}
	var status ShellStatusResult
	if err := json.Unmarshal(resp.Result, &status); err != nil {
		t.Fatalf("status result %s: %v", resp.Result, err)
	}
	if status.State != "connected" || status.Status != "已连接" || status.Host != "local" ||
		status.Cwd != "/tmp/jijm" || !status.Running {
		t.Fatalf("status = %+v", status)
	}

	for _, method := range []string{"shell.start", "shell.restart"} {
		resp = client.request(t, method, nil)
		if !resp.OK {
			t.Fatalf("%s failed: %+v", method, resp.Error)
		}
		var after ShellStatusResult
		if err := json.Unmarshal(resp.Result, &after); err != nil || after.State != "connected" {
			t.Fatalf("%s result = %s (%v)", method, resp.Result, err)
		}
	}
	starts, restarts, _ := backend.shellCounts()
	if starts != 1 || restarts != 1 {
		t.Fatalf("starts = %d restarts = %d, want 1 each", starts, restarts)
	}

	backend.mu.Lock()
	backend.shellStartErr = ErrNotReady
	backend.mu.Unlock()
	resp = client.request(t, "shell.start", nil)
	if resp.OK || resp.Error == nil || resp.Error.Code != "not_ready" {
		t.Fatalf("start error response = %+v", resp)
	}
}

func TestServerShellWatchPushesOnlyChanges(t *testing.T) {
	old := shellPushInterval
	shellPushInterval = time.Millisecond
	defer func() { shellPushInterval = old }()

	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	// Consume the connection's first resync so later ticks are quiet.
	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	resp := client.request(t, "shell.watch", nil)
	if !resp.OK {
		t.Fatalf("shell.watch failed: %+v", resp.Error)
	}
	var watched ShellTextResult
	if err := json.Unmarshal(resp.Result, &watched); err != nil {
		t.Fatalf("watch result %s: %v", resp.Result, err)
	}
	if watched.State != "connected" || !watched.Running || watched.Text != "$ " || watched.AtMS != 42 {
		t.Fatalf("watch result = %+v", watched)
	}

	time.Sleep(5 * time.Millisecond)
	srv.Publish()
	if raw, err := client.readFrame(200 * time.Millisecond); err == nil {
		t.Fatalf("unchanged shell was pushed again: %s", raw)
	}

	backend.setShellText("$ ls\nran: ls\n$ ")
	time.Sleep(5 * time.Millisecond)
	srv.Publish()
	var pushed ShellTextResult
	if err := json.Unmarshal(client.readEvent(t, "shell", 2*time.Second), &pushed); err != nil {
		t.Fatal(err)
	}
	if pushed.Text != "$ ls\nran: ls\n$ " || pushed.State != "connected" || pushed.AtMS != 42 {
		t.Fatalf("shell event = %+v", pushed)
	}

	backend.setShellStatus(ShellStatusResult{
		State: "exited", Status: "已断开，Shell 已退出", Host: "local",
		Cwd: "/tmp/jijm", Running: false,
	})
	time.Sleep(5 * time.Millisecond)
	srv.Publish()
	if err := json.Unmarshal(client.readEvent(t, "shell", 2*time.Second), &pushed); err != nil {
		t.Fatal(err)
	}
	if pushed.State != "exited" || pushed.Running || pushed.Status != "已断开，Shell 已退出" {
		t.Fatalf("state-change event = %+v", pushed)
	}
}

func TestServerShellUnwatchStopsPushes(t *testing.T) {
	old := shellPushInterval
	shellPushInterval = time.Millisecond
	defer func() { shellPushInterval = old }()

	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	if resp := client.request(t, "shell.watch", nil); !resp.OK {
		t.Fatalf("shell.watch failed: %+v", resp.Error)
	}
	resp := client.request(t, "shell.unwatch", nil)
	if !resp.OK || string(resp.Result) != "{}" {
		t.Fatalf("shell.unwatch result = %+v %s", resp, resp.Result)
	}

	backend.setShellText("$ changed\n")
	time.Sleep(5 * time.Millisecond)
	srv.Publish()
	if raw, err := client.readFrame(200 * time.Millisecond); err == nil {
		t.Fatalf("unwatched shell was pushed: %s", raw)
	}
}

func TestServerShellInputAndKeys(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "shell.input", map[string]any{"text": "ls -la", "enter": true})
	if !resp.OK || resp.Error != nil {
		t.Fatalf("shell.input failed: %+v", resp.Error)
	}
	if string(resp.Result) != "{}" {
		t.Fatalf("shell.input result = %s, want {}", resp.Result)
	}
	inputs := backend.shellInputCalls()
	if len(inputs) != 1 || inputs[0].text != "ls -la" || !inputs[0].enter {
		t.Fatalf("inputs = %+v", inputs)
	}

	resp = client.request(t, "shell.keys", map[string]any{"keys": []string{"ctrl+c", "enter"}})
	if !resp.OK || resp.Error != nil {
		t.Fatalf("shell.keys failed: %+v", resp.Error)
	}
	if string(resp.Result) != "{}" {
		t.Fatalf("shell.keys result = %s, want {}", resp.Result)
	}
	requests := backend.shellKeyRequests()
	if len(requests) != 1 || strings.Join(requests[0], ",") != "ctrl+c,enter" {
		t.Fatalf("key requests = %+v", requests)
	}
}

func TestServerShellInputRejectsOversizeText(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "shell.input", map[string]any{
		"text": strings.Repeat("x", MaxShellInputBytes+1),
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("oversize response = %+v", resp)
	}
	if inputs := backend.shellInputCalls(); len(inputs) != 0 {
		t.Fatalf("oversize input reached the backend: %+v", inputs)
	}
}

func TestServerShellKeysRejectsBadRequests(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	cases := []struct {
		name   string
		params map[string]any
	}{
		{"no keys", map[string]any{"keys": []string{}}},
		{"missing keys", map[string]any{}},
		{"too many keys", map[string]any{
			"keys": []string{"enter", "esc", "tab", "up", "down", "left", "right", "enter", "esc"},
		}},
		{"unknown key", map[string]any{"keys": []string{"enter", "rm -rf /"}}},
		{"uppercase key", map[string]any{"keys": []string{"Enter"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := client.request(t, "shell.keys", tc.params)
			if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
				t.Fatalf("response = %+v, want bad_request", resp)
			}
		})
	}
	if requests := backend.shellKeyRequests(); len(requests) != 0 {
		t.Fatalf("an invalid request reached the backend: %+v", requests)
	}
}

func TestServerShellInputKeysRequireLiveShell(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	backend.mu.Lock()
	backend.shellInputErr = ErrNotReady
	backend.shellKeysErr = ErrNotReady
	backend.mu.Unlock()

	resp := client.request(t, "shell.input", map[string]any{"text": "ls", "enter": true})
	if resp.OK || resp.Error == nil || resp.Error.Code != "not_ready" {
		t.Fatalf("input response = %+v, want not_ready", resp)
	}
	resp = client.request(t, "shell.keys", map[string]any{"keys": []string{"enter"}})
	if resp.OK || resp.Error == nil || resp.Error.Code != "not_ready" {
		t.Fatalf("keys response = %+v, want not_ready", resp)
	}
}

// shellFrameBackend is a fakeBackend that also streams its shell as VT frames,
// the way the app does once it can mirror its own emulator.
type shellFrameBackend struct {
	*fakeBackend
	attachArgs []shellAttachCall
	frames     [][]byte
	frameCols  int
	frameRows  int
	raw        [][]byte
	resizes    [][2]int
	detaches   []string
}

// shellAttachCall is one shell.attach the server passed to the backend.
type shellAttachCall struct {
	ID         string
	Cols, Rows int
}

func (b *shellFrameBackend) ShellAttach(id string, cols, rows int) (ShellAttachResult, error) {
	b.mu.Lock()
	b.attachArgs = append(b.attachArgs, shellAttachCall{ID: id, Cols: cols, Rows: rows})
	b.mu.Unlock()
	return ShellAttachResult{Cols: cols, Rows: rows}, nil
}

func (b *shellFrameBackend) ShellFrame(id string) (ShellFrame, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.frames) == 0 {
		return ShellFrame{}, false
	}
	data := b.frames[0]
	b.frames = b.frames[1:]
	cols, rows := b.frameCols, b.frameRows
	if cols == 0 {
		cols, rows = 80, 24
	}
	return ShellFrame{Cols: cols, Rows: rows, Data: data, AtMS: 7}, true
}

func (b *shellFrameBackend) ShellRaw(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.raw = append(b.raw, append([]byte(nil), data...))
	return nil
}

func (b *shellFrameBackend) ShellResize(cols, rows int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resizes = append(b.resizes, [2]int{cols, rows})
	return nil
}

func (b *shellFrameBackend) ShellDetach(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.detaches = append(b.detaches, id)
}

// queueFrame makes the next Publish push data as one frame of the shell.
func (b *shellFrameBackend) queueFrame(data []byte, cols, rows int) {
	b.mu.Lock()
	b.frames = append(b.frames, append([]byte(nil), data...))
	b.frameCols, b.frameRows = cols, rows
	b.mu.Unlock()
}

func (b *shellFrameBackend) streamState() (attach []shellAttachCall, raw [][]byte, resizes [][2]int, detaches []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]shellAttachCall(nil), b.attachArgs...),
		append([][]byte(nil), b.raw...),
		append([][2]int(nil), b.resizes...),
		append([]string(nil), b.detaches...)
}

// TestServerShellAttachStreamsFrames: shell.attach starts an attachment whose
// frames arrive as shell.frame events, split at the wire budget but read as one
// stream, and shell.raw, shell.resize and shell.detach reach the host.
func TestServerShellAttachStreamsFrames(t *testing.T) {
	oldFrame, oldPush := shellFrameInterval, shellPushInterval
	shellFrameInterval, shellPushInterval = time.Millisecond, time.Millisecond
	defer func() { shellFrameInterval, shellPushInterval = oldFrame, oldPush }()

	backend := &shellFrameBackend{fakeBackend: newFakeBackend()}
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
	resp := client.request(t, "shell.attach", map[string]any{"cols": 90, "rows": 30})
	if !resp.OK {
		t.Fatalf("shell.attach failed: %+v", resp.Error)
	}
	var attach ShellAttachResult
	if err := json.Unmarshal(resp.Result, &attach); err != nil || attach.Cols != 90 || attach.Rows != 30 {
		t.Fatalf("attach result = %s (%v)", resp.Result, err)
	}
	attaches, _, _, _ := backend.streamState()
	if len(attaches) != 1 || attaches[0].Cols != 90 || attaches[0].Rows != 30 || attaches[0].ID == "" {
		t.Fatalf("attach calls = %+v", attaches)
	}

	// A frame over the wire budget arrives as consecutive events whose bytes
	// the client's terminal reads as one stream.
	big := bytes.Repeat([]byte("x"), MaxShellFrameBytes+10)
	backend.queueFrame(big, 90, 30)
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	var got []byte
	cols, rows := 0, 0
	for len(got) < len(big) {
		var part ShellFrame
		if err := json.Unmarshal(client.readEvent(t, "shell.frame", 2*time.Second), &part); err != nil {
			t.Fatalf("frame event: %v", err)
		}
		if len(got) == 0 {
			cols, rows = part.Cols, part.Rows
		} else if part.Cols != 0 || part.Rows != 0 {
			t.Fatalf("a continued frame named a size: %+v", part)
		}
		got = append(got, part.Data...)
	}
	if !bytes.Equal(got, big) {
		t.Fatalf("the frame's bytes do not reassemble: %d bytes", len(got))
	}
	if cols != 90 || rows != 30 {
		t.Fatalf("frame size = %dx%d, want 90x30", cols, rows)
	}

	// Attached, the host is not asked for its text: a text change pushes
	// nothing at all, and only the state still travels.
	_, _, readsBefore := backend.shellCounts()
	backend.setShellText("$ changed\n")
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	if raw, err := client.readFrame(200 * time.Millisecond); err == nil {
		t.Fatalf("an attached client was sent the host's text: %s", raw)
	}
	if _, _, readsAfter := backend.shellCounts(); readsAfter != readsBefore {
		t.Fatalf("the host read its shell text %d times while attached", readsAfter-readsBefore)
	}

	backend.setShellStatus(ShellStatusResult{
		State: "exited", Status: "已断开，Shell 已退出", Host: "local",
		Cwd: "/tmp/jijm", Running: false,
	})
	time.Sleep(2 * time.Millisecond)
	srv.Publish()
	var pushed ShellTextResult
	if err := json.Unmarshal(client.readEvent(t, "shell", 2*time.Second), &pushed); err != nil {
		t.Fatal(err)
	}
	if pushed.Text != "" || pushed.State != "exited" {
		t.Fatalf("attached state event = %+v", pushed)
	}

	if resp := client.request(t, "shell.raw", map[string]any{"data": []byte("\x1b[A")}); !resp.OK {
		t.Fatalf("shell.raw failed: %+v", resp.Error)
	}
	if resp := client.request(t, "shell.resize", map[string]any{"cols": 100, "rows": 40}); !resp.OK {
		t.Fatalf("shell.resize failed: %+v", resp.Error)
	}
	if resp := client.request(t, "shell.detach", nil); !resp.OK {
		t.Fatalf("shell.detach failed: %+v", resp.Error)
	}
	_, raw, resizes, detaches := backend.streamState()
	if len(raw) != 1 || string(raw[0]) != "\x1b[A" {
		t.Fatalf("raw writes = %q", raw)
	}
	if len(resizes) != 1 || resizes[0] != [2]int{100, 40} {
		t.Fatalf("resizes = %+v", resizes)
	}
	if len(detaches) != 1 || detaches[0] != attaches[0].ID {
		t.Fatalf("detaches = %+v, want %q", detaches, attaches[0].ID)
	}
}

// TestServerShellAttachDetachesOnClose: a connection that goes away frees the
// mirror it attached, without the client sending shell.detach.
func TestServerShellAttachDetachesOnClose(t *testing.T) {
	old := shellFrameInterval
	shellFrameInterval = time.Millisecond
	defer func() { shellFrameInterval = old }()

	backend := &shellFrameBackend{fakeBackend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	if resp := client.request(t, "shell.attach", map[string]any{"cols": 0, "rows": 0}); !resp.OK {
		t.Fatalf("shell.attach failed: %+v", resp.Error)
	}
	attaches, _, _, _ := backend.streamState()
	client.close()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, _, _, detaches := backend.streamState()
		if len(detaches) == 1 {
			if detaches[0] != attaches[0].ID {
				t.Fatalf("detached %q, want %q", detaches[0], attaches[0].ID)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("a closed connection left its shell mirror attached")
}

// TestServerShellAttachRejectsBadSize: a size outside the protocol bounds, or
// half of one, is refused rather than resizing the host's screen.
func TestServerShellAttachRejectsBadSize(t *testing.T) {
	backend := &shellFrameBackend{fakeBackend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, params := range []map[string]any{
		{"cols": 90},
		{"cols": -1, "rows": 30},
		{"cols": MaxShellCols + 1, "rows": 30},
		{"cols": 90, "rows": MaxShellRows + 1},
	} {
		resp := client.request(t, "shell.attach", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("attach %v = %+v, want bad_request", params, resp)
		}
	}
	if attaches, _, _, _ := backend.streamState(); len(attaches) != 0 {
		t.Fatalf("an invalid attach reached the backend: %+v", attaches)
	}
}

// TestServerShellStreamUnsupportedWithoutBackend: a host whose backend does not
// stream its shell answers every shell stream method with unsupported, which is
// what a client older than this stream sees as "keep the text projection".
func TestServerShellStreamUnsupportedWithoutBackend(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	cases := []struct {
		method string
		params any
	}{
		{"shell.attach", map[string]any{"cols": 80, "rows": 24}},
		{"shell.raw", map[string]any{"data": []byte("ls")}},
		{"shell.resize", map[string]any{"cols": 80, "rows": 24}},
		{"shell.detach", nil},
	}
	for _, tc := range cases {
		resp := client.request(t, tc.method, tc.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
			t.Fatalf("%s = %+v, want unsupported", tc.method, resp)
		}
	}
}
