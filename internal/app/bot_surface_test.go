package app

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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
	running.meta.Updated = 4_000
	running.orchWorking = true
	waiting := newChatState("跑测试", "p1")
	waiting.meta.Role = ChatRoleWork
	waiting.meta.Updated = 3_000
	done := newChatState("部署", "p1")
	done.meta.Role = ChatRoleWork
	done.meta.Updated = 2_000
	done.items = []ChatItem{{ID: "u-done", Kind: ChatUser, Text: "deploy it"}}
	a.chats = []*chatState{bot, running, waiting, done}
	a.activeChatID = bot.meta.ID
	a.loadActiveMirror(bot)
	a.selectedProjectID = "p1"
	a.runs = []Run{{
		ID: "run-wait", ChatID: waiting.meta.ID, Terminal: "t1", Name: "tests",
		State: "live", Status: "blocked", StatusKind: "permission", CreatedMS: 3_000,
	}}
	tt := ui.NewTester(a.View, 1200, 800)
	return a, tt, bot, running, waiting, done
}

// TestBotBoardShowsFourGroupsInOrderAndJumps pins the board: the four groups in
// the design's order, one row whose three columns share the row, and a click
// that opens the row's chat.
func TestBotBoardShowsFourGroupsInOrderAndJumps(t *testing.T) {
	a, tt, _, _, waiting, _ := botSurfaceFixture(t)

	if scroll, ok := tt.Find("bot board scroll"); !ok || scroll.H <= 0 || scroll.H > botBoardScrollMax {
		t.Fatalf("board scroll does not hug its groups: %+v, ok=%v", scroll, ok)
	}
	lastY := float32(-1)
	for _, key := range []string{BoardGroupRunning, BoardGroupWaiting, BoardGroupDone, BoardGroupAnomaly} {
		group, ok := tt.Find("board group " + key)
		if !ok {
			t.Fatalf("board group %s missing: %q", key, tt.Texts())
		}
		if group.Y <= lastY {
			t.Fatalf("board group %s is not below the previous group: %+v", key, group)
		}
		lastY = group.Y
	}

	title, ok := tt.Find("board title " + waiting.meta.ID + " " + waiting.meta.Title)
	if !ok {
		t.Fatalf("board title column missing: %q", tt.Texts())
	}
	status, ok := tt.Find("board status " + waiting.meta.ID + " 等你批准")
	if !ok {
		t.Fatalf("board status column missing: %q", tt.Texts())
	}
	activityLabel := botBoardActivityLabel(3_000, time.Now())
	activity, ok := tt.Find("board activity " + waiting.meta.ID + " " + activityLabel)
	if !ok {
		t.Fatalf("board activity column missing: %q", tt.Texts())
	}
	if title.X >= status.X || status.X+status.W > activity.X+1 {
		t.Fatalf("board columns are not title/status/activity: title=%+v status=%+v activity=%+v",
			title, status, activity)
	}

	if err := tt.Click("board row " + waiting.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != waiting.meta.ID {
		t.Fatalf("clicking a board row opened %q, want %q", a.activeChatID, waiting.meta.ID)
	}
	if _, ok := tt.Find("board group " + BoardGroupRunning); ok {
		t.Fatal("the board is still drawn outside the bot chat")
	}
}

// TestSidebarPinsBotEntryAboveWorkChats pins the project bot's place: its own
// Bot area with a caption at the top of its group, above the work chats and
// not repeated as a normal chat row.
func TestSidebarPinsBotEntryAboveWorkChats(t *testing.T) {
	a, tt, bot, running, _, _ := botSurfaceFixture(t)
	a.loadActiveMirror(running)
	a.activeChatID = running.meta.ID
	tt.Frame()

	section := requireSidebarRect(t, tt, "bot section p1")
	entry := requireSidebarRect(t, tt, "bot entry "+bot.meta.ID)
	work := requireSidebarRect(t, tt, "chat row "+running.meta.Title)
	if section.Y+section.H > entry.Y+1 {
		t.Fatalf("bot section %+v is not above its entry %+v", section, entry)
	}
	if entry.Y+entry.H > work.Y+1 {
		t.Fatalf("bot entry %+v is not above work chat %+v", entry, work)
	}
	label, ok := tt.Find("bot section label p1")
	if !ok || !tt.HasText("Bot") {
		t.Fatalf("the Bot area has no caption: %q", tt.Texts())
	}
	if label.Y < section.Y || label.Y+label.H > section.Y+section.H {
		t.Fatalf("the Bot caption %+v is outside its section row %+v", label, section)
	}
	if _, ok := tt.Find("bot entry name " + bot.meta.ID + " Bot"); !ok {
		t.Fatalf("the bot entry does not show the record's name: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot entry icon " + bot.meta.ID); !ok {
		t.Fatal("the pinned bot entry has no bot glyph")
	}
	if _, ok := tt.Find("chat row " + bot.meta.Title); ok {
		t.Fatal("the bot chat is also drawn as a work chat row")
	}
	if _, ok := tt.Find("chat status " + bot.meta.ID); ok {
		t.Fatal("the pinned bot entry is drawn like a work chat with a worker slot")
	}
}

// TestBotEntryNamePrefersRecordThenChat pins the Bot area's name rule: the
// record names the bot, the chat title is the fallback, the default is last.
func TestBotEntryNamePrefersRecordThenChat(t *testing.T) {
	chat := newChatState("chat title", "p1")
	record := Project{ID: "p1", Bot: &Bot{ProjectID: "p1", Name: "Relay"}}
	if got := botEntryName(record, chat); got != "Relay" {
		t.Fatalf("record name = %q, want Relay", got)
	}
	nameless := Project{ID: "p1", Bot: &Bot{ProjectID: "p1", Name: "  "}}
	if got := botEntryName(nameless, chat); got != "chat title" {
		t.Fatalf("chat title fallback = %q, want chat title", got)
	}
	if got := botEntryName(Project{ID: "p1"}, nil); got != BotDefaultName {
		t.Fatalf("default name = %q, want %q", got, BotDefaultName)
	}
}

// TestSidebarChatRowsCarryStatusSubtitle pins the second sidebar surface: each
// work chat row shows the same deterministic status the board shows.
func TestSidebarChatRowsCarryStatusSubtitle(t *testing.T) {
	_, tt, _, running, waiting, done := botSurfaceFixture(t)

	for _, sample := range []struct {
		chat   *chatState
		status string
	}{
		{running, "进行中"},
		{waiting, "等你批准"},
		{done, "完成"},
	} {
		label := "chat subtitle " + sample.chat.meta.ID + " " + sample.status
		subtitle, ok := tt.Find(label)
		if !ok {
			t.Fatalf("chat %q has no status subtitle %q: %q",
				sample.chat.meta.Title, sample.status, tt.Texts())
		}
		row := requireSidebarRect(t, tt, "chat row "+sample.chat.meta.Title)
		if subtitle.Y < row.Y || subtitle.Y+subtitle.H > row.Y+row.H {
			t.Fatalf("chat %q subtitle %+v is clipped by its row %+v",
				sample.chat.meta.Title, subtitle, row)
		}
	}
}

// TestBotBoardHelpers pins the pure parts of the board layout: the prominent
// group, the three columns' formatters, and the per-group counts.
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
	row := BoardRow{ChatID: "c1", Title: "修登录", Status: "进行中",
		LastActivity: now.Add(-2 * time.Hour).UnixMilli()}
	tip := botBoardRowTip(row, now)
	for _, want := range []string{"修登录", "进行中", "最近活动", "点击打开会话"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("row tip %q is missing %q", tip, want)
		}
	}

	board := BuildBoard("p1", boardTestChats(), boardTestRuns())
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
		memory.GoalActive:  "进行中",
		memory.GoalPaused:  "暂停",
		memory.GoalDone:    "完成",
		memory.GoalDropped: "放弃",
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
	sortBotGoals(goals)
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
	a.loadBotGoals("p1")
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
		"goal status g-1 进行中",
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
