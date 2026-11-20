package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// menuChatsFixture is an App with the given conversations loaded, their
// recency fixed so "the newest chat" does not depend on the clock.
func menuChatsFixture(t *testing.T, titles ...string) (*App, []*chatState) {
	t.Helper()
	a := New("")
	chats := loadedChats(a, titles...)
	base := time.UnixMilli(1_763_400_000_000)
	for i, c := range chats {
		c.meta.Updated = base.Add(time.Duration(i) * time.Minute).UnixMilli()
	}
	return a, chats
}

func hasMenuItem(labels []string, want string) bool {
	for _, label := range labels {
		if label == want {
			return true
		}
	}
	return false
}

// TestChatRowMenuArchivesAnIdleChat covers the ordinary path: the row's menu
// offers 归档, choosing it stamps the chat, and the row leaves the sidebar.
func TestChatRowMenuArchivesAnIdleChat(t *testing.T) {
	a, chats := menuChatsFixture(t, "回归会话", "发布准备")
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	if err := tt.RightClick("chat row 发布准备"); err != nil {
		t.Fatal(err)
	}
	if menu := tt.Menu(); !hasMenuItem(menu, "归档") {
		t.Fatalf("the chat menu has no 归档 item: %q", menu)
	}
	if err := tt.ChooseMenuItem("归档"); err != nil {
		t.Fatal(err)
	}
	if !chatArchived(chats[1]) {
		t.Fatal("choosing 归档 did not archive the chat")
	}
	tt.Frame()
	if _, ok := tt.Find("chat row 发布准备"); ok {
		t.Fatalf("the archived row is still in the sidebar: %q", tt.Texts())
	}
	// Archiving a background chat does not move the conversation.
	if a.active() == nil || a.active().meta.ID != chats[0].meta.ID {
		t.Fatalf("archiving a background chat switched the window: %+v", a.active())
	}
}

// TestChatRowMenuArchiveIsDisabledWhileRunning pins the policy in the UI: a
// running chat shows 归档 disabled, choosing it refuses, and the row stays.
func TestChatRowMenuArchiveIsDisabledWhileRunning(t *testing.T) {
	a, chats := menuChatsFixture(t, "回归会话", "正在回答")
	chats[1].sending = true
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	if err := tt.RightClick("chat row 正在回答"); err != nil {
		t.Fatal(err)
	}
	if menu := tt.Menu(); !hasMenuItem(menu, "归档") {
		t.Fatalf("the running chat menu has no 归档 item: %q", menu)
	}
	err := tt.ChooseMenuItem("归档")
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("choosing the disabled 归档 item returned %v", err)
	}
	if chatArchived(chats[1]) {
		t.Fatal("a running chat was archived")
	}
	tt.Frame()
	if _, ok := tt.Find("chat row 正在回答"); !ok {
		t.Fatalf("the running row left the sidebar: %q", tt.Texts())
	}
}

// TestChatRowMenuArchiveMovesOffTheActiveChat is the switch rule: the newest
// unarchived chat becomes active instead of the hidden one.
func TestChatRowMenuArchiveMovesOffTheActiveChat(t *testing.T) {
	a, chats := menuChatsFixture(t, "旧会话", "新的会话")
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	if a.active() == nil || a.active().meta.ID != chats[0].meta.ID {
		t.Fatalf("the fixture did not start on 旧会话: %+v", a.active())
	}
	if err := tt.RightClick("chat row 旧会话"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("归档"); err != nil {
		t.Fatal(err)
	}
	if !chatArchived(chats[0]) {
		t.Fatal("the active chat was not archived")
	}
	got := a.active()
	if got == nil || got.meta.ID != chats[1].meta.ID {
		t.Fatalf("active chat is %+v, want 新的会话", got)
	}
}

// TestChatRowMenuArchiveLastChatShowsAnEmptyWindow is the hidden-chat trap:
// with nothing left to switch to, the archived title and messages leave the
// frame and the conversation reports that there is nothing to show.
func TestChatRowMenuArchiveLastChatShowsAnEmptyWindow(t *testing.T) {
	a, chats := menuChatsFixture(t, "最后一话")
	chats[0].items = []ChatItem{{
		ID: "u1", Kind: ChatUser, Text: "这条消息不应再出现",
	}}
	a.chat = chats[0].items

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if !tt.HasText("这条消息不应再出现") {
		t.Fatalf("the fixture did not draw its message: %q", tt.Texts())
	}

	if err := tt.RightClick("chat row 最后一话"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("归档"); err != nil {
		t.Fatal(err)
	}
	if !chatArchived(chats[0]) {
		t.Fatal("the last chat was not archived")
	}
	if a.active() != nil {
		t.Fatalf("the window fell back to a hidden chat: %+v", a.active())
	}
	tt.Frame()
	if tt.HasText("最后一话") {
		t.Fatalf("the archived title is still drawn: %q", tt.Texts())
	}
	if tt.HasText("这条消息不应再出现") {
		t.Fatalf("the archived message is still drawn: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row 最后一话"); ok {
		t.Fatalf("the archived row is still in the sidebar: %q", tt.Texts())
	}
	if !tt.HasText("没有可显示的对话") {
		t.Fatalf("the empty window state is missing: %q", tt.Texts())
	}
}

// TestBotChatIsNotOfferedArchive keeps the bot's own conversation out of the
// ordinary row menu: it draws as a bot entry, and that menu offers no 归档.
func TestBotChatIsNotOfferedArchive(t *testing.T) {
	a := New("")
	project := Project{
		ID:   "p1",
		Name: "One",
		Path: t.TempDir(),
		Bots: []Bot{DefaultBot("p1", time.Unix(100, 0))},
	}
	a.projects = []Project{project}
	a.projectsLoaded = true
	botChat := newChatState("项目 bot", "p1")
	botChat.meta.ID = "cccc0001"
	botChat.meta.Role = ChatRoleBot
	botChat.meta.BotID = "p1"
	a.chats = []*chatState{botChat}
	a.activeChatID = botChat.meta.ID
	a.loadActiveMirror(botChat)
	a.chatsLoaded = true

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("chat row 项目 bot"); ok {
		t.Fatalf("the bot chat drew as an ordinary chat row: %q", tt.Texts())
	}
	if err := tt.RightClick("bot entry cccc0001 Bot"); err != nil {
		t.Fatal(err)
	}
	if menu := tt.Menu(); hasMenuItem(menu, "归档") {
		t.Fatalf("the bot menu offers 归档: %q", menu)
	}
}
