package app

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// TestOpenMobileLinkGating pins the fallback contract: anything the sheet
// cannot take reports false so the caller opens the URL externally, exactly
// as before the sheet existed. Desktop never takes the sheet path.
func TestOpenMobileLinkGating(t *testing.T) {
	desktop := New("")
	desktop.linkWebFactory = func() (*mygo.WebView, error) {
		t.Fatal("desktop must not create a link WebView")
		return nil, nil
	}
	if desktop.openMobileLink("https://example.com/docs") {
		t.Fatal("desktop took the mobile link sheet")
	}

	noFactory := NewMobile()
	if noFactory.openMobileLink("https://example.com/docs") {
		t.Fatal("mobile without a window took the link sheet")
	}

	failing := NewMobile()
	failing.linkWebFactory = func() (*mygo.WebView, error) {
		return nil, errors.New("no webview here")
	}
	if failing.openMobileLink("https://example.com/docs") {
		t.Fatal("a factory failure must fall back to the external browser")
	}
	if failing.mobileUI.linkOpen {
		t.Fatal("a factory failure left the sheet open")
	}

	for _, raw := range []string{"", "not a url", "ftp://example.com/x", "tel:+123", "mailto:a@b.c", "https:///no-host"} {
		if failing.openMobileLink(raw) {
			t.Fatalf("openMobileLink(%q) took a non-http(s) URL", raw)
		}
	}
}

// TestMobileLinkSheetOpenClose renders the phone chat with the sheet open:
// the page area shows where the thread was, the composer is still there,
// and close returns to the thread.
func TestMobileLinkSheetOpenClose(t *testing.T) {
	a := NewMobile()
	sonnet := newChatState("Sonnet", "")
	sonnet.meta.Title = "Preview chat"
	a.chats = []*chatState{sonnet}
	a.activeChatID = sonnet.meta.ID
	a.loadActiveMirror(sonnet)
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: sonnet.meta.ID})

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	if _, ok := tt.Find("mobile.link.close"); ok {
		t.Fatal("link sheet visible before any link was opened")
	}
	if _, ok := tt.Find("send"); !ok {
		t.Fatal("composer missing in the plain chat view")
	}

	a.mobileUI.linkOpen = true
	a.mobileUI.linkURL = "http://localhost:5173/app?x=1"
	a.mobileUI.linkChatID = sonnet.meta.ID
	a.publishUI()
	tt.Frame()
	// Let the sheet's rise-in finish: mid-animation its controls are
	// still traveling from the Enter pose to their places.
	tt.Advance(400 * time.Millisecond)

	if _, ok := tt.Find("mobile.link.close"); !ok {
		t.Fatal("link sheet bar missing while open; texts=" + textsOf(tt))
	}
	if _, ok := tt.Find("send"); !ok {
		t.Fatal("composer gone while the sheet is open; texts=" + textsOf(tt))
	}
	if !tt.HasText("localhost:5173") {
		t.Fatalf("sheet address label missing; texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("mobile.link.floatbar"); !ok {
		t.Fatal("floating browser bar missing; texts=" + textsOf(tt))
	}
	if tt.HasText("Preview chat") {
		t.Fatal("chat title header still visible while the sheet is open")
	}

	if err := tt.Click("mobile.link.close"); err != nil {
		t.Fatal(err)
	}
	if a.mobileUI.linkOpen {
		t.Fatal("close button left the sheet open")
	}
	tt.Frame()
	if _, ok := tt.Find("mobile.link.close"); ok {
		t.Fatal("link sheet still visible after close")
	}
}

func textsOf(tt *ui.Tester) string {
	s := ""
	for _, x := range tt.Texts() {
		s += x + " | "
	}
	return s
}

// TestLinkPeek covers the strip at the sheet's foot: after sending from
// below the open sheet it confirms the send, then shows the agent's reply
// once a newer assistant row lands — and stays silent for another chat.
func TestLinkPeek(t *testing.T) {
	a := NewMobile()
	c := newChatState("Chat", "")
	c.items = []ChatItem{
		{ID: "a1", Kind: ChatAssistant, Text: "earlier reply"},
		{ID: "u1", Kind: ChatUser, Text: "preview is up"},
	}
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	a.mobileUI.linkOpen = true
	a.noteSentWhileLinkOpen(c, "看过了，改一下导航")
	if got := a.linkPeek(); got != "You: 看过了，改一下导航 ✓ sent" {
		t.Fatalf("peek after send = %q", got)
	}

	c.items = append(c.items, ChatItem{ID: "a2", Kind: ChatAssistant, Text: "改好了，刷新页面看"})
	if got := a.linkPeek(); got != "Agent: 改好了，刷新页面看" {
		t.Fatalf("peek after reply = %q", got)
	}

	other := newChatState("Other", "")
	other.items = []ChatItem{{ID: "a9", Kind: ChatAssistant, Text: "wrong chat"}}
	a.chats = []*chatState{other}
	a.activeChatID = other.meta.ID
	if got := a.linkPeek(); got != "" {
		t.Fatalf("peek leaked into another chat: %q", got)
	}
}
