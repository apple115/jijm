package app

import (
	"testing"
	"time"

	"jijm/internal/remote"
)

func TestNewChatReturnsThroughHistory(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host"}
	tt.Frame()
	first := a.activeChatID
	if err := tt.Click("new chat"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.Frame()
	second := a.activeChatID
	if second == "" || first == second {
		t.Fatal("no new conversation")
	}
	if err := tt.Click("chat row " + first); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != first {
		t.Fatal("did not return to the original conversation")
	}
	requireSidebarRect(t, tt, "chat row "+second)
}

func TestWorkbenchSettingsReturnsToHistory(t *testing.T) {
	a, tt := workbenchFixture(t)
	tt.Frame()
	first := a.activeChatID
	if err := tt.Click("settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireSidebarRect(t, tt, "settings nav notifications")
	a.closeSettings()
	tt.Frame()
	requireSidebarRect(t, tt, "history icon")
	if a.activeChatID != first {
		t.Fatal("settings changed the active chat")
	}
}
