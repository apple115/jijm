package app

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// sidebarRefreshFixture is the sidebar refresh acceptance fixture: three
// projects, one bot chat and one waiting chat, at the artboard's 280 DIP.
func sidebarRefreshFixture(t *testing.T) (*App, *ui.Tester, *chatState, *chatState, *chatState) {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.projects = []Project{
		{ID: "p1", Name: "jijm", Path: "/code/jijm", Bots: []Bot{DefaultBot("p1", time.Unix(1000, 0))}},
		{ID: "p2", Name: "website", Machine: "box", Path: "/srv/web"},
		{ID: "p3", Name: "Scroll Lab", Path: "/code/scroll"},
	}
	a.projectsLoaded = true
	alpha, beta := newChatState("alpha", "p1"), newChatState("beta", "p2")
	gamma := newChatState("gamma", "p1")
	alpha.meta.Updated, beta.meta.Updated, gamma.meta.Updated = 3_000_000, 2_000_000, 1_000_000
	botChat := newChatState("Bot", "p1")
	botChat.meta.Role, botChat.meta.BotID = ChatRoleBot, "p1"
	botChat.meta.Updated = 500_000
	a.chats = []*chatState{alpha, beta, gamma, botChat}
	a.activeChatID = alpha.meta.ID
	a.loadActiveMirror(alpha)
	a.selectedProjectID = "p1"
	a.machines = []Machine{{Name: "local", Local: true, State: "connected"}}
	a.sidebarWidth = 280
	tt := ui.NewTester(a.View, float32(1440), float32(900))
	tt.Frame()
	return a, tt, alpha, beta, botChat
}

// switchSidebarProjectAnyWidth reaches a project through the segmented
// switcher when the sidebar is wide enough for segments, or through the ⋯
// picker at narrow widths.
func switchSidebarProjectAnyWidth(t *testing.T, tt *ui.Tester, id string) {
	t.Helper()
	if _, ok := tt.Find("sidebar project segment " + id); ok {
		if err := tt.Click("sidebar project segment " + id); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		return
	}
	if err := tt.Click("sidebar all projects"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("project picker " + id); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
}

// openBotFromCard opens one of the project's bots directly from its BOTS row.
func openBotFromCard(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click("bot row " + name); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

// openProjectActions opens one project's action menu on its switcher segment,
// or on the compact project button when the sidebar is narrow.
func openProjectActions(t *testing.T, tt *ui.Tester, projectID string) {
	t.Helper()
	tt.Frame()
	target := "sidebar project segment " + projectID
	if _, ok := tt.Find(target); !ok {
		target = "sidebar all projects"
	}
	if err := tt.RightClick(target); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
}

func TestSidebarBotCardSurvivesAChatOnlyFilter(t *testing.T) {
	a, tt, alpha, _, botChat := sidebarRefreshFixture(t)
	a.sidebarFilter = "alpha"
	if !filterMatch(a.sidebarFilter, alpha.meta.Title) {
		t.Fatal("fixture filter does not match the chat")
	}
	openProjectRail(t, tt)
	if tt.HasText("还没有 Bot") {
		t.Fatalf("a chat-only filter turned the Bot card into its empty state: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot row Bot"); !ok {
		t.Fatalf("the Bot row is missing: %q", tt.Texts())
	}
	if err := tt.Click("bot row Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != botChat.meta.ID {
		t.Fatalf("the filtered row opened %q, want the bot chat", a.activeChatID)
	}
	if project, ok := a.projectByID("p1"); !ok || len(ProjectBots(project)) != 1 {
		t.Fatalf("clicking the filtered row created a bot: %+v", ProjectBots(project))
	}
}

func TestSidebarPaperStaysInsideTheSidebar(t *testing.T) {
	if jui.LightAppearance.Surface != s.Hex("#FCFCFB") {
		t.Fatalf("the app surface moved with the sidebar: %v", jui.LightAppearance.Surface)
	}
	if got := jui.SidebarAppearance(jui.LightAppearance).Background; got != s.Hex("#FAFAF8") {
		t.Fatalf("the sidebar paper = %v, want #FAFAF8", got)
	}
}

func TestSidebarUnreadDotLeadsAndRunningDotTrails(t *testing.T) {
	a, tt, alpha, _, _ := sidebarRefreshFixture(t)
	a.runs = []Run{{ID: "r1", Terminal: "t7", Name: "work", State: "live",
		Status: "working", Project: "p1", ChatID: alpha.meta.ID}}
	var gamma *chatState
	for _, c := range a.chats {
		if c.meta.Title == "gamma" {
			gamma = c
		}
	}
	if gamma == nil {
		t.Fatal("the gamma chat is missing from the fixture")
	}
	tt.Frame()
	// An idle row draws no dot at all: its title gets the full width.
	if _, ok := tt.Find("chat status " + gamma.meta.ID); ok {
		t.Fatalf("the idle chat row drew a status dot: %q", tt.Texts())
	}
	working, ok := tt.Find("chat status " + alpha.meta.ID)
	if !ok {
		t.Fatalf("the working chat status is missing: %q", tt.Texts())
	}
	row, ok := tt.Find("chat row " + alpha.meta.ID)
	if !ok {
		t.Fatalf("the working chat row is missing: %q", tt.Texts())
	}
	if working.X < row.X+row.W/2 || working.X+working.W > row.X+row.W {
		t.Fatalf("status dot %+v is not at the row's right edge %+v", working, row)
	}
	// An unread row leads with its ink dot beside the title and draws the
	// update rule on the row's left edge, so it is seen before reading.
	a.setChatUnread(gamma.meta.ID, true)
	tt.Frame()
	unread, ok := tt.Find("chat status " + gamma.meta.ID)
	if !ok {
		t.Fatalf("the unread chat status is missing: %q", tt.Texts())
	}
	gammaRow, ok := tt.Find("chat row " + gamma.meta.ID)
	if !ok {
		t.Fatalf("the unread chat row is missing: %q", tt.Texts())
	}
	if unread.X >= gammaRow.X+gammaRow.W/2 {
		t.Fatalf("unread dot %+v should lead the title in row %+v", unread, gammaRow)
	}
	if _, ok := tt.Find("chat updated " + gamma.meta.ID); !ok {
		t.Fatalf("the unread row drew no update rule: %q", tt.Texts())
	}
	if working.X <= row.X+row.W/2 {
		t.Fatalf("running dot %+v should stay at the row's right edge %+v", working, row)
	}
}

func TestBotPageUsesTheWideColumn(t *testing.T) {
	_, tt, _, _, _, _ := botSurfaceFixture(t)
	tt.Resize(float32(1600), float32(1000))
	tt.Frame()
	composer, ok := tt.Find("bot composer container")
	if !ok {
		t.Fatalf("the bot composer is missing: %q", tt.Texts())
	}
	if composer.W <= jui.ChatContentWidth {
		t.Fatalf("bot composer = %.1f wide, want more than the memo column %.1f", composer.W, jui.ChatContentWidth)
	}
}

func TestBotOutgoingRowsHaveNoAvatar(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	now := time.Now()
	bot.items = []ChatItem{
		{ID: "bot-user-1", Kind: ChatUser, Text: "第一条", Time: now.Add(-8 * time.Minute)},
		{ID: "bot-user-2", Kind: ChatUser, Text: "第二条", Time: now.Add(-7 * time.Minute)},
	}
	bot.touchItems()
	a.loadActiveMirror(bot)
	tt.Frame()

	if _, ok := tt.Find("apple115"); ok {
		t.Fatalf("the person's avatar is still drawn: %q", tt.Texts())
	}
	if tt.HasText("a115") {
		t.Fatalf("the person's monogram is still drawn: %q", tt.Texts())
	}
	first, ok := tt.Find("bot bubble outgoing bot-user-1")
	if !ok {
		t.Fatalf("the first outgoing bubble is missing: %q", tt.Texts())
	}
	second, _ := tt.Find("bot bubble outgoing bot-user-2")
	if first.X+first.W != second.X+second.W {
		t.Fatalf("outgoing bubbles do not share their right edge: %+v %+v", first, second)
	}
}

func TestBotPageOffersLaunchActions(t *testing.T) {
	a, tt, _, running, _, _ := botSurfaceFixture(t)
	tt.Frame()
	if _, ok := tt.Find("bot launch row"); !ok {
		t.Fatalf("the bot page has no launch row: %q", tt.Texts())
	}
	if err := tt.Click("bot launch worker"); err != nil {
		t.Fatal(err)
	}
	if !a.newWorkerOpen {
		t.Fatal("the launch row did not open the new-worker form")
	}
	a.newWorkerOpen = false

	a.selectChat(running.meta.ID)
	tt.Frame()
	if _, ok := tt.Find("bot launch row"); ok {
		t.Fatalf("a work chat drew the bot launch row: %q", tt.Texts())
	}
}
