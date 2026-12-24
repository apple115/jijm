package app

import (
	"encoding/json"
	"testing"

	"jijm/internal/remote"
)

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

func pushRemoteExec(t *testing.T, l *remoteChatLink, version uint64, execState string) {
	t.Helper()
	l.handleEvent(l.gen, remote.Event{
		Name: "chat", Data: remoteExecEventData(t, l.chatID, version, execState),
	})
}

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

	local := &chatState{meta: Chat{ID: "abcdef91", Title: "local"}}
	if a.remoteChatWorking(local) {
		t.Fatal("a chat without a host was read as a remote working chat")
	}
}

func TestRemoteChatWorkingPrefersTheHostTurnFlag(t *testing.T) {
	a, _, l := remoteStatusFixture(t)
	l.state = remoteChatOnline
	c := a.active()
	turn := func(v bool) *bool { return &v }

	for _, tc := range []struct {
		name    string
		summary remote.ChatSummary
		want    bool
	}{
		{"own turn", remote.ChatSummary{Status: "running", TurnRunning: turn(true)}, true},
		{"worker only", remote.ChatSummary{Status: "running", TurnRunning: turn(false)}, false},
		{"older host", remote.ChatSummary{Status: "running"}, true},
		{"idle", remote.ChatSummary{Status: "idle", TurnRunning: turn(false)}, false},
	} {
		l.hostChats = map[string]remote.ChatSummary{c.meta.ID: tc.summary}
		if got := a.remoteChatWorking(c); got != tc.want {
			t.Fatalf("%s: working = %v, want %v", tc.name, got, tc.want)
		}
	}
}
