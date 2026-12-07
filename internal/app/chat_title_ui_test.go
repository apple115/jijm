package app

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
	return &chatTitleSurface{app: a, tt: ui.NewTester(a.View, float32(1200), float32(800)), chat: chat, posted: posted}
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

func TestChatTitleNotificationsNameNewSession(t *testing.T) {
	t.Run("turn end", func(t *testing.T) {
		a, fake, posted := notificationHarness(t)
		c := a.active()
		c.meta.Title, c.meta.ProjectID = "chat 9", "p1"
		finishNotificationTurn(a, c, "one", false)
		notificationPost(t, posted)
		_, shown := fake.snapshot()
		if len(shown) != 1 || shown[0].Body != "已修复登录，请检查重新登录。" {
			t.Fatalf("turn-end notification = %+v, want the delivered result", shown)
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

func TestChatTitleDeleteConfirmationName(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "chat 1", "chat 2")
	a.requestDeleteChat(chats[1].meta.ID)
	if !a.confirmDialog.open || a.confirmDialog.name != "新会话" {
		t.Fatalf("delete confirmation = %+v, want the mapped 新会话", a.confirmDialog)
	}
}
