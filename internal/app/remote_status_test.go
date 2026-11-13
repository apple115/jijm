package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestRemoteChatHealthRule pins the one status rule every remote-chat surface
// asks: the chat's own link is the authority once it exists, the sync worker
// only answers while there is no link yet, and a failure always carries its
// error.
func TestRemoteChatHealthRule(t *testing.T) {
	cases := []struct {
		name  string
		in    remoteChatHealthInput
		state remoteChatState
		err   string
	}{
		{
			name:  "an open link is online even while sync is between sessions",
			in:    remoteChatHealthInput{haveLink: true, linkState: remoteChatOnline, syncErr: "old sync error"},
			state: remoteChatOnline,
		},
		{
			name:  "a dialing link is connecting and keeps the last failure",
			in:    remoteChatHealthInput{haveLink: true, linkState: remoteChatConnecting, linkErr: "dial refused"},
			state: remoteChatConnecting,
			err:   "dial refused",
		},
		{
			name:  "a failed link is offline even when sync still looks connected",
			in:    remoteChatHealthInput{haveLink: true, linkState: remoteChatOffline, linkErr: "dial refused", syncConnected: true},
			state: remoteChatOffline,
			err:   "dial refused",
		},
		{
			name:  "no link yet on a reachable host is connecting",
			in:    remoteChatHealthInput{paired: true, syncConnected: true},
			state: remoteChatConnecting,
		},
		{
			name:  "nothing reachable is offline with the sync error",
			in:    remoteChatHealthInput{paired: true, syncErr: "connect: refused"},
			state: remoteChatOffline,
			err:   "connect: refused",
		},
		{
			name:  "an unpaired host says so",
			in:    remoteChatHealthInput{},
			state: remoteChatOffline,
			err:   "host 未配对",
		},
	}
	for _, tc := range cases {
		got := remoteChatHealthFor(tc.in)
		if got.State != tc.state || got.Err != tc.err {
			t.Fatalf("%s: got %+v, want state %q err %q", tc.name, got, tc.state, tc.err)
		}
		if got.Connecting() && strings.Contains(got.Word(), "离线") {
			t.Fatalf("%s: a connecting host reads offline: %q", tc.name, got.Word())
		}
		if tc.err != "" && !strings.Contains(got.Tip(), tc.err) {
			t.Fatalf("%s: tip %q lacks the error %q", tc.name, got.Tip(), tc.err)
		}
	}
}

// remoteStatusFixture is a host-bound chat with a link whose state the test
// sets directly, so every surface can be rendered without a host.
func remoteStatusFixture(t *testing.T) (*App, *chatState, *remoteChatLink) {
	t.Helper()
	settingsFile(t)
	a := New("")
	c := &chatState{meta: Chat{
		ID: "abcdef90", Title: "remote",
		HostID: remoteHostTestID, Host: "workspace",
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.chat = c.items
	l := &remoteChatLink{
		app: a, chatID: c.meta.ID, state: remoteChatConnecting,
		liveRows: make(map[string]map[string]bool),
	}
	a.remoteChats = map[string]*remoteChatLink{remoteHostTestID: l}
	return a, c, l
}

// remoteSurfaceTexts draws one surface and returns everything it showed.
func remoteSurfaceTexts(draw func(*ui.Context)) string {
	tt := ui.NewTester(draw, 900, 700)
	tt.Frame()
	return strings.Join(tt.Texts(), "\n")
}

// TestRemoteChatStatusSurfacesAgree renders the inspector's host screen, the
// Terminal tab and the composer's shell row from the same link state and
// asserts they say the same thing: connecting while the link is starting,
// offline only after a real failure, and the error next to it.
func TestRemoteChatStatusSurfacesAgree(t *testing.T) {
	a, _, l := remoteStatusFixture(t)
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	a.shell.open = true
	surfaces := []struct {
		name string
		draw func(*ui.Context)
	}{
		{"inspector", func(ctx *ui.Context) { a.inspectorView(ctx) }},
		{"terminal", func(ctx *ui.Context) { a.remoteTerminalPanelView(ctx) }},
		{"composer", func(ctx *ui.Context) { a.remoteShellEntry(ctx) }},
		{"shell drawer", func(ctx *ui.Context) { a.remoteShellDrawerView(ctx) }},
	}

	for _, surface := range surfaces {
		texts := remoteSurfaceTexts(surface.draw)
		if !strings.Contains(texts, "正在连接 host") {
			t.Fatalf("%s does not say it is connecting: %q", surface.name, texts)
		}
		if strings.Contains(texts, "host 离线") {
			t.Fatalf("%s calls a connecting host offline: %q", surface.name, texts)
		}
	}

	l.state = remoteChatOffline
	l.lastErr = "dial: connection refused"
	for _, surface := range surfaces {
		texts := remoteSurfaceTexts(surface.draw)
		if !strings.Contains(texts, "host 离线") {
			t.Fatalf("%s does not name the offline host: %q", surface.name, texts)
		}
		if strings.Contains(texts, "正在连接 host") {
			t.Fatalf("%s still claims a failed host is connecting: %q", surface.name, texts)
		}
	}
	// The inspector and the Terminal tab show the failure itself, not just
	// the word.
	for _, surface := range surfaces[:2] {
		texts := remoteSurfaceTexts(surface.draw)
		if !strings.Contains(texts, "connection refused") {
			t.Fatalf("%s hides the link error: %q", surface.name, texts)
		}
	}

	l.state = remoteChatOnline
	l.lastErr = ""
	if texts := remoteSurfaceTexts(func(ctx *ui.Context) { a.remoteShellEntry(ctx) }); !strings.Contains(texts, "已连接") {
		t.Fatalf("the composer does not show the online host: %q", texts)
	}
}

// TestRemoteChatHeaderFollowsTheChatStatus pins the header glyph: a ready dot
// when the chat's link is open, a spinner while it connects, and a warning
// only after a failure — never the local orchestrator's disconnected alert.
func TestRemoteChatHeaderFollowsTheChatStatus(t *testing.T) {
	a, _, l := remoteStatusFixture(t)
	find := func(label string) bool {
		tt := ui.NewTester(a.orchIcon, 300, 100)
		tt.Frame()
		_, ok := tt.Find(label)
		return ok
	}
	if !find("orch host connecting") {
		t.Fatal("the header has no connecting spinner for a starting link")
	}
	l.state = remoteChatOnline
	if !find("orch host online") {
		t.Fatal("the header has no ready dot for an open link")
	}
	l.state = remoteChatOffline
	l.lastErr = "dial: connection refused"
	if !find("orch host offline") {
		t.Fatal("the header has no warning for a failed link")
	}
	tt := ui.NewTester(a.orchIcon, 300, 100)
	tt.Frame()
	for _, text := range tt.Texts() {
		if strings.Contains(text, "编排器未连接") || strings.Contains(text, "编排器未启动") {
			t.Fatalf("a remote chat shows the local orchestrator state: %q", text)
		}
	}
}
