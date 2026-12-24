package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
)

// mobileBotFixture puts a project bot chat on screen in the phone shell,
// the way tapping a bot row in the Bot tab does.
func mobileBotFixture(t *testing.T) (*App, *chatState, *ui.Tester) {
	t.Helper()
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha", Bots: []Bot{{ID: "b1", ProjectID: "p1", Name: "Ops"}}}}
	botChat := newChatState("Ops", "p1")
	botChat.meta.Role = ChatRoleBot
	botChat.meta.BotID = "b1"
	a.chats = []*chatState{botChat}
	a.activeChatID = botChat.meta.ID
	a.loadActiveMirror(botChat)
	a.phonePush(phoneRoute{kind: phoneRouteBot, projectID: "p1"})

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	return a, botChat, tt
}

// Typing in the bot page's composer must survive the publishes every
// keystroke and every streamed token cause: the field keeps keyboard
// focus and the draft keeps growing. Before the fix the whole bot body
// sat under Dynamic(rev), so each publish rebuilt the native text field
// and the iOS keyboard lost its editor after the first character.
func TestMobileBotComposerKeepsFocusWhileTyping(t *testing.T) {
	a, _, tt := mobileBotFixture(t)

	if _, ok := tt.Find("bot composer container"); !ok {
		t.Fatalf("expected bot composer on the bot page; texts %q", tt.Texts())
	}
	if err := tt.Focus("message"); err != nil {
		t.Fatalf("focus bot composer: %v", err)
	}
	for _, s := range []string{"你", "好", " bot", "，继续输入"} {
		tt.Type(s)
		a.publishUI()
		tt.Frame()
		if !tt.Focused("message") {
			t.Fatalf("composer lost focus after typing %q (draft %q)", s, a.draft)
		}
	}
	for range 3 {
		tt.Frame()
	}
	if want := "你好 bot，继续输入"; a.draft != want {
		t.Fatalf("draft = %q, want %q", a.draft, want)
	}
}

// The bot composer's controls are fingers on a phone: attach and send
// clear the 34pt floor the mobile composer uses, and the field itself
// stays wide enough to type in beside them.
func TestMobileBotComposerTouchTargets(t *testing.T) {
	_, _, tt := mobileBotFixture(t)

	field, ok := tt.Find("message")
	if !ok {
		t.Fatal("expected bot composer field")
	}
	if field.W < 180 {
		t.Fatalf("bot composer field squeezed to W=%v on a 390pt phone", field.W)
	}
	for _, label := range []string{"bot composer attach image", "bot composer attach file", "bot composer send"} {
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("expected %q on the bot page", label)
		}
		if rect.W < 34 || rect.H < 34 {
			t.Fatalf("%q is %vx%v, below the 34pt mobile touch floor", label, rect.W, rect.H)
		}
	}
}

// Switching bot sub-tabs must still work from the segmented bar, and each
// tab's own content mount is the only thing rebuilt.
func TestMobileBotTabsSwitch(t *testing.T) {
	a, _, tt := mobileBotFixture(t)

	if _, ok := tt.Find("bot composer container"); !ok {
		t.Fatal("expected chat tab with composer first")
	}
	if err := tt.Click("bot.tab.1"); err != nil {
		t.Fatalf("click Board tab: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("expected board after tapping 看板; texts %q", tt.Texts())
	}
	if err := tt.Click("bot.tab.0"); err != nil {
		t.Fatalf("click Chat tab: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("bot composer container"); !ok {
		t.Fatalf("expected composer back on Chat tab; texts %q", tt.Texts())
	}
	if a.mobileUI.phoneBotTab != 0 {
		t.Fatalf("phoneBotTab = %d, want 0", a.mobileUI.phoneBotTab)
	}
}

// On a phone the memory page is one pane at a time: editing takes the
// full width (not the sliver left by the desktop's fixed 380 list pane),
// and the back row returns to the list.
func TestMobileBotMemoryNarrowSinglePane(t *testing.T) {
	a, _, tt := mobileBotFixture(t)

	a.mobileUI.phoneBotTab = 3
	a.botSurface.memoryLoaded = true
	a.botSurface.memoryEditing = true
	a.botSurface.memoryEditTitle = "标题"
	a.publishUI()
	tt.Frame()

	if _, ok := tt.Find("memory list pane"); ok {
		t.Fatal("list pane must hide while editing on a narrow screen")
	}
	title, ok := tt.Find("memory edit title")
	if !ok {
		t.Fatalf("expected memory edit title field; texts %q", tt.Texts())
	}
	if title.W < 200 {
		t.Fatalf("memory title field squeezed to W=%v on a 390pt phone", title.W)
	}
	if err := tt.Focus("memory edit title"); err != nil {
		t.Fatalf("focus memory title: %v", err)
	}
	tt.Type("x")
	a.publishUI()
	tt.Frame()
	if !tt.Focused("memory edit title") {
		t.Fatal("memory title lost focus after a publish")
	}

	if err := tt.Click("memory back"); err != nil {
		t.Fatalf("click memory back: %v", err)
	}
	tt.Frame()
	if a.botSurface.memoryEditing {
		t.Fatal("memory back must cancel the edit on a narrow screen")
	}
	if _, ok := tt.Find("memory list pane"); !ok {
		t.Fatalf("expected list pane back after memory back; texts %q", tt.Texts())
	}
	list, ok := tt.Find("memory list pane")
	if !ok {
		t.Fatal("expected memory list pane")
	}
	if list.W < 350 {
		t.Fatalf("memory list pane is W=%v on a 390pt phone, want near-full width", list.W)
	}
}

// The phone Bot tab can create its first bot: the button opens the
// dialog on-screen (clamped to the phone width) and its name field
// takes typed input that survives publishes.
func TestMobileBotCreateDialogOnPhone(t *testing.T) {
	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha"}}
	c1 := newChatState("Alpha chat", "p1")
	c2 := newChatState("Second chat", "p1")
	a.chats = []*chatState{c1, c2}
	a.activeChatID = c1.meta.ID
	a.loadActiveMirror(c1)
	a.mobileUI.phoneTab = phoneTabBot

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	if _, ok := tt.Find("phone.newBot"); !ok {
		t.Fatalf("expected 新建 Bot entry on the phone Bot tab; texts %q", tt.Texts())
	}
	if err := tt.Click("phone.newBot"); err != nil {
		t.Fatalf("click phone.newBot: %v", err)
	}
	tt.Frame()
	field, ok := tt.Find("new bot name")
	if !ok {
		t.Fatalf("expected new-bot name field; texts %q", tt.Texts())
	}
	if field.X < 0 || field.X+field.W > 390 {
		t.Fatalf("new-bot dialog spills off a 390pt phone: %+v", field)
	}
	if err := tt.Focus("new bot name"); err != nil {
		t.Fatalf("focus new bot name: %v", err)
	}
	tt.Type("小助手")
	a.publishUI()
	tt.Frame()
	if !tt.Focused("new bot name") {
		t.Fatal("new-bot name field lost focus after a publish")
	}
	for range 3 {
		tt.Frame()
	}
	if a.newBotDialog.name != "小助手" {
		t.Fatalf("new bot name = %q, want 小助手", a.newBotDialog.name)
	}
}
