package app

import (
	"testing"

	"jijm/internal/core"
)

func TestNewMobilePureRemoteGuards(t *testing.T) {
	a := NewMobile()
	if !a.mobileMode {
		t.Fatal("NewMobile() did not set mobileMode")
	}
	if !a.mobileUI.ipadSidebarOpen {
		t.Fatal("expected iPad sidebar open by default")
	}
	if !a.mobileUI.foreground.Load() {
		t.Fatal("expected mobile foreground true by default")
	}
	if a.isLocalHostID("local") || a.isLocalHostID("") {
		t.Fatal("mobileMode must never treat a host ID as local")
	}
	// startHousekeeping must be a no-op in mobileMode even without a UI context.
	a.startHousekeeping()
}

func TestHandleMobileURLAndNavigation(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	// Invalid pairing URL must set an error message without panicking.
	a.HandleMobileURL("jijm://pair?bad=1")
	if a.mobileUI.pairErr == "" {
		t.Fatal("expected pairErr for invalid pairing URL")
	}

	// Empty or unrelated URLs are ignored cleanly.
	prevErr := a.mobileUI.pairErr
	a.HandleMobileURL("https://example.com/chat/abc")
	if a.mobileUI.pairErr != prevErr {
		t.Fatal("unrelated URL should not change pairErr")
	}

	// Deep linking to a chat pushes onto phoneStack and switches activeMod.
	a.HandleMobileURL("jijm://chat/chat-123")
	top := a.phoneTopRoute()
	if top.kind != phoneRouteChat || top.chatID != "chat-123" {
		t.Fatalf("unexpected phoneTopRoute: %+v", top)
	}
	if a.mobileUI.activeMod != mobileModChat {
		t.Fatalf("expected activeMod mobileModChat, got %v", a.mobileUI.activeMod)
	}

	a.phonePop()
	if got := a.phoneTopRoute().kind; got != phoneRouteList {
		t.Fatalf("expected phoneRouteList after pop, got %v", got)
	}
}
