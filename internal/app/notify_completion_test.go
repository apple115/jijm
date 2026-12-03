package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jijm/internal/bark"
)

func newCompletionFixture(t *testing.T) (*App, *chatState) {
	t.Helper()
	f := newBotToolFixture(t)
	c := f.work
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "修一下登录"},
		{ID: "a1", Kind: ChatAssistant, Text: "修好了，已提交。"},
	}
	c.touchItems()
	f.app.cfg.Bark = &bark.Config{Key: "k1", Server: "https://bark.example.com"}
	f.app.activeChatID = f.bot.meta.ID
	return f.app, c
}

func TestPlanTurnCompletionBuildsMessage(t *testing.T) {
	a, c := newCompletionFixture(t)
	_, msg, ok := a.planTurnCompletion(c, false, "", "")
	if !ok {
		t.Fatal("completion was skipped")
	}
	if msg.Title != c.meta.Title {
		t.Fatalf("title = %q, want %q", msg.Title, c.meta.Title)
	}
	if msg.Body != "修好了，已提交。" {
		t.Fatalf("body = %q", msg.Body)
	}
	if msg.URL != "jijm://chat/"+c.meta.ID || msg.Group != "jijm" {
		t.Fatalf("url/group = %q/%q", msg.URL, msg.Group)
	}
}

func TestPlanTurnCompletionReportsFailure(t *testing.T) {
	a, c := newCompletionFixture(t)
	_, msg, ok := a.planTurnCompletion(c, true, "upstream 502", "")
	if !ok {
		t.Fatal("failure was skipped")
	}
	if !strings.Contains(msg.Body, "失败") || !strings.Contains(msg.Body, "upstream 502") {
		t.Fatalf("body = %q", msg.Body)
	}
}

func TestPlanTurnCompletionSkipsNoisyChats(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*App, *chatState)
	}{
		{"bot chat", func(a *App, c *chatState) { c.meta.Role = ChatRoleBot }},
		{"bot-started turn", func(a *App, c *chatState) {}},
		{"archived", func(a *App, c *chatState) { c.meta.ArchivedAt = 1 }},
		{"remote", func(a *App, c *chatState) { c.meta.HostID = "peer-host" }},
		{"queued turn", func(a *App, c *chatState) { c.pending = []pendingTurn{{text: "next"}} }},
		{"sidecar queue", func(a *App, c *chatState) { c.orchQueued = 1 }},
		{"completion off", func(a *App, c *chatState) {
			off := false
			a.cfg.Bark.Completion = &off
		}},
		{"no bark", func(a *App, c *chatState) { a.cfg.Bark = nil }},
		{"watching it", func(a *App, c *chatState) {
			a.activeChatID = c.meta.ID
			a.windowActive = func() bool { return true }
		}},
		{"pending question", func(a *App, c *chatState) {
			c.items = append(c.items, ChatItem{Kind: ChatPermission, PermissionState: permissionPending, Questions: []ChatQuestion{{Header: "选哪个"}}})
			c.touchItems()
		}},
		{"pending approval", func(a *App, c *chatState) {
			c.items = append(c.items, ChatItem{Kind: ChatPermission, PermissionState: permissionPending})
			c.touchItems()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, c := newCompletionFixture(t)
			source := ""
			if tc.name == "bot-started turn" {
				source = "bot1"
			}
			tc.setup(a, c)
			if _, _, ok := a.planTurnCompletion(c, false, "", source); ok {
				t.Fatalf("%s was notified", tc.name)
			}
		})
	}
}

func TestPlanTurnCompletionDedupesTheSameTurn(t *testing.T) {
	a, c := newCompletionFixture(t)
	if _, _, ok := a.planTurnCompletion(c, false, "", ""); !ok {
		t.Fatal("first completion skipped")
	}
	if _, _, ok := a.planTurnCompletion(c, false, "", ""); ok {
		t.Fatal("the same turn notified twice")
	}
}

func TestNotifyTurnCompletedSendsBark(t *testing.T) {
	a, c := newCompletionFixture(t)
	got := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		got <- payload
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()
	a.cfg.Bark.Server = srv.URL

	a.notifyTurnCompleted(c, false, "", "")
	select {
	case payload := <-got:
		if payload["device_key"] != "k1" || payload["body"] != "修好了，已提交。" {
			t.Fatalf("payload = %#v", payload)
		}
		if payload["url"] != "jijm://chat/"+c.meta.ID {
			t.Fatalf("url = %v", payload["url"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("completion did not reach Bark")
	}
}
