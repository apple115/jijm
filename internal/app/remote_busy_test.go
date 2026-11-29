package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// remoteExecEventData is one pushed projection whose person row carries
// execState. A projection always replaces the whole window, so a terminal
// state is delivered as a fresh event with a higher version.
func remoteExecEventData(t *testing.T, chatID string, version uint64, execState string) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"chat_id": chatID,
		"version": version,
		"items": []remote.ChatItem{{
			ID: "aaaabbbbccccdddd", Kind: "user", Text: "run it", ExecState: execState,
		}},
	})
	if err != nil {
		t.Fatalf("marshal chat event: %v", err)
	}
	return data
}

// pushRemoteExec delivers one host projection through the link's event path.
func pushRemoteExec(t *testing.T, l *remoteChatLink, version uint64, execState string) {
	t.Helper()
	l.handleEvent(l.gen, remote.Event{
		Name: "chat", Data: remoteExecEventData(t, l.chatID, version, execState),
	})
}

// TestRemoteChatWorkingFollowsTheProjection pins the one busy signal: only a
// running item makes the chat work, a queued or blob-bound row is still
// waiting, and a terminal state clears the signal as the next event lands.
func TestRemoteChatWorkingFollowsTheProjection(t *testing.T) {
	a, _, l := remoteStatusFixture(t)
	l.state = remoteChatOnline
	if a.remoteChatWorking(a.active()) {
		t.Fatal("a link before its first projection claims the host is working")
	}
	cases := []struct {
		state string
		want  bool
	}{
		{"queued", false},
		{"waiting_blob", false},
		{"running", true},
		{"done", false},
		{"error", false},
		{"interrupted", false},
	}
	for i, tc := range cases {
		pushRemoteExec(t, l, uint64(i+1), tc.state)
		if got := a.remoteChatWorking(a.active()); got != tc.want {
			t.Fatalf("exec_state %q working = %v, want %v", tc.state, got, tc.want)
		}
	}

	// A failed or still-dialing link outranks a projection left over from the
	// connection that died: its rows are history, not claims about the host.
	pushRemoteExec(t, l, 7, "running")
	l.state = remoteChatOffline
	if a.remoteChatWorking(a.active()) {
		t.Fatal("an offline link still claims the host is working")
	}
	l.state = remoteChatConnecting
	if a.remoteChatWorking(a.active()) {
		t.Fatal("a connecting link still claims the host is working")
	}
	l.state = remoteChatOnline

	// A local chat has no host projection, whatever the link says.
	local := &chatState{meta: Chat{ID: "abcdef91", Title: "local"}}
	local.orchWorking = true
	if a.remoteChatWorking(local) {
		t.Fatal("a local chat was read as a remote working chat")
	}
}

// TestRemoteChatSidebarShowsHostWorking draws the sidebar row: a running
// host turn spins the same glyph as a local working chat and names the host
// in its tooltip; a finished turn returns the slot to the link's quiet state.
func TestRemoteChatSidebarShowsHostWorking(t *testing.T) {
	a, chat, l := remoteStatusFixture(t)
	l.state = remoteChatOnline
	pushRemoteExec(t, l, 1, "running")

	tt := ui.NewTester(a.sidebar, 400, 700)
	tt.Frame()
	label := "chat working " + chat.meta.Title
	status, ok := tt.Find(label)
	if !ok {
		t.Fatalf("the running host row has no working glyph: %q", tt.Texts())
	}
	if status.W != sidebarIconCell || status.H != sidebarIconCell {
		t.Fatalf("working glyph = %vx%v, want %vx%v", status.W, status.H,
			sidebarIconCell, sidebarIconCell)
	}
	hoverTip(t, tt, label)
	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, "host 正在运行") {
		t.Fatalf("the working glyph does not name the host: %q", texts)
	}
	if strings.Contains(texts, "编排器正在运行") {
		t.Fatalf("a remote row claims the local orchestrator runs: %q", texts)
	}

	// A finished turn clears the spinner without switching chats or opening
	// the inspector: the next projection is enough.
	pushRemoteExec(t, l, 2, "done")
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		t.Fatalf("a finished remote turn still spins: %q", tt.Texts())
	}
	for _, prefix := range []string{"chat working ", "chat needs answer ", "chat needs approval ", "chat error ", "chat blocked "} {
		if _, ok := tt.Find(prefix + chat.meta.Title); ok {
			t.Fatalf("the finished row still draws %q: %q", prefix, tt.Texts())
		}
	}

	// Waiting rows are not working yet: queueing must not claim the host
	// started the turn.
	pushRemoteExec(t, l, 3, "queued")
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		t.Fatalf("a queued remote row spins: %q", tt.Texts())
	}
}

// TestRemoteChatHeaderSpinsWhileHostRuns pins the header order: a waiting
// card still wins, a running host turn spins in the accent colour, and only
// then do the link's dot, connecting spinner or offline warning draw.
func TestRemoteChatHeaderSpinsWhileHostRuns(t *testing.T) {
	a, chat, l := remoteStatusFixture(t)
	l.state = remoteChatOnline
	pushRemoteExec(t, l, 1, "running")

	find := func(label string) bool {
		tt := ui.NewTester(a.orchIcon, 300, 100)
		tt.Frame()
		_, ok := tt.Find(label)
		return ok
	}
	if !find("orch host working") {
		t.Fatal("a running remote turn has no header spinner")
	}
	tt := ui.NewTester(a.orchIcon, 300, 100)
	tt.Frame()
	for _, text := range tt.Texts() {
		if strings.Contains(text, "编排器未连接") || strings.Contains(text, "编排器未启动") {
			t.Fatalf("a remote chat shows the local orchestrator state: %q", text)
		}
	}
	hoverTip(t, tt, "orch host working")
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "host 正在运行") {
		t.Fatalf("the header spinner does not name the host: %q", tt.Texts())
	}

	// A pending card outranks the spinner: the turn cannot move until the
	// person answers.
	chat.items = append(chat.items, ChatItem{
		ID: "permission:1", Kind: ChatPermission, PermissionState: permissionPending,
	})
	chat.touchItems()
	if !find("orch needs you") {
		t.Fatal("a pending card lost the header to the working spinner")
	}

	// Finished is the online dot again.
	chat.items = chat.items[:len(chat.items)-1]
	chat.touchItems()
	pushRemoteExec(t, l, 2, "done")
	if find("orch host working") {
		t.Fatal("a finished remote turn still spins in the header")
	}
	if !find("orch host online") {
		t.Fatal("a finished remote turn lost its online dot")
	}

	// A queued turn is waiting on the host, not running: the dot stays.
	pushRemoteExec(t, l, 3, "queued")
	if find("orch host working") {
		t.Fatal("a queued remote turn spins in the header")
	}
	if !find("orch host online") {
		t.Fatal("a queued remote turn lost its online dot")
	}

	// A stale running projection never outranks the offline warning.
	pushRemoteExec(t, l, 4, "running")
	l.state = remoteChatOffline
	l.lastErr = "dial: connection refused"
	if find("orch host working") {
		t.Fatal("an offline link still spins for a stale running row")
	}
	if !find("orch host offline") {
		t.Fatal("an offline link lost its warning to a stale running row")
	}
}

// TestRemoteChatBusyArrivesWithTheHostEvent covers the live path the person
// sees: the spinner appears on the first pushed running projection and
// clears on the terminal one, with no inspector open and no extra chat.open.
func TestRemoteChatBusyArrivesWithTheHostEvent(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{Version: 1})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	var working bool
	f.ui.do(t, func() { working = f.app.remoteChatWorking(f.app.chatByID(f.chatID)) })
	if working {
		t.Fatal("an empty projection claims the host is working")
	}

	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 2,
		Items: []remote.ChatItem{{
			ID: "aaaabbbbccccdddd", Kind: "user", Text: "run it", ExecState: "running",
		}},
	})
	f.server.Publish()
	waitFor(t, "the pushed running projection", 10*time.Second, func() bool {
		var running bool
		f.ui.do(t, func() { running = f.app.remoteChatWorking(f.app.chatByID(f.chatID)) })
		return running
	})

	// The header and the sidebar read the same signal without the inspector
	// ever being opened.
	tt := ui.NewTester(f.app.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("orch host working"); !ok {
		t.Fatalf("the window header never spun for the running host: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat working remote"); !ok {
		t.Fatalf("the sidebar row never spun for the running host: %q", tt.Texts())
	}

	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 3,
		Items: []remote.ChatItem{{
			ID: "aaaabbbbccccdddd", Kind: "user", Text: "run it", ExecState: "done",
		}},
	})
	f.server.Publish()
	waitFor(t, "the pushed terminal projection", 10*time.Second, func() bool {
		var running bool
		f.ui.do(t, func() { running = f.app.remoteChatWorking(f.app.chatByID(f.chatID)) })
		return !running
	})
	if opens := f.backend.chatOpens(); len(opens) != 1 {
		t.Fatalf("chat.open calls = %v, want only the link's own open", opens)
	}
}
