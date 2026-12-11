package app

import (
	"encoding/json"
	"testing"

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

	// A chat bound to no host has no projection to read, whatever the link
	// says about the chat it watches.
	local := &chatState{meta: Chat{ID: "abcdef91", Title: "local"}}
	if a.remoteChatWorking(local) {
		t.Fatal("a chat without a host was read as a remote working chat")
	}
}

// TestRemoteChatWorkingPrefersTheHostTurnFlag checks the stop signal: the
// host's own-turn flag wins over the folded status (which also counts worker
// activity), and a host that predates the field falls back to status.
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
