package app

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

// chatTitleSurface is one chat on screen in the full window: its sidebar row
// and its chat header are drawn from the same real view. The fixture loads
// the chat through the document store, so a title frame sees the persisted
// record an app has after startup.
type chatTitleSurface struct {
	app    *App
	tt     *ui.Tester
	chat   *chatState
	posted chan func()
}

func newChatTitleSurface(t *testing.T, meta Chat) *chatTitleSurface {
	t.Helper()
	settingsFile(t)
	if meta.ID == "" {
		meta.ID = "aaaaaaaa"
	}
	if meta.ProjectID == "" {
		meta.ProjectID = "p1"
	}
	if meta.Created == 0 {
		meta.Created = time.Now().Unix()
	}
	if meta.Updated == 0 {
		meta.Updated = time.Now().UnixMilli()
	}
	a, _, posted := titleTestApp(t, meta)
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	a.projectsLoaded = true
	a.selectedProjectID = "p1"
	chat := a.chatByID(meta.ID)
	if chat == nil {
		t.Fatalf("chat %s was not installed", meta.ID)
	}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	return &chatTitleSurface{app: a, tt: ui.NewTester(a.View, 1200, 800), chat: chat, posted: posted}
}

// requireShows checks the title on both surfaces in one frame. The sidebar
// renders before the chat pane, so the first exact title text is the row's;
// the second is the header's. A count of at least two therefore covers both.
func (s *chatTitleSurface) requireShows(t *testing.T, want string) {
	t.Helper()
	s.tt.Frame()
	header, ok := s.tt.Find("chat header")
	if !ok {
		t.Fatalf("chat header missing: %q", s.tt.Texts())
	}
	row, ok := s.tt.Find("chat row " + s.chat.meta.Title)
	if !ok {
		t.Fatalf("chat row %q missing: %q", s.chat.meta.Title, s.tt.Texts())
	}
	if row.X >= header.X {
		t.Fatalf("chat row at %.1f is not left of the header at %.1f", row.X, header.X)
	}
	exact := 0
	for _, text := range s.tt.Texts() {
		if text == want {
			exact++
		}
	}
	if exact < 2 {
		t.Fatalf("title %q appears %d times, want it in both header and sidebar: %q",
			want, exact, s.tt.Texts())
	}
	title, ok := s.tt.Find(want)
	if !ok {
		t.Fatalf("title %q is not rendered: %q", want, s.tt.Texts())
	}
	if title.X < row.X || title.Y < row.Y || title.Y+title.H > row.Y+row.H ||
		title.X+title.W > row.X+row.W {
		t.Fatalf("the first %q at %+v is not on the sidebar row %+v", want, title, row)
	}
}

var rawDefaultChatTitle = regexp.MustCompile(`(^|\s)chat [0-9]+(\s|$)`)

// requireNoRawDefaultTitle checks that no visible text still names the chat
// "chat N". Sidebar rows carry that saved title as their accessibility label
// ("chat row chat 1"); the label is not drawn, so only it may keep the raw
// value.
func requireNoRawDefaultTitle(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "chat row ") || strings.HasPrefix(text, "chat deleting ") {
			continue
		}
		if rawDefaultChatTitle.MatchString(text) {
			t.Fatalf("raw default title is still rendered: %q in %q", text, tt.Texts())
		}
	}
}

func TestChatTitleNewChatShowsNewSession(t *testing.T) {
	s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
	s.requireShows(t, "新会话")
	requireNoRawDefaultTitle(t, s.tt)
	if s.chat.meta.Title != "chat 1" {
		t.Fatalf("showing the chat changed its saved title to %q", s.chat.meta.Title)
	}
}

func TestChatTitleDerivedFromFirstMessage(t *testing.T) {
	s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
	const text = "flaky login test"
	s.app.deriveChatTitle(s.chat, text)
	if want := shortChatTitle(text); s.chat.meta.Title != want {
		t.Fatalf("derived title %q, want %q", s.chat.meta.Title, want)
	}
	s.requireShows(t, shortChatTitle(text))
	requireNoRawDefaultTitle(t, s.tt)
}

func TestChatTitleGeneratedFrameUpdatesBothSurfaces(t *testing.T) {
	s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
	before := s.app.activeChatID
	s.app.onChatTitle(s.chat, claude.Message{
		Type: "title", Title: "Flaky login test", SessionID: "sess-1", Source: "generated",
	})
	if s.chat.meta.Title != "Flaky login test" {
		t.Fatalf("generated title did not reach the chat: %q", s.chat.meta.Title)
	}
	if s.app.activeChatID != before || s.app.active() != s.chat {
		t.Fatalf("a title frame switched chats: %s -> %s", before, s.app.activeChatID)
	}
	s.requireShows(t, "Flaky login test")
	requireNoRawDefaultTitle(t, s.tt)
}

func TestChatTitleManualRenameWinsOverLaterFrame(t *testing.T) {
	s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
	if !s.app.renameChat(s.chat.meta.ID, "release notes") {
		t.Fatal("the manual rename was refused")
	}
	drainPosts(t, s.posted)
	s.requireShows(t, "release notes")

	s.app.onChatTitle(s.chat, claude.Message{
		Type: "title", Title: "Flaky login test", SessionID: "sess-1", Source: "generated",
	})
	if s.chat.meta.Title != "release notes" {
		t.Fatalf("a title frame replaced the manual name with %q", s.chat.meta.Title)
	}
	s.requireShows(t, "release notes")
	if s.tt.HasText("Flaky login test") {
		t.Fatalf("the generated title is visible after a manual rename: %q", s.tt.Texts())
	}
}

func TestChatTitleAutoTitleFalseKeepsNewSession(t *testing.T) {
	s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: false})
	s.app.onChatTitle(s.chat, claude.Message{
		Type: "title", Title: "Flaky login test", SessionID: "sess-1", Source: "generated",
	})
	if s.chat.meta.Title != "chat 1" {
		t.Fatalf("an AutoTitle false chat was renamed to %q", s.chat.meta.Title)
	}
	s.requireShows(t, "新会话")
	requireNoRawDefaultTitle(t, s.tt)
}

func TestChatTitleNotificationsNameNewSession(t *testing.T) {
	t.Run("turn end", func(t *testing.T) {
		a, fake, posted := notificationHarness(t)
		c := a.active()
		c.meta.Title, c.meta.ProjectID = "chat 9", "p1"
		finishNotificationTurn(a, c, "one", false)
		notificationPost(t, posted)
		_, shown := fake.snapshot()
		if len(shown) != 1 || shown[0].Body != "新会话" {
			t.Fatalf("turn-end notification = %+v, want body 新会话", shown)
		}
	})

	t.Run("chat prompt", func(t *testing.T) {
		a, fake, posted := notificationHarness(t)
		c := a.active()
		c.meta.Title, c.meta.ProjectID = "chat 9", "p1"
		a.activeChatID = "bbbbbbbb" // another chat is open, so the toast names this one
		a.notifyChatPrompt(c, "需要批准")
		notificationPost(t, posted)
		_, shown := fake.snapshot()
		if len(shown) != 1 || shown[0].Body != "新会话：需要批准" {
			t.Fatalf("prompt notification = %+v, want body 新会话：需要批准", shown)
		}
		if len(a.notices) != 1 || a.notices[0].text != "新会话：需要批准" {
			t.Fatalf("prompt toast = %+v, want it to name 新会话", a.notices)
		}
	})
}

func TestChatTitleBackgroundOrchestratorExitNotice(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	second.orch = &fakeOrch{}
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.onChatOrchestratorClosed(second)

	if len(a.notices) != 1 || !a.notices[0].isErr {
		t.Fatalf("no background-chat error toast: %+v", a.notices)
	}
	text := a.notices[0].text
	if !strings.Contains(text, "新会话") || strings.Contains(text, "chat 2") {
		t.Fatalf("orchestrator-exit toast = %q, want 新会话 and no raw placeholder", text)
	}
}

func TestChatTitleComputerOwnerLabel(t *testing.T) {
	a, _, _ := newComputerPanelHarness(t)
	owner := a.active()
	owner.meta.Title = "chat 1"
	other := newChatState("Other conversation", owner.meta.ProjectID)
	a.chats = append(a.chats, other)
	a.activeChatID = other.meta.ID
	a.computer.ownerChatID = owner.meta.ID
	a.computerSelectWindowFor(owner.meta.ID, 42)

	if got := a.computerOtherOwnerLabel(); got != "新会话" {
		t.Fatalf("computer owner label = %q, want 新会话", got)
	}
}

func TestChatTitleCapabilityScopeText(t *testing.T) {
	chat := newChatState("chat 3", "p1")
	if got, want := capabilityScopeText("/code/jijm", chat), "/code/jijm\n当前 chat：新会话"; got != want {
		t.Fatalf("capability scope = %q, want %q", got, want)
	}
	if got := capabilityScopeText("/code/jijm", nil); got != "/code/jijm" {
		t.Fatalf("capability scope without a chat = %q", got)
	}
}

func TestChatTitleDeleteConfirmationName(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "chat 1", "chat 2")
	a.requestDeleteChat(chats[1].meta.ID)
	if !a.confirmDialog.open || a.confirmDialog.name != "新会话" {
		t.Fatalf("delete confirmation = %+v, want the mapped 新会话", a.confirmDialog)
	}
}

func TestChatTitleSidebarTip(t *testing.T) {
	if got := sidebarChatTip(newChatState("chat 7", "")); got != "新会话" {
		t.Fatalf("default chat tooltip = %q, want only 新会话", got)
	}
	if got := sidebarChatTip(newChatState("release notes", "")); got != "release notes" {
		t.Fatalf("named chat tooltip = %q", got)
	}
	spaced := newChatState("  release notes  ", "")
	if got, want := sidebarChatTip(spaced), "release notes\n  release notes  "; got != want {
		t.Fatalf("whitespace-named chat tooltip = %q, want %q", got, want)
	}
}
