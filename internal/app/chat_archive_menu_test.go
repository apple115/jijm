package app

import (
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

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("chat row 项目 bot"); ok {
		t.Fatalf("the bot chat drew as an ordinary chat row: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot row Bot"); !ok {
		// A narrow window keeps the rail out; the bar's bot picker is the
		// one way to the same row.
		if err := tt.Click("compact bots"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if err := tt.RightClick("bot row Bot"); err != nil {
		t.Fatal(err)
	}
	if menu := tt.Menu(); hasMenuItem(menu, "归档") {
		t.Fatalf("the bot menu offers 归档: %q", menu)
	}
}
