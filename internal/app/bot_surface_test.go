package app

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/memory"
)

// botSurfaceFixture is one project with its bot chat and three work chats:
// one running, one waiting on a permission card and one finished. The bot chat
// is active, so the board is on screen.
func botSurfaceFixture(t *testing.T) (*App, *ui.Tester, *chatState, *chatState, *chatState, *chatState) {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.projects = []Project{{
		ID: "p1", Name: "jijm", Path: "/code/jijm",
		Bot: &Bot{ProjectID: "p1", Name: "Bot", MemoryScope: BotMemoryScopeProject,
			ProactiveLevel: BotProactiveQuiet},
	}}
	a.projectsLoaded = true
	bot := newChatState("Bot", "p1")
	bot.meta.Role, bot.meta.BotID, bot.meta.AutoTitle = ChatRoleBot, "p1", false
	bot.meta.Updated = 5_000
	running := newChatState("修登录", "p1")
	running.meta.Role = ChatRoleWork
	running.meta.BotID = "p1"
	running.meta.Updated = 4_000
	running.sending = true
	waiting := newChatState("跑测试", "p1")
	waiting.meta.Role = ChatRoleWork
	waiting.meta.BotID = "p1"
	waiting.meta.Updated = 3_000
	done := newChatState("部署", "p1")
	done.meta.Role = ChatRoleWork
	done.meta.BotID = "p1"
	done.meta.Updated = 2_000
	done.items = []ChatItem{{ID: "u-done", Kind: ChatUser, Text: "deploy it"}}
	a.chats = []*chatState{bot, running, waiting, done}
	// Entering a bot chat opens its board card; loadActiveMirror is the
	// switch that applies that default to the first chat on screen.
	a.loadActiveMirror(bot)
	a.selectedProjectID = "p1"
	a.runs = []Run{{
		ID: "run-wait", ChatID: waiting.meta.ID, Terminal: "t1", Name: "tests",
		State: "live", Status: "blocked", StatusKind: "permission", CreatedMS: 3_000,
	}}
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	return a, tt, bot, running, waiting, done
}

// TestRestoredBotChatOpensItsBoardCard pins the cold start: a document whose
// active chat is the bot's installs that chat without a switch, and the card
// still opens on the board. A restored ordinary chat stays folded.
func TestRestoredBotChatOpensItsBoardCard(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{{
		ID: "p1", Name: "jijm", Path: "/code/jijm",
		Bot: &Bot{ProjectID: "p1", Name: "Bot", MemoryScope: BotMemoryScopeProject,
			ProactiveLevel: BotProactiveQuiet},
	}}
	a.projectsLoaded = true
	a.restoreChatID = "abcdef01"
	a.applyLoadedChats([]Chat{{
		ID: "abcdef01", Title: "Bot", ProjectID: "p1", BotID: "p1",
		Role: ChatRoleBot, Updated: 2,
	}}, 1)
	bot := a.active()
	if bot == nil || bot.meta.ID != "abcdef01" {
		t.Fatalf("the restored bot chat is not active: %+v", bot)
	}
	if !a.git.open || a.inspector.tab != inspectorBoard {
		t.Fatalf("restored bot chat did not open its board: open=%v tab=%v",
			a.git.open, a.inspector.tab)
	}

	other := New("")
	other.restoreChatID = "bbbb0001"
	other.applyLoadedChats([]Chat{{ID: "bbbb0001", Title: "work", Role: ChatRoleWork}}, 1)
	if other.active() == nil || other.active().meta.ID != "bbbb0001" {
		t.Fatalf("the restored work chat is not active: %+v", other.active())
	}
	if other.git.open {
		t.Fatalf("a restored ordinary chat opened the inspector: tab=%v", other.inspector.tab)
	}
}

// TestBotOutgoingRowsKeepOneRightEdge pins the bot transcript's person side:
// no account avatar on either edge, and every outgoing bubble ends on the
// same right edge whether it opens a run or follows one.
func TestBotOutgoingRowsKeepOneRightEdge(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	now := time.Now()
	bot.items = []ChatItem{
		{ID: "bot-in-1", Kind: ChatAssistant, Text: "先看一眼", Time: now.Add(-9 * time.Minute)},
		{ID: "bot-user-1", Kind: ChatUser, Text: "第一条", Time: now.Add(-8 * time.Minute)},
		{ID: "bot-user-2", Kind: ChatUser, Text: "第二条", Time: now.Add(-7 * time.Minute)},
		{
			ID: "bot-tool-1", Kind: ChatTool, ToolName: "Bash",
			ToolDetail: "go test ./...", ToolDone: true, ToolOK: true,
			Time: now.Add(-6 * time.Minute),
		},
		{ID: "bot-user-3", Kind: ChatUser, Text: "另一段", Time: now.Add(-5 * time.Minute)},
	}
	bot.touchItems()
	a.loadActiveMirror(bot)
	tt.Frame()

	if _, ok := tt.Find("apple115"); ok || tt.HasText("a115") {
		t.Fatalf("the person's avatar is still drawn: %q", tt.Texts())
	}
	first := requireSidebarRect(t, tt, "bot bubble outgoing bot-user-1")
	second := requireSidebarRect(t, tt, "bot bubble outgoing bot-user-2")
	next := requireSidebarRect(t, tt, "bot bubble outgoing bot-user-3")
	if first.X+first.W != second.X+second.W || first.X+first.W != next.X+next.W {
		t.Fatalf("outgoing bubbles do not share a right edge: %+v %+v %+v", first, second, next)
	}
}

// centerX is the horizontal middle of a rect, for alignment comparisons.
func centerX(r ui.Rect) float32 { return r.X + r.W/2 }

// TestBotChatAlwaysRunsAutoPermission pins the bot's one permission rule: a
// new bot chat starts in auto, an older one stored as empty or dontAsk is
// migrated, and the composer offers no permission control at all.
func TestBotChatAlwaysRunsAutoPermission(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{{ID: "p2", Name: "fresh", Path: "/code/fresh"}}
	a.projectsLoaded = true
	meta, created, err := a.EnsureProjectBotChat("p2")
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("the fresh project did not create its bot chat")
	}
	if meta.Mode != "auto" {
		t.Fatalf("new bot chat mode = %q, want auto", meta.Mode)
	}

	for _, stored := range []string{"", "dontAsk"} {
		fa, _, bot, _, _, _ := botSurfaceFixture(t)
		bot.meta.Mode = stored
		meta, created, err := fa.EnsureProjectBotChat("p1")
		if err != nil {
			t.Fatal(err)
		}
		if created {
			t.Fatalf("an existing bot chat with mode %q was created again", stored)
		}
		if meta.Mode != "auto" {
			t.Fatalf("existing bot chat mode %q migrated to %q, want auto", stored, meta.Mode)
		}
		if got := permissionModeForChat(bot.meta); got != "auto" {
			t.Fatalf("permissionModeForChat after migration = %q, want auto", got)
		}
	}

	// The bot page's composer has no permission control, and its shortcut
	// cannot change a mode the page does not offer.
	fa, tt, bot, running, _, _ := botSurfaceFixture(t)
	if _, ok := tt.Find("chat permission"); ok {
		t.Fatalf("the bot composer still draws a permission control: %q", tt.Texts())
	}
	bot.meta.Mode = "auto"
	bot.composer.permissionOpen = true
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if bot.composer.permissionOpen {
		t.Fatal("the hidden permission palette stayed open")
	}
	if bot.meta.Mode != "auto" {
		t.Fatalf("the permission shortcut changed the bot mode to %q", bot.meta.Mode)
	}

	fa.loadActiveMirror(running)
	fa.activeChatID = running.meta.ID
	tt.Frame()
	if _, ok := tt.Find("chat permission"); !ok {
		t.Fatalf("a regular chat lost its permission control: %q", tt.Texts())
	}
}

func TestSidebarBotsRowHighlightsItsActiveChat(t *testing.T) {
	a, tt, bot, running, _, _ := botSurfaceFixture(t)
	a.loadActiveMirror(running)
	a.activeChatID = running.meta.ID
	tt.Frame()

	if _, ok := tt.Find("bot row Bot"); !ok {
		t.Fatalf("the Bot row is missing: %q", tt.Texts())
	}
	if err := tt.Click("bot row Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != bot.meta.ID {
		t.Fatalf("the Bot row opened %q, want %q", a.activeChatID, bot.meta.ID)
	}
	if !tt.HasText("Idle") && !tt.HasText("Running") {
		t.Fatalf("the open bot's row lost its state: %q", tt.Texts())
	}
}

func TestBotEntryNamePrefersRecordThenChat(t *testing.T) {
	chat := newChatState("chat title", "p1")
	record := Bot{ID: "p1", ProjectID: "p1", Name: "Relay"}
	if got := botEntryName(record, chat); got != "Relay" {
		t.Fatalf("record name = %q, want Relay", got)
	}
	nameless := Bot{ID: "p1", ProjectID: "p1", Name: "  "}
	if got := botEntryName(nameless, chat); got != "chat title" {
		t.Fatalf("chat title fallback = %q, want chat title", got)
	}
	if got := botEntryName(Bot{ID: "p1", ProjectID: "p1"}, nil); got != BotDefaultName {
		t.Fatalf("default name = %q, want %q", got, BotDefaultName)
	}
}

func TestBotBoardHelpers(t *testing.T) {
	if !botBoardGroupProminent(BoardGroupWaiting) {
		t.Fatal("等你 must be the prominent group")
	}
	for _, key := range []string{BoardGroupRunning, BoardGroupDone, BoardGroupAnomaly} {
		if botBoardGroupProminent(key) {
			t.Fatalf("%s must not be the prominent group", key)
		}
	}

	now := time.Unix(1_700_000_000, 0)
	if got := botBoardActivityLabel(now.Add(-90*time.Second).UnixMilli(), now); got != "1m" {
		t.Fatalf("90s ago = %q, want 1m", got)
	}
	if got := botBoardActivityLabel(0, now); got != "" {
		t.Fatalf("unknown activity = %q, want empty", got)
	}
	row := BoardRow{ChatID: "c1", Title: "修登录", Status: "In progress",
		LastActivity: now.Add(-2 * time.Hour).UnixMilli()}
	tip := botBoardRowTip(row, now)
	for _, want := range []string{"修登录", "In progress", "最近活动", "点击打开会话"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("row tip %q is missing %q", tip, want)
		}
	}

	board := BuildBoard("p1", "p1", boardTestChats(), boardTestRuns())
	want := map[string]int{
		BoardGroupRunning: 1,
		BoardGroupWaiting: 2,
		BoardGroupDone:    1,
		BoardGroupAnomaly: 2,
	}
	counts := botBoardCounts(board)
	for key, n := range want {
		if counts[key] != n {
			t.Fatalf("%s count = %d, want %d", key, counts[key], n)
		}
	}
	if got := botBoardGroupSummary(board.Group(BoardGroupWaiting)); got != "等你 2" {
		t.Fatalf("waiting summary = %q", got)
	}
	if row, ok := botBoardTestRow(board, BoardGroupWaiting, "aaaa0002"); !ok || row.Status != "等你批准" {
		t.Fatalf("waiting row lookup = %+v, %v", row, ok)
	}
}

// botBoardTestRow finds one row by group and jump target.
func botBoardTestRow(board ProjectBoard, groupKey, chatID string) (BoardRow, bool) {
	for _, row := range board.Group(groupKey).Rows {
		if row.ChatID == chatID {
			return row, true
		}
	}
	return BoardRow{}, false
}

// botBoardCounts sums rows per group for the layout tests.
func botBoardCounts(board ProjectBoard) map[string]int {
	out := make(map[string]int, len(board.Groups))
	for _, group := range board.Groups {
		out[group.Key] = len(group.Rows)
	}
	return out
}

// botBoardGroupSummary is the heading a test can quote: title and count.
func botBoardGroupSummary(group BoardGroup) string {
	return group.Title + " " + strconv.Itoa(len(group.Rows))
}

// TestBotGoalHelpers pins the Goals view's pure data: plan completion, status
// words and the display order.
func TestBotGoalHelpers(t *testing.T) {
	done, total := goalPlanCounts([]memory.PlanStep{
		{Text: "看板"},
		{Text: "Goals", Done: true},
	})
	if done != 1 || total != 2 {
		t.Fatalf("plan counts = %d/%d, want 1/2", done, total)
	}
	if done, total := goalPlanCounts(nil); done != 0 || total != 0 {
		t.Fatalf("empty plan counts = %d/%d, want 0/0", done, total)
	}
	for status, want := range map[memory.GoalStatus]string{
		memory.GoalActive:  "In progress",
		memory.GoalPaused:  "Paused",
		memory.GoalDone:    "Done",
		memory.GoalDropped: "Dropped",
	} {
		if got := goalStatusLabel(status); got != want {
			t.Fatalf("status %q label = %q, want %q", status, got, want)
		}
	}

	now := time.Unix(1_700_000_000, 0)
	goals := []memory.Goal{
		{ID: "g3", Status: memory.GoalDone, Updated: now},
		{ID: "g1", Status: memory.GoalActive, Updated: now.Add(-time.Hour)},
		{ID: "g2", Status: memory.GoalActive, Updated: now},
		{ID: "g4", Status: memory.GoalPaused, Updated: now},
	}
	core.SortBotGoals(goals)
	var ids []string
	for _, goal := range goals {
		ids = append(ids, goal.ID)
	}
	if got := strings.Join(ids, ","); got != "g2,g1,g4,g3" {
		t.Fatalf("goal order = %q, want active newest first, then paused, then done", got)
	}
	if got := botGoalAge(now.Add(-2*time.Hour), now); got != "2h" {
		t.Fatalf("goal age = %q, want 2h", got)
	}
}

// TestBotGoalLoadReadsProjectGoals covers the one file read the Goals view
// does: every goal with its status, plan and progress, not only active ones.
func TestBotGoalLoadReadsProjectGoals(t *testing.T) {
	settingsFile(t)
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", Title: "Ship bot v1", Status: memory.GoalActive,
		Source:   "chat/abc turn 3",
		Plan:     []memory.PlanStep{{Text: "看板"}, {Text: "Goals", Done: true}},
		Progress: []memory.Progress{{Conclusion: "看板已上线"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", Title: "Old goal", Status: memory.GoalDone,
		Source: "chat/def turn 1",
	}); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.loadBotGoals("p1", "p1")
	if a.botSurface.goalsErr != "" || !a.botSurface.goalsLoaded {
		t.Fatalf("goals load failed: %q loaded=%v", a.botSurface.goalsErr, a.botSurface.goalsLoaded)
	}
	if len(a.botSurface.goals) != 2 {
		t.Fatalf("goals = %d, want 2", len(a.botSurface.goals))
	}
	if a.botSurface.goals[0].Title != "Ship bot v1" {
		t.Fatalf("active goal is not first: %+v", a.botSurface.goals)
	}
	if done, total := goalPlanCounts(a.botSurface.goals[0].Plan); done != 1 || total != 2 {
		t.Fatalf("loaded plan counts = %d/%d, want 1/2", done, total)
	}
}

// TestBotGoalsViewShowsPlanProgressAndLinks pins the Goals surface itself:
// title, status, plan (done and open), latest progress and the linked chat as
// a jump back to the conversation.
func TestBotGoalsViewShowsPlanProgressAndLinks(t *testing.T) {
	a, tt, _, _, waiting, _ := botSurfaceFixture(t)
	a.botSurface = botSurfaceState{
		goalsOpen:      true,
		goalsProjectID: "p1",
		goalsLoaded:    true,
		goals: []memory.Goal{{
			ID: "g-1", ProjectID: "p1", Title: "Ship bot v1", Status: memory.GoalActive,
			Plan: []memory.PlanStep{{Text: "项目看板"}, {Text: "Goals 视图", Done: true}},
			Progress: []memory.Progress{
				{At: time.Now(), Conclusion: "看板已上线"},
				{At: time.Now(), Conclusion: "Goals 视图已加上"},
			},
			Chats:   []string{waiting.meta.ID},
			Updated: time.Now(),
		}},
	}
	tt.Frame()
	for _, label := range []string{
		"goal title g-1 Ship bot v1",
		"goal status g-1 In progress",
		"goal plan progress g-1 1/2",
		"goal progress g-1 Goals 视图已加上",
		"goal progress count g-1 2",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("goals view is missing %q: %q", label, tt.Texts())
		}
	}
	for _, text := range []string{"项目看板", "Goals 视图"} {
		if !tt.HasText(text) {
			t.Fatalf("goals view is missing plan step %q: %q", text, tt.Texts())
		}
	}
	if _, ok := tt.Find("goal chat g-1 " + waiting.meta.ID); !ok {
		t.Fatalf("linked chat is not drawn: %q", tt.Texts())
	}
	if err := tt.Click("goal chat g-1 " + waiting.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != waiting.meta.ID || a.botSurface.goalsOpen {
		t.Fatalf("linked chat did not open: active=%q goalsOpen=%v",
			a.activeChatID, a.botSurface.goalsOpen)
	}
}

// botEntryLabel is the accessible name of one Bots row: the bot chat id (or
// the bot key before its chat exists) and the name the row shows.
func botEntryLabel(entryID, name string) string {
	return "bot entry " + entryID + " " + name
}

func TestBotRowsOpenTheirOwnChatAndHeader(t *testing.T) {
	f := newBotIsolationFixture(t)
	f.app.activeChatID = f.primary.meta.ID
	f.app.loadActiveMirror(f.primary)
	tt := ui.NewTester(f.app.View, float32(1200), float32(800))
	tt.Frame()

	if err := tt.Click("bot row Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.app.activeChatID != f.primary.meta.ID {
		t.Fatalf("the row opened %q, want %q", f.app.activeChatID, f.primary.meta.ID)
	}
	if _, ok := tt.Find("bot header name Bot"); !ok {
		t.Fatalf("primary header does not name its bot: %q", tt.Texts())
	}

	openBotFromCard(t, tt, "Bot 2")
	if f.app.activeChatID != f.second.meta.ID {
		t.Fatalf("the second row opened %q, want %q", f.app.activeChatID, f.second.meta.ID)
	}
	if _, ok := tt.Find("bot header name Bot 2"); !ok {
		t.Fatalf("second header does not name its bot: %q", tt.Texts())
	}
}

func TestBotPageBoardFollowsTheOpenBot(t *testing.T) {
	f := newBotIsolationFixture(t)
	tt := ui.NewTester(f.app.View, float32(1200), float32(800))

	openBotFromCard(t, tt, "Bot 2")
	if _, ok := tt.Find("board row " + f.secondWork.meta.ID); !ok {
		t.Fatalf("second bot's board is missing its work chat: %q", tt.Texts())
	}
	if _, ok := tt.Find("board row " + f.primaryWork.meta.ID); ok {
		t.Fatalf("second bot's board shows the primary's work chat: %q", tt.Texts())
	}

	openBotFromCard(t, tt, "Bot")
	if _, ok := tt.Find("board row " + f.primaryWork.meta.ID); !ok {
		t.Fatalf("primary board is missing its work chat: %q", tt.Texts())
	}
	if _, ok := tt.Find("board row " + f.secondWork.meta.ID); ok {
		t.Fatalf("primary board shows the second bot's work chat: %q", tt.Texts())
	}
}
