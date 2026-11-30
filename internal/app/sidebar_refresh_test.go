package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
	tt := ui.NewTester(a.View, 1440, 900)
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

func TestSidebarSearchIsAnIconUntilOpened(t *testing.T) {
	a, tt, _, _, _ := sidebarRefreshFixture(t)
	if _, ok := tt.Find("filter"); ok {
		t.Fatalf("a search field is visible in the sidebar: %q", tt.Texts())
	}
	if _, ok := tt.Find("sidebar search"); !ok {
		t.Fatalf("sidebar search icon missing")
	}
	if _, ok := tt.Find("new session sidebar"); !ok {
		t.Fatalf("new chat button missing")
	}
	if err := tt.Click("sidebar search"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("filter"); !ok {
		t.Fatalf("the search icon did not open the filter: %q", tt.Texts())
	}
	a.closeSidebarSearch()
	tt.Frame()
	if _, ok := tt.Find("filter"); ok {
		t.Fatalf("the filter stayed open after close: %q", tt.Texts())
	}
}

func TestSidebarProjectSwitcherMatchesArtboard(t *testing.T) {
	_, tt, _, _, _ := sidebarRefreshFixture(t)
	track, ok := tt.Find("sidebar project switcher")
	if !ok || track.H != 32 {
		t.Fatalf("switcher track = %+v, want 32 high: %q", track, tt.Texts())
	}
	for _, id := range []string{"p1", "p2", "p3"} {
		seg, ok := tt.Find("sidebar project segment " + id)
		if !ok || seg.H != 26 {
			t.Fatalf("segment %s = %+v, want 26 high: %q", id, seg, tt.Texts())
		}
	}
	more, ok := tt.Find("sidebar all projects")
	if !ok || more.H != 26 || more.W != 22 {
		t.Fatalf("⋯ = %+v, want 22x26: %q", more, tt.Texts())
	}
	if err := tt.RightClick("sidebar project segment p2"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, want := range []string{"新建聊天", "重命名", "删除"} {
		found := false
		for _, item := range menu {
			if item == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("segment menu lacks %q: %v", want, menu)
		}
	}
}

func TestSidebarBotCardReplacesBotsSection(t *testing.T) {
	a, tt, alpha, _, botChat := sidebarRefreshFixture(t)
	alpha.meta.BotID = "p1"
	alpha.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "hello"}}
	alpha.touchItems()
	a.loadActiveMirror(alpha)
	tt.Frame()
	if tt.HasText("BOTS") {
		t.Fatalf("the BOTS caption is still in the sidebar: %q", tt.Texts())
	}
	card, ok := tt.Find("bot card")
	if !ok {
		t.Fatalf("the Bot card is missing: %q", tt.Texts())
	}
	if card.H < 56 {
		t.Fatalf("Bot card = %+v, want at least 56 high", card)
	}
	if !tt.HasText("空闲") {
		t.Fatalf("the Bot card does not state its status: %q", tt.Texts())
	}
	if !tt.HasText("看板") {
		t.Fatalf("the Bot card lacks its board summary: %q", tt.Texts())
	}
	if err := tt.Click("bot card"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != botChat.meta.ID {
		t.Fatalf("clicking the Bot card opened %q, want the bot chat", a.activeChatID)
	}
}

// openBotFromCard reaches one of the project's bots through the card's
// menu: the card itself always opens the bot it shows.
func openBotFromCard(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.RightClick("bot card"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("打开 · " + name); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func TestSidebarSectionsSplitWaitingFromRecent(t *testing.T) {
	a, tt, _, _, _ := sidebarRefreshFixture(t)
	waiting := newChatState("needs approval", "p1")
	waiting.meta.BotID = "p1"
	waiting.meta.Updated = 4_000_000
	waiting.items = []ChatItem{{ID: "q1", Kind: ChatPermission,
		PermissionState: permissionPending, Text: "Run rm?"}}
	waiting.touchItems()
	a.chats = append(a.chats, waiting)
	tt.Frame()

	if !tt.HasText("动态") {
		t.Fatalf("the 动态 caption is missing: %q", tt.Texts())
	}
	if !tt.HasText("最近") {
		t.Fatalf("the 最近 caption is missing: %q", tt.Texts())
	}
	tile, ok := tt.Find("activity tile " + waiting.meta.ID)
	if !ok {
		t.Fatalf("the waiting chat has no activity row: %q", tt.Texts())
	}
	waitRow, ok := tt.Find("chat row " + waiting.meta.Title)
	if !ok {
		t.Fatalf("the waiting row is not openable: %q", tt.Texts())
	}
	nearRow, ok := tt.Find("chat row alpha")
	if !ok {
		t.Fatalf("the idle chat left 最近: %q", tt.Texts())
	}
	if waitRow.Y >= nearRow.Y {
		t.Fatalf("the waiting chat %+v is not above 最近 %+v", waitRow, nearRow)
	}
	if nearRow.H != 46 || waitRow.H != 46 {
		t.Fatalf("chat rows = %v/%v high, want 46", nearRow.H, waitRow.H)
	}
	if tile.Y < waitRow.Y-1 || tile.Y > waitRow.Y+waitRow.H {
		t.Fatalf("the activity tile %+v is not on its row %+v", tile, waitRow)
	}
	if !tt.HasText("等你批准") {
		t.Fatalf("the waiting row lacks its status line: %q", tt.Texts())
	}
}

func TestSidebarProjectRowLeavesTheSidebar(t *testing.T) {
	_, tt, _, _, _ := sidebarRefreshFixture(t)
	tt.Frame()
	if _, ok := tt.Find("sidebar project jijm"); ok {
		t.Fatalf("the project row is still in the sidebar: %q", tt.Texts())
	}
	if _, ok := tt.Find("sidebar project disclosure jijm"); ok {
		t.Fatalf("the project fold control is still in the sidebar: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row alpha"); !ok {
		t.Fatalf("the project's chats left with its row: %q", tt.Texts())
	}
}

// openProjectActions opens one project's action menu on its Bot card. The
// card is the project context at every width, so the same actions stay
// reachable where the switcher has no segments.
func openProjectActions(t *testing.T, tt *ui.Tester, _ string) {
	t.Helper()
	tt.Frame()
	if err := tt.RightClick("bot card"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
}

func TestSidebarRunsSectionListsProjectWorkers(t *testing.T) {
	a, tt, alpha, _, _ := sidebarRefreshFixture(t)
	a.runs = []Run{{
		ID: "run-1", Terminal: "t7", Name: "ui-refine", State: "live", Status: "working",
		Project: "p1", ChatID: alpha.meta.ID,
		CreatedMS: uint64(time.Now().Add(-5 * time.Minute).UnixMilli()),
	}}
	terminal := &terminalItem{address: "t9", name: "shell", projectID: "p1", phase: shellLive}
	a.terminals.items = []*terminalItem{terminal}
	tt.Frame()

	if !tt.HasText("运行") {
		t.Fatalf("the 运行 caption is missing: %q", tt.Texts())
	}
	run, ok := tt.Find("sidebar run run-1")
	if !ok {
		t.Fatalf("the project worker has no row: %q", tt.Texts())
	}
	if run.H != 38 {
		t.Fatalf("run row = %+v, want 38 high", run)
	}
	if !tt.HasText("local · t7") {
		t.Fatalf("the run row lacks its host and terminal: %q", tt.Texts())
	}
	term, ok := tt.Find("sidebar project terminal shell")
	if !ok {
		t.Fatalf("the project terminal has no row: %q", tt.Texts())
	}
	if term.H != 38 {
		t.Fatalf("terminal row = %+v, want 38 high", term)
	}
	if tt.HasText("终端") {
		t.Fatalf("the retired 终端 caption is still drawn: %q", tt.Texts())
	}
}

func TestSidebarFooterShowsSettingsAndArtboardTone(t *testing.T) {
	a, tt, _, _, _ := sidebarRefreshFixture(t)
	settings, ok := tt.Find("sidebar settings")
	if !ok {
		t.Fatalf("the sidebar settings entry is missing: %q", tt.Texts())
	}
	if settings.H > 32 {
		t.Fatalf("settings entry = %+v, want one footer row", settings)
	}
	if !tt.HasText("设置") || !tt.HasText("⌘,") {
		t.Fatalf("the settings entry lacks its word or chord: %q", tt.Texts())
	}
	img := tt.Image()
	if px := img.RGBAAt(100, 500); !sidebarSameColor(px, ui.Hex("#F9F9F8")) {
		t.Fatalf("sidebar paper = %v, want #F9F9F8", px)
	}
	row := requireSidebarRect(t, tt, "chat row alpha")
	if px := sidebarPixel(tt, row); !sidebarSameColor(px, ui.Hex("#F1F0EF")) {
		t.Fatalf("selected row = %v, want #EFECE5", px)
	}
	if err := tt.Click("sidebar settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen {
		t.Fatal("the settings entry did not open Settings")
	}
}

func TestSidebarBotCardSurvivesAChatOnlyFilter(t *testing.T) {
	a, tt, alpha, _, botChat := sidebarRefreshFixture(t)
	a.sidebarFilter = "alpha"
	if !filterMatch(a.sidebarFilter, alpha.meta.Title) {
		t.Fatal("fixture filter does not match the chat")
	}
	tt.Frame()
	if tt.HasText("还没有 Bot") {
		t.Fatalf("a chat-only filter turned the Bot card into its empty state: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot card"); !ok {
		t.Fatalf("the Bot card is missing: %q", tt.Texts())
	}
	if err := tt.Click("bot card"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != botChat.meta.ID {
		t.Fatalf("the filtered card opened %q, want the bot chat", a.activeChatID)
	}
	if project, ok := a.projectByID("p1"); !ok || len(ProjectBots(project)) != 1 {
		t.Fatalf("clicking the filtered card created a bot: %+v", ProjectBots(project))
	}
}

func TestSidebarCardMenuKeepsEveryProjectAction(t *testing.T) {
	_, tt, _, _, _ := sidebarRefreshFixture(t)
	if err := tt.RightClick("bot card"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, want := range []string{"新建聊天", "新建终端（Shell）",
		"编辑路径", "重命名", "更换 host…", "删除"} {
		found := false
		for _, item := range menu {
			if item == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("the card menu lacks %q: %v", want, menu)
		}
	}
}

func TestSidebarPaperStaysInsideTheSidebar(t *testing.T) {
	if lightAppearance.Surface != ui.Hex("#F1F0EF") {
		t.Fatalf("the app surface moved with the sidebar: %v", lightAppearance.Surface)
	}
	if got := sidebarAppearance(lightAppearance).Background; got != ui.Hex("#F9F9F8") {
		t.Fatalf("the sidebar paper = %v, want #F9F9F8", got)
	}
}

func TestBotCardStaysAboveTheScroll(t *testing.T) {
	_, tt, _, _, _ := sidebarRefreshFixture(t)
	scroll, ok := tt.Find("sidebar scroll")
	if !ok {
		t.Fatalf("the sidebar scroll is missing: %q", tt.Texts())
	}
	card, ok := tt.Find("bot card")
	if !ok {
		t.Fatalf("the Bot card is missing: %q", tt.Texts())
	}
	if card.Y+card.H > scroll.Y {
		t.Fatalf("the Bot card %+v sits inside the scroll %+v; it must stay fixed", card, scroll)
	}
}

func TestBotCardShowsOfflineForAnUnreachableHost(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	a.projects = []Project{{
		ID: "p1", Name: "Work", HostID: remoteHostTestID, Path: "/srv/work",
		Bots: []Bot{DefaultBot("p1", time.Unix(100, 0))},
	}}
	a.projectsLoaded = true
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if !tt.HasText("离线") {
		t.Fatalf("an unreachable host still reads idle: %q", tt.Texts())
	}
}

func TestSidebarNavCursorReachesTheWaitingRow(t *testing.T) {
	a, tt, _, _, _ := sidebarRefreshFixture(t)
	waiting := newChatState("needs approval", "p1")
	waiting.meta.BotID = "p1"
	waiting.meta.Updated = 4_000_000
	waiting.items = []ChatItem{{ID: "q1", Kind: ChatPermission,
		PermissionState: permissionPending}}
	waiting.touchItems()
	a.chats = append(a.chats, waiting)
	tt.Frame()
	if _, ok := tt.Find("sidebar nav cursor"); ok {
		t.Fatal("a cursor is drawn before any arrow press")
	}

	a.openSidebarSearch()
	a.sidebarFilter = "needs"
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if _, ok := tt.Find("sidebar nav cursor"); !ok {
		t.Fatalf("the arrow landed without a visible cursor: %q", tt.Texts())
	}
}

func TestSidebarTitlesShareOneLeftEdge(t *testing.T) {
	a, tt, alpha, _, _ := sidebarRefreshFixture(t)
	a.runs = []Run{{ID: "r1", Terminal: "t7", Name: "work", State: "live",
		Status: "working", Project: "p1", ChatID: alpha.meta.ID}}
	tt.Frame()
	working, ok := tt.Find("alpha")
	if !ok {
		t.Fatalf("the working chat title is missing: %q", tt.Texts())
	}
	idle, ok := tt.Find("gamma")
	if !ok {
		t.Fatalf("the idle chat title is missing: %q", tt.Texts())
	}
	if working.X != idle.X {
		t.Fatalf("titles start at %.1f and %.1f; the state slot must stay reserved", working.X, idle.X)
	}
}

func TestBotPageUsesTheWideColumn(t *testing.T) {
	_, tt, _, _, _, _ := botSurfaceFixture(t)
	tt.SetSize(1600, 1000)
	tt.Frame()
	composer, ok := tt.Find("bot composer container")
	if !ok {
		t.Fatalf("the bot composer is missing: %q", tt.Texts())
	}
	if composer.W <= chatContentWidth {
		t.Fatalf("bot composer = %.1f wide, want more than the memo column %.1f", composer.W, chatContentWidth)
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

func TestSidebarCollapsesAndRestores(t *testing.T) {
	a, tt, _, _, _ := sidebarRefreshFixture(t)
	tt.Frame()
	if err := tt.Click("hide sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.sidebarCollapsed {
		t.Fatal("the hide control did not collapse the sidebar")
	}
	if _, ok := tt.Find("sidebar search"); ok {
		t.Fatalf("the collapsed sidebar is still drawn: %q", tt.Texts())
	}
	if _, ok := tt.Find("show sidebar"); !ok {
		t.Fatalf("no way to bring the sidebar back: %q", tt.Texts())
	}
	chat, ok := tt.Find("chat pane")
	if !ok || chat.X > 1 {
		t.Fatalf("the chat does not take the window: %+v", chat)
	}
	if err := tt.Click("show sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sidebarCollapsed {
		t.Fatal("the show control did not restore the sidebar")
	}
	if _, ok := tt.Find("sidebar search"); !ok {
		t.Fatalf("the restored sidebar is missing: %q", tt.Texts())
	}
}
