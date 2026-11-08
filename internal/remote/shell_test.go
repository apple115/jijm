package remote

import (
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
