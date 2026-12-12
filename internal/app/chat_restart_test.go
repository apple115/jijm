package app

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/remote"
)

// TestRemoteChatRestartCrossesTheHost covers the restart action: it asks the
// host that owns the chat to restart it, over that chat's link, and a chat
// whose host is not on the other end of a live link is refused with the reason
// instead of being restarted here.
func TestRemoteChatRestartCrossesTheHost(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	f.ui.do(t, func() { f.app.restartRemoteChatOrchestrator(f.app.active()) })
	waitFor(t, "the host to be asked to restart its chat", 10*time.Second, func() bool {
		return len(f.backend.restartCalls()) == 1
	})
	if calls := f.backend.restartCalls(); calls[0] != f.chatID {
		t.Fatalf("host restarts = %v, want [%s]", calls, f.chatID)
	}
	waitFor(t, "the restart to be confirmed", 10*time.Second, func() bool {
		var confirmed bool
		f.ui.do(t, func() {
			for _, n := range f.app.notices {
				if n.text == "已请求 host 重启编排器" {
					confirmed = true
				}
			}
		})
		return confirmed
	})

	// A chat whose own host is offline is refused with the reason: the
	// restart never falls back to this machine and never reaches another host.
	offlineHost, offlineBackend := f.addSecondHost(t)
	const otherChatID = "abcdef34"
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: otherChatID, Title: "elsewhere", HostID: offlineHost, Host: "studio-b",
		}})
	})
	f.ui.do(t, func() { f.app.restartRemoteChatOrchestrator(f.app.chatByID(otherChatID)) })
	if calls := f.backend.restartCalls(); len(calls) != 1 {
		t.Fatalf("the first host heard about another chat's restart: %v", calls)
	}
	if calls := offlineBackend.restartCalls(); len(calls) != 0 {
		t.Fatalf("an unlinked chat's restart reached its host while it never opened: %v", calls)
	}
	var hinted bool
	f.ui.do(t, func() {
		for _, n := range f.app.notices {
			if strings.Contains(n.text, "无法重启远端编排器") {
				hinted = true
			}
		}
	})
	if !hinted {
		t.Fatal("restarting a chat without a live link reported nothing")
	}
}

func TestRemoteChatRestartOnlyTreatsUnknownMethodAsLegacyBadRequest(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"unknown method", true},
		{"chat_id required", false},
	} {
		err := &remote.ProtocolError{Code: "bad_request", Message: tc.message}
		if got := remoteChatMethodUnavailable(err); got != tc.want {
			t.Errorf("remoteChatMethodUnavailable(%v) = %v, want %v", err, got, tc.want)
		}
	}
}
