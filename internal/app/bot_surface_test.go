package app

import (
	"math"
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
// that opens the row's chat. The board is now the bot page's left pane, so it
// must sit beside the conversation rather than above it.
func TestBotBoardShowsFourGroupsInOrderAndJumps(t *testing.T) {
	a, tt, _, _, waiting, _ := botSurfaceFixture(t)

	board, ok := tt.Find("bot board")
	if !ok {
		t.Fatalf("board pane missing: %q", tt.Texts())
	}
	if board.W < botBoardPaneWidth-1 || board.W > botBoardPaneWidth+1 {
		t.Fatalf("board pane width = %.1f, want %.1f", board.W, botBoardPaneWidth)
	}
	conversation, ok := tt.Find("bot conversation")
	if !ok {
		t.Fatalf("bot conversation column missing: %q", tt.Texts())
	}
	if board.X+board.W > conversation.X+1 {
		t.Fatalf("board pane %+v is not left of the conversation %+v", board, conversation)
	}
	if d := board.H - conversation.H; d > 1 || d < -1 {
		t.Fatalf("board pane height %.1f and conversation height %.1f do not fill the row together",
			board.H, conversation.H)
	}
	if scroll, ok := tt.Find("bot board scroll"); !ok || scroll.H <= 0 {
		t.Fatalf("board scroll does not fill the pane: %+v, ok=%v", scroll, ok)
	}
	if thread, ok := tt.Find("chat thread"); !ok || thread.X < conversation.X {
		t.Fatalf("chat thread %+v is not inside the conversation column %+v", thread, conversation)
	}
	if _, ok := tt.Find("composer"); !ok {
		t.Fatalf("bot page lost the composer: %q", tt.Texts())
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

// TestBotPageHeaderNamesTheBotAndOpensItsPages pins the bot page's header: the
// bot's own glyph and name replace the plain chat title, the host chip names
// both the machine and the project, and the two quiet pills open Goals and
// Memory. The memory page swaps the header for a back control.
func TestBotPageHeaderNamesTheBotAndOpensItsPages(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)

	if _, ok := tt.Find("bot header name Bot"); !ok {
		t.Fatalf("bot header does not name the bot: %q", tt.Texts())
	}
	if !tt.HasText("本机 · jijm") {
		t.Fatalf("bot header is missing the host chip: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat header tabs"); ok {
		t.Fatal("the bot page still draws the plain chat tabs")
	}
	if err := tt.Click("open goals"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.botSurface.goalsOpen {
		t.Fatal("the 目标 pill did not open the Goals dialog")
	}
	a.botSurface.goalsOpen = false
	tt.Frame()

	if err := tt.Click("open memory"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.botSurface.memoryOpen || a.botSurface.memoryProjectID != "p1" {
		t.Fatalf("the 记忆 pill did not open the memory page: %+v", a.botSurface)
	}
	if _, ok := tt.Find("bot header name Bot"); ok {
		t.Fatal("the memory page still shows the bot chat title")
	}
	if _, ok := tt.Find("memory back"); !ok {
		t.Fatalf("the memory page has no back control: %q", tt.Texts())
	}
	if !tt.HasText("记忆") || !tt.HasText("jijm") || !tt.HasText("本机 · jijm") {
		t.Fatalf("the memory header is incomplete: %q", tt.Texts())
	}
	if _, ok := tt.Find("memory readonly"); !ok {
		t.Fatalf("the memory page has no read-only line: %q", tt.Texts())
	}

	if err := tt.Click("memory back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.botSurface.memoryOpen {
		t.Fatal("the back control did not close the memory page")
	}
	if _, ok := tt.Find("bot header name Bot"); !ok {
		t.Fatal("closing memory did not restore the bot header")
	}

	// Escape closes the page too, for as long as it is drawn.
	if err := tt.Click("open memory"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.botSurface.memoryOpen {
		t.Fatal("Escape did not close the memory page")
	}
	if a.activeChatID != bot.meta.ID {
		t.Fatalf("Escape switched chats: active=%q", a.activeChatID)
	}
}

// TestBotConversationRendersChatBubbles pins the bot page's Telegram-style
// transcript: incoming bubbles on the left, the person's turns on the right,
// one avatar per incoming run, sender rhythm between them, machine output
// centered in its own capsule, and timestamps inside the bubbles.
func TestBotConversationRendersChatBubbles(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	now := time.Now()
	bot.items = []ChatItem{
		{ID: "bot-in-1", Kind: ChatAssistant, Text: "第一句", Time: now.Add(-9 * time.Minute)},
		{ID: "bot-in-2", Kind: ChatAssistant, Text: "第二句", Time: now.Add(-8 * time.Minute)},
		{ID: "bot-user-1", Kind: ChatUser, Text: "收到", Time: now.Add(-7 * time.Minute)},
		{
			ID: "bot-tool-1", Kind: ChatTool, ToolName: "Bash",
			ToolDetail: "go test ./...", ToolDone: true, ToolOK: true,
			Time: now.Add(-6 * time.Minute),
		},
		{ID: "bot-in-3", Kind: ChatAssistant, Text: "好了", Time: now.Add(-5 * time.Minute)},
	}
	bot.touchItems()
	a.loadActiveMirror(bot)
	tt.Frame()

	conversation := requireSidebarRect(t, tt, "bot conversation")
	in1 := requireSidebarRect(t, tt, "bot bubble incoming bot-in-1")
	in2 := requireSidebarRect(t, tt, "bot bubble incoming bot-in-2")
	out := requireSidebarRect(t, tt, "bot bubble outgoing bot-user-1")
	system := requireSidebarRect(t, tt, "bot system row bot-tool-1")

	for _, sample := range []struct {
		name string
		rect ui.Rect
	}{
		{"first incoming", in1},
		{"grouped incoming", in2},
		{"outgoing", out},
	} {
		if sample.rect.W > conversation.W*botBubbleMaxFraction+1 {
			t.Fatalf("%s bubble %+v is wider than %.0f%% of the conversation %+v",
				sample.name, sample.rect, botBubbleMaxFraction*100, conversation)
		}
	}
	if in1.X < conversation.X || in2.X < conversation.X ||
		out.X+out.W > conversation.X+conversation.W+1 {
		t.Fatalf("bubbles leave the conversation column: in1=%+v in2=%+v out=%+v column=%+v",
			in1, in2, out, conversation)
	}
	if centerX(in1) >= centerX(out) {
		t.Fatalf("incoming bubble %+v is not left of outgoing bubble %+v", in1, out)
	}
	if in2.X != in1.X {
		t.Fatalf("grouped incoming bubbles do not align: %+v and %+v", in1, in2)
	}
	if _, ok := tt.Find("bot avatar bot-in-1"); !ok {
		t.Fatalf("the first incoming bubble has no avatar: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot avatar bot-in-2"); ok {
		t.Fatal("a grouped incoming bubble repeats the avatar")
	}
	if gap := in2.Y - (in1.Y + in1.H); gap < botBubbleGroupGap-1 || gap > botBubbleGroupGap+1 {
		t.Fatalf("same-sender gap = %.1f, want %.1f", gap, botBubbleGroupGap)
	}
	if gap := out.Y - (in2.Y + in2.H); gap < botBubbleSenderGap-1 || gap > botBubbleSenderGap+1 {
		t.Fatalf("sender gap = %.1f, want %.1f", gap, botBubbleSenderGap)
	}
	if _, ok := tt.Find("bot time bot-in-1"); !ok {
		t.Fatalf("the incoming bubble has no timestamp: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot time bot-user-1"); !ok {
		t.Fatalf("the outgoing bubble has no timestamp: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot day capsule"); !ok {
		t.Fatalf("the transcript has no day capsule: %q", tt.Texts())
	}

	if system.W > conversation.W*botSystemMaxFrac+1 {
		t.Fatalf("system row %+v is wider than %.0f%% of the conversation %+v",
			system, botSystemMaxFrac*100, conversation)
	}
	if math.Abs(float64(centerX(system)-centerX(conversation))) > 1 {
		t.Fatalf("system row %+v is not centered in the conversation %+v", system, conversation)
	}

	for _, label := range []string{"bot composer attach", "bot composer send", "bot composer capability"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("the bot composer is missing %q: %q", label, tt.Texts())
		}
	}
	send := requireSidebarRect(t, tt, "bot composer send")
	if math.Abs(float64(send.W-botComposerButton)) > 1 || math.Abs(float64(send.H-botComposerButton)) > 1 {
		t.Fatalf("send button %+v is not the %.0f DIP circle", send, botComposerButton)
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

// TestBotBoardJumpLeavesTheBotPage pins the board pane's click target on the
// bot page: a row opens its chat, and the memory page that was open closes
// with the page it belonged to.
func TestBotBoardJumpLeavesTheBotPage(t *testing.T) {
	a, tt, _, _, waiting, _ := botSurfaceFixture(t)
	a.openBotMemory("p1")
	tt.Frame()

	if err := tt.Click("board row " + waiting.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != waiting.meta.ID {
		t.Fatalf("board row opened %q, want %q", a.activeChatID, waiting.meta.ID)
	}
	if a.botSurface.memoryOpen {
		t.Fatal("the memory page stayed open after leaving the bot chat")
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
