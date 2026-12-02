package app

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/memory"
)

func TestMultiBotSidebarSectionDialogAndWorkChatTags(t *testing.T) {
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "默认 Bot"
	iosBot := Bot{
		ID: "bot-ios", ProjectID: "p1", Name: "iOS Bot",
		Instructions: "负责 iOS 客户端与发版", MemoryScope: BotMemoryScopeProject,
		ProactiveLevel: BotProactiveQuiet, Created: 101,
	}
	chats := []Chat{
		{ID: "bbbb0001", Title: "默认 Bot", ProjectID: "p1", Role: ChatRoleBot, BotID: primary.Key()},
		{ID: "bbbb0002", Title: "iOS Bot", ProjectID: "p1", Role: ChatRoleBot, BotID: iosBot.Key()},
		{ID: "cccc0001", Title: "修 iOS 滑动", ProjectID: "p1", Role: ChatRoleWork, BotID: iosBot.Key()},
	}
	f := newBotLifecycleFixture(t, []Bot{primary, iosBot}, chats)
	a := f.app
	a.selectedProjectID = "p1"
	tt := ui.NewTester(a.View, 1200, 800)

	// Both bots appear directly in the collapsible BOTS section, and the work
	// chat carries its owning bot's source tag.
	if !slices.Contains(tt.Texts(), "bot row 默认 Bot") || !slices.Contains(tt.Texts(), "bot row iOS Bot") {
		t.Fatalf("expected both bots in BOTS section: %q", tt.Texts())
	}
	if !slices.Contains(tt.Texts(), "chat bot tag iOS Bot") {
		t.Fatalf("expected work chat to show owning bot tag: %q", tt.Texts())
	}

	// Collapsing BOTS hides the bot rows; clicking again expands them.
	if err := tt.Click("bots section toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if slices.Contains(tt.Texts(), "bot row iOS Bot") {
		t.Fatalf("collapsed BOTS section still rendered bot rows: %q", tt.Texts())
	}
	if err := tt.Click("bots section toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Contains(tt.Texts(), "bot row iOS Bot") {
		t.Fatalf("re-expanded BOTS section missing bot rows: %q", tt.Texts())
	}

	// Clicking "+ 新建 Bot" opens the lightweight dialog and creates a bot with
	// custom name, instructions, and model.
	if err := tt.Click("sidebar new bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.newBotDialog.open {
		t.Fatal("new bot dialog did not open")
	}
	a.newBotDialog.name = "发版 Bot"
	a.newBotDialog.instructions = "负责打包与签名"
	a.newBotDialog.model = "sonnet"
	a.confirmNewBotDialog()
	tt.Frame()

	if a.newBotDialog.open {
		t.Fatalf("new bot dialog stayed open with err=%q", a.newBotDialog.err)
	}
	project, _ := a.projectByID("p1")
	bots := ProjectBots(project)
	if len(bots) != 3 {
		t.Fatalf("expected 3 bots after create, got %d", len(bots))
	}
	created := bots[2]
	if created.Name != "发版 Bot" || created.Instructions != "负责打包与签名" || created.Model != "sonnet" {
		t.Fatalf("created bot mismatch: %+v", created)
	}
	if a.active() == nil || a.active().meta.BotID != created.Key() {
		t.Fatalf("new bot chat was not opened: %+v", a.active())
	}

	// Submitting the dialog with all fields empty creates a default-named Bot 4.
	a.openNewBotDialog("p1")
	a.confirmNewBotDialog()
	tt.Frame()
	if a.newBotDialog.open {
		t.Fatalf("empty new bot dialog stayed open with err=%q", a.newBotDialog.err)
	}
	project, _ = a.projectByID("p1")
	bots = ProjectBots(project)
	if len(bots) != 4 || bots[3].Name != "Bot 4" {
		t.Fatalf("expected default-named Bot 4, got %+v", bots)
	}
}

func TestBotMemoryPageShowsAndWritesProjectSharedMemory(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", t.TempDir()+"/settings.json")
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm"}}
	a.openBotMemory("p1", "bot-ios")

	a.botMemoryStartNew()
	a.botSurface.memoryEditScope = memory.ScopeProjectShared
	a.botSurface.memoryEditKindLabel = "指令"
	a.botSurface.memoryEditTitle = "所有 Bot 统一使用中文汇报"
	a.botMemorySaveEdit()
	if a.botSurface.memoryEditErr != "" {
		t.Fatalf("save shared memory failed: %q", a.botSurface.memoryEditErr)
	}

	// Switching to another bot in the same project still sees the shared entry
	// under the "项目共享" filter.
	a.openBotMemory("p1", "bot-be")
	a.botMemorySetFilter(botMemoryFilterShared)
	groups := a.botMemoryGroups()
	if len(groups) != 1 || groups[0].title != "项目共享记忆" || len(groups[0].rows) != 1 {
		t.Fatalf("shared memory groups for peer bot = %+v", groups)
	}
	if !a.botMemoryEntryEditable(groups[0].rows[0].entry) {
		t.Fatal("shared project memory should be editable by peer bots in the same project")
	}
}
