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
	running.meta.BotID = "p1"
	running.meta.Updated = 4_000
	running.orchWorking = true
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
	// Most cases below exercise the floating card; the launch default and
	// the docked shape are pinned by their own assertions.
	a.inspector.docked = false
	a.selectedProjectID = "p1"
	a.runs = []Run{{
		ID: "run-wait", ChatID: waiting.meta.ID, Terminal: "t1", Name: "tests",
		State: "live", Status: "blocked", StatusKind: "permission", CreatedMS: 3_000,
	}}
	tt := ui.NewTester(a.View, 1200, 800)
	return a, tt, bot, running, waiting, done
}

// TestBotBoardShowsFourGroupsInOrderAndJumps pins the board inside the
// floating card: the bot page opens on it, the four groups follow the
// design's order with one row whose columns share the line, and a click opens
// the row's chat. The old left-hand board column is gone, so the conversation
// takes the page's full width.
func TestBotBoardShowsFourGroupsInOrderAndJumps(t *testing.T) {
	a, tt, _, _, waiting, _ := botSurfaceFixture(t)

	card, ok := tt.Find("tool card")
	if !ok {
		t.Fatalf("floating card missing: %q", tt.Texts())
	}
	if card.W < toolCardWidth-0.5 || card.W > toolCardWidth+0.5 {
		t.Fatalf("card width = %.1f, want %.1f", card.W, toolCardWidth)
	}
	if _, ok := tt.Find("bot page"); ok {
		t.Fatalf("the bot page still draws its old page split: %q", tt.Texts())
	}
	if a.inspector.tab != inspectorBoard || !a.git.open {
		t.Fatalf("entering the bot chat did not open its board: open=%v tab=%v", a.git.open, a.inspector.tab)
	}
	board, ok := tt.Find("bot board card")
	if !ok {
		t.Fatalf("board card missing: %q", tt.Texts())
	}
	if board.W < toolCardContentWidth-2 || board.W > toolCardContentWidth+2 {
		t.Fatalf("board card width = %.1f, want about %.1f", board.W, toolCardContentWidth)
	}
	conversation, ok := tt.Find("bot conversation")
	if !ok {
		t.Fatalf("bot conversation column missing: %q", tt.Texts())
	}
	chat, _ := tt.Find("chat pane")
	if math.Abs(float64(conversation.W-chat.W)) > 1 {
		t.Fatalf("conversation %+v does not take the chat pane's width %+v", conversation, chat)
	}
	if scroll, ok := tt.Find("bot board scroll"); !ok || scroll.H <= 0 {
		t.Fatalf("board scroll does not fill the card: %+v, ok=%v", scroll, ok)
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
	if foot, ok := tt.Find("bot board foot"); !ok || foot.Y < lastY {
		t.Fatalf("board summary line missing or above the groups: %+v, ok=%v", foot, ok)
	}
	boardData := a.botProjectBoard("p1", "p1")
	summary := strconv.Itoa(len(boardData.Rows())) + " 项"
	if !tt.HasText(summary) {
		t.Fatalf("the board summary does not count its rows (%q): %q", summary, tt.Texts())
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
	if status.W > botBoardStatusWidth+0.5 || activity.W > botBoardActivityWidth+0.5 {
		t.Fatalf("board columns overflow their widths: status=%+v activity=%+v", status, activity)
	}

	if err := tt.Click("board row " + waiting.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != waiting.meta.ID {
		t.Fatalf("clicking a board row opened %q, want %q", a.activeChatID, waiting.meta.ID)
	}
	// The work chat has no board, and the card does not follow the bot's.
	if _, ok := tt.Find("board group " + BoardGroupRunning); ok {
		t.Fatal("the board followed a chat that has none")
	}
	if a.git.open {
		t.Fatal("the card stayed open on a work chat without remembering it")
	}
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
	if !a.git.open || !a.inspector.docked || a.inspector.tab != inspectorBoard {
		t.Fatalf("restored bot chat did not open its docked board: open=%v docked=%v tab=%v",
			a.git.open, a.inspector.docked, a.inspector.tab)
	}

	other := New("")
	other.restoreChatID = "bbbb0001"
	other.applyLoadedChats([]Chat{{ID: "bbbb0001", Title: "work", Role: ChatRoleWork}}, 1)
	if other.active() == nil || other.active().meta.ID != "bbbb0001" {
		t.Fatalf("the restored work chat is not active: %+v", other.active())
	}
	if other.git.open {
		t.Fatalf("a restored ordinary chat opened the card: tab=%v", other.inspector.tab)
	}
}

// TestBotBoardSurvivesThreeInspectorStates pins the board in all three rail
// states: the folded rail, the rail beside the docked column, and the
// floating card. The same tab, rows and summary survive every switch.
func TestBotBoardSurvivesThreeInspectorStates(t *testing.T) {
	a, tt, _, _, waiting, _ := botSurfaceFixture(t)
	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("the floating card lost the board: %q", tt.Texts())
	}

	// State 3: fold the card by clicking its shown board icon. The whole
	// rail stays, the board content goes, and the board icon can reopen it.
	if err := tt.Click("rail board"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.open {
		t.Fatal("clicking the shown board did not fold the panel")
	}
	if rail, ok := tt.Find("tool rail"); !ok || rail.W != toolRailWidth {
		t.Fatalf("state 3 rail = %+v", rail)
	}
	if _, ok := tt.Find("board row " + waiting.meta.ID); ok {
		t.Fatalf("state 3 still draws board rows: %q", tt.Texts())
	}
	if _, ok := tt.Find("rail board"); !ok {
		t.Fatalf("state 3 rail lost the board icon: %q", tt.Texts())
	}

	// Opening again uses the remembered floating shape.
	if err := tt.Click("rail board"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open || a.inspector.docked || a.inspector.tab != inspectorBoard {
		t.Fatalf("reopening = open %v docked %v tab %v", a.git.open, a.inspector.docked, a.inspector.tab)
	}
	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("the floating board did not return: %q", tt.Texts())
	}

	// State 2: the rail's shape button docks the column while keeping the
	// board open.
	if err := tt.Click("rail dock"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.inspector.docked || !a.git.open || a.inspector.tab != inspectorBoard {
		t.Fatalf("docking lost the board: docked=%v open=%v tab=%v", a.inspector.docked, a.git.open, a.inspector.tab)
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("state 2 still drew the floating card: %q", tt.Texts())
	}
	if _, ok := tt.Find("board tab"); !ok {
		t.Fatalf("the docked tool row has no board tab: %q", tt.Texts())
	}
	if _, ok := tt.Find("board row " + waiting.meta.ID); !ok {
		t.Fatalf("the docked board lost its rows: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot board foot"); !ok {
		t.Fatalf("the docked board lost its summary: %q", tt.Texts())
	}

	// The docked tool row selects the board like any other tab.
	if err := tt.Click("git tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.tab != inspectorGit {
		t.Fatalf("git tab selected %v", a.inspector.tab)
	}
	if err := tt.Click("board tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.tab != inspectorBoard {
		t.Fatalf("board tab selected %v", a.inspector.tab)
	}
	if _, ok := tt.Find("board row " + waiting.meta.ID); !ok {
		t.Fatalf("board tab did not restore the rows: %q", tt.Texts())
	}

	// Back to state 1 from the rail.
	if err := tt.Click("rail float"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.docked || !a.git.open || a.inspector.tab != inspectorBoard {
		t.Fatalf("floating lost the board: docked=%v open=%v tab=%v", a.inspector.docked, a.git.open, a.inspector.tab)
	}
	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("the floating board did not return: %q", tt.Texts())
	}
}

// TestBotPageHeaderNamesTheBotAndOpensItsPages pins the bot page's header: the
// bot's own glyph and name replace the plain chat title, the host chip names
// both the machine and the project, and the two square icon buttons open Goals
// and Memory. The memory page swaps the header for a back control.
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
	// Goals and Memory are icon targets now, not word pills: each opens from
	// a 28x28 square, and the header no longer spells either action out.
	for _, label := range []string{"open goals", "open memory"} {
		el, ok := tt.Find(label)
		if !ok {
			t.Fatalf("the bot header is missing the %s icon button: %q", label, tt.Texts())
		}
		if el.W < 27.5 || el.W > 28.5 || el.H < 27.5 || el.H > 28.5 {
			t.Fatalf("the %s button is %.1fx%.1f, want 28x28", label, el.W, el.H)
		}
	}
	if tt.HasText("目标") || tt.HasText("记忆") {
		t.Fatalf("the bot header still draws its actions as words: %q", tt.Texts())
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
	composer, _ := tt.Find("composer")
	if math.Abs(float64(centerX(system)-centerX(composer))) > 1 {
		t.Fatalf("system row %+v is not centered on the message column %+v", system, composer)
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

// TestBotOutgoingRunMarksOnlyItsFirstBubble pins the person's own avatar: the
// first bubble of a run of outgoing messages carries the 24 DIP circle on its
// right, and a following bubble keeps an empty slot of the same width so both
// bubbles end on the same edge.
func TestBotOutgoingRunMarksOnlyItsFirstBubble(t *testing.T) {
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

	conversation := requireSidebarRect(t, tt, "bot conversation")
	first := requireSidebarRect(t, tt, "bot bubble outgoing bot-user-1")
	second := requireSidebarRect(t, tt, "bot bubble outgoing bot-user-2")
	next := requireSidebarRect(t, tt, "bot bubble outgoing bot-user-3")

	avatar, ok := tt.Find(botUserFullName)
	if !ok {
		t.Fatalf("the first outgoing bubble has no avatar: %q", tt.Texts())
	}
	if math.Abs(float64(avatar.W-botAvatarSize)) > 0.5 || math.Abs(float64(avatar.H-botAvatarSize)) > 0.5 {
		t.Fatalf("user avatar %+v is not the %.0f DIP circle", avatar, botAvatarSize)
	}
	if avatar.X+avatar.W > conversation.X+conversation.W+1 {
		t.Fatalf("user avatar %+v leaves the conversation %+v", avatar, conversation)
	}
	if math.Abs(float64(avatar.Y-first.Y)) > 0.5 {
		t.Fatalf("user avatar %+v is not aligned with the bubble top %+v", avatar, first)
	}
	if gap := avatar.X - (first.X + first.W); math.Abs(float64(gap-8)) > 0.5 {
		t.Fatalf("bubble/avatar gap = %.1f, want 8", gap)
	}
	if first.X+first.W != second.X+second.W || first.X+first.W != next.X+next.W {
		t.Fatalf("outgoing bubbles do not share the avatar edge: %+v %+v %+v", first, second, next)
	}
	if _, ok := tt.Find("a115"); !ok {
		t.Fatalf("the user avatar is missing its short mark: %q", tt.Texts())
	}
	// The tool row closes the first run, so user-3 opens a new run and gets
	// its own avatar; user-2 keeps only the slot.
	avatars := 0
	for _, node := range tt.AccessAll() {
		if node.Name == botUserFullName {
			avatars++
		}
	}
	if avatars != 2 {
		t.Fatalf("accessible user avatars = %d, want 2 (the first of each run)", avatars)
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
	a.openBotMemory("p1", "p1")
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

// TestSidebarBotsSectionListsProjectBots pins the bot's new place: a
// top-level Bots section above 项目, one row per loaded project's bot, with
// the project and the bot's deterministic status in the row's subtitle. The
// project group no longer carries a Bot caption or a second bot row.
func TestSidebarBotsSectionListsProjectBots(t *testing.T) {
	a, tt, bot, running, _, _ := botSurfaceFixture(t)
	a.loadActiveMirror(running)
	a.activeChatID = running.meta.ID
	tt.Frame()

	header := requireSidebarRect(t, tt, "bots section row")
	entry := requireSidebarRect(t, tt, botEntryLabel(bot.meta.ID, "Bot"))
	projects := requireSidebarRect(t, tt, "project section row")
	work := requireSidebarRect(t, tt, "chat row "+running.meta.Title)
	if !tt.HasText("BOTS") {
		t.Fatalf("the Bots section has no label: %q", tt.Texts())
	}
	if header.H != sidebarSectionHeight {
		t.Fatalf("Bots header height = %.1f, want %.0f", header.H, sidebarSectionHeight)
	}
	if entry.Y < header.Y+header.H-1 || entry.Y+entry.H > projects.Y+1 {
		t.Fatalf("bot entry %+v is not between the Bots header %+v and 项目 %+v",
			entry, header, projects)
	}
	if work.Y <= entry.Y {
		t.Fatalf("work chat %+v is not below the Bots section entry %+v", work, entry)
	}
	// The total moved from the section caption into the segmented control.
	if !tt.HasText("Bots 1") {
		t.Fatalf("the Bots total is not in the segmented control: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot entry name " + bot.meta.ID + " Bot"); !ok {
		t.Fatalf("the bot entry does not show the record's name: %q", tt.Texts())
	}
	// The row's only glyph is its 6 DIP state dot; a second line would make
	// it a card, which the design keeps for the transcript, not the sidebar.
	if _, ok := tt.Find("bot entry dot " + bot.meta.ID); !ok {
		t.Fatal("the bot entry has no state dot")
	}
	if _, ok := tt.Find("bot entry subtitle " + bot.meta.ID + " jijm · 空闲"); ok {
		t.Fatal("the idle bot entry still prints a second line")
	}
	if _, ok := tt.Find("bot section p1"); ok {
		t.Fatal("the project group still draws its old Bot area")
	}
	if _, ok := tt.Find("bot section label p1"); ok {
		t.Fatal("the project group still draws its old Bot caption")
	}
	if _, ok := tt.Find("chat row " + bot.meta.Title); ok {
		t.Fatal("the bot chat is also drawn as a work chat row")
	}
	if _, ok := tt.Find("chat status " + bot.meta.ID); ok {
		t.Fatal("the Bots row is drawn like a work chat with a worker slot")
	}
}

// TestSidebarBotsListsEveryLoadedProject proves the section's coverage: a
// project whose bot chat is not loaded yet still gets a row, and the header
// count follows the rows.
func TestSidebarBotsListsEveryLoadedProject(t *testing.T) {
	a, tt, _, _, _, _ := botSurfaceFixture(t)
	p2bot := DefaultBot("p2", time.Unix(200, 0))
	a.projects = append(a.projects, Project{ID: "p2", Name: "docs", Path: "/code/docs",
		Bots: []Bot{p2bot}})
	tt.Frame()

	label := botEntryLabel(p2bot.Key(), p2bot.Name)
	if _, ok := tt.Find(label); !ok {
		t.Fatalf("a loaded project's bot without a chat has no Bots row: %q", tt.Texts())
	}
	// A bot row is one line: the bot names itself, and the project itself
	// lives in the row's tooltip. The click creates the missing chat.
	ux2HoverTip(t, tt, label, "项目：docs")
	if !tt.HasText("Bots 2") {
		t.Fatalf("the segmented control does not count both bots: %q", tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.active() == nil || a.active().meta.Role != ChatRoleBot ||
		a.active().meta.BotID != p2bot.Key() {
		t.Fatalf("clicking a bot without a chat did not create and open it: %+v", a.active())
	}
}

// TestSidebarBotsFilterClickAndNavOrder pins the section's interactions: the
// project name reaches its bot row, an unmatched filter empties the count,
// arrow navigation walks Bots before 项目 chats, and a click opens the bot.
func TestSidebarBotsFilterClickAndNavOrder(t *testing.T) {
	a, tt, bot, running, waiting, done := botSurfaceFixture(t)
	a.loadActiveMirror(running)
	a.activeChatID = running.meta.ID

	for _, query := range []string{"Bot", "jijm", "local", "/code/jijm"} {
		a.sidebarFilter = query
		tt.Frame()
		if _, ok := tt.Find(botEntryLabel(bot.meta.ID, "Bot")); !ok {
			t.Fatalf("filter %q hid its bot: %q", query, tt.Texts())
		}
		if !tt.HasText("Bots 1") {
			t.Fatalf("filter %q lost the Bots count: %q", query, tt.Texts())
		}
	}
	a.sidebarFilter = "Bot"
	tt.Frame()
	if tt.HasText("sidebar project jijm") {
		t.Fatalf("a bot-name match still shows the project group: %q", tt.Texts())
	}
	a.sidebarFilter = "jijm"
	tt.Frame()
	if !tt.HasText("sidebar project jijm") {
		t.Fatalf("the project-name filter hid the project group: %q", tt.Texts())
	}

	a.sidebarFilter = "no-such-bot"
	tt.Frame()
	if _, ok := tt.Find(botEntryLabel(bot.meta.ID, "Bot")); ok {
		t.Fatalf("the unmatched filter kept the bot row: %q", tt.Texts())
	}
	if !tt.HasText("Bots 0") {
		t.Fatalf("the segmented control does not count zero: %q", tt.Texts())
	}

	a.sidebarFilter = ""
	tt.Frame()
	want := []string{bot.meta.ID, running.meta.ID, waiting.meta.ID, done.meta.ID}
	nav := a.sidebarView().nav
	if len(nav) != len(want) {
		t.Fatalf("nav rows = %+v, want %v", nav, want)
	}
	for i := range want {
		if nav[i].chatID != want[i] {
			t.Fatalf("nav[%d] = %q, want %q (Bots first, then 项目 chats): %+v",
				i, nav[i].chatID, want[i], nav)
		}
	}

	if err := tt.Click(botEntryLabel(bot.meta.ID, "Bot")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != bot.meta.ID {
		t.Fatalf("the Bots row opened %q, want %q", a.activeChatID, bot.meta.ID)
	}
}

// TestSidebarBotsRowHighlightsItsActiveChat pins the active fill: the bot row
// sits flat on the sidebar's paper while its chat is elsewhere, and takes the
// selected step of paper once that chat is active.
func TestSidebarBotsRowHighlightsItsActiveChat(t *testing.T) {
	a, tt, bot, running, _, _ := botSurfaceFixture(t)
	a.loadActiveMirror(running)
	a.activeChatID = running.meta.ID
	tt.Frame()

	row := requireSidebarRect(t, tt, botEntryLabel(bot.meta.ID, "Bot"))
	rest := sidebarAppearance(lightAppearance).Background
	if px := sidebarPixel(tt, row); !sidebarSameColor(px, rest) {
		t.Fatalf("inactive Bots row fill = %v, want the sidebar paper %v", px, rest)
	}
	if err := tt.Click(botEntryLabel(bot.meta.ID, "Bot")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	row = requireSidebarRect(t, tt, botEntryLabel(bot.meta.ID, "Bot"))
	if px := sidebarPixel(tt, row); !sidebarSameColor(px, lightAppearance.SurfacePressed) {
		t.Fatalf("active Bots row fill = %v, want the selected paper %v", px, lightAppearance.SurfacePressed)
	}
}

// TestBotEntryNamePrefersRecordThenChat pins the Bots section's name rule:
// the record names the bot, the chat title is the fallback, the default is last.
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

// TestSidebarChatRowsStayOneLine pins the session row as the design draws
// it: one line — the title, and the age at the far edge — with the state on
// the leading dot and in the tooltip rather than a second line of prose.
func TestSidebarChatRowsStayOneLine(t *testing.T) {
	_, tt, _, running, waiting, done := botSurfaceFixture(t)

	for _, chat := range []*chatState{running, waiting, done} {
		row := requireSidebarRect(t, tt, "chat row "+chat.meta.Title)
		if row.H != sidebarRowHeight {
			t.Fatalf("chat %q row = %+v, want one %v DIP line",
				chat.meta.Title, row, sidebarRowHeight)
		}
		if subtitle, ok := tt.Find("chat subtitle " + chat.meta.ID); ok {
			t.Fatalf("chat %q still prints a second line: %+v", chat.meta.Title, subtitle)
		}
	}
	// The state is not lost: the running row spins, and a waiting one keeps
	// the attention dot the header and the board use.
	if _, ok := tt.Find("chat working " + running.meta.Title); !ok {
		t.Fatalf("the running row lost its state: %q", tt.Texts())
	}
	attention := false
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "chat needs answer ") ||
			strings.HasPrefix(text, "chat needs approval ") ||
			strings.HasPrefix(text, "chat blocked ") {
			attention = true
			break
		}
	}
	if !attention {
		t.Fatalf("the waiting row lost its attention dot: %q", tt.Texts())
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

// botEntryLabel is the accessible name of one Bots row: the bot chat id (or
// the bot key before its chat exists) and the name the row shows.
func botEntryLabel(entryID, name string) string {
	return "bot entry " + entryID + " " + name
}

// TestSidebarBotsShowsEveryBotOfAProject is the two-bot sidebar contract: one
// row per bot, distinct names and the same project subtitle, with the row
// value carrying the project and its state.
func TestSidebarBotsShowsEveryBotOfAProject(t *testing.T) {
	f := newBotIsolationFixture(t)
	tt := ui.NewTester(f.app.View, 1200, 800)

	primaryLabel := botEntryLabel(f.primary.meta.ID, "Bot")
	secondLabel := botEntryLabel(f.second.meta.ID, "Bot 2")
	for _, label := range []string{primaryLabel, secondLabel} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("two-bot fixture is missing %q: %q", label, tt.Texts())
		}
	}
	if !tt.HasText("Bots 2") {
		t.Fatalf("the segmented control does not count both bots: %q", tt.Texts())
	}
	ux2HoverTip(t, tt, "bots section row", "共 2 个 bot · 1 个项目")

	for _, sample := range []struct {
		label, name string
	}{
		{primaryLabel, "Bot"},
		{secondLabel, "Bot 2"},
	} {
		info, ok := tt.Access(sample.label)
		if !ok {
			t.Fatalf("row %q is not in the accessibility tree", sample.label)
		}
		if !strings.Contains(info.Value, "jijm") || !strings.Contains(info.Value, "空闲") {
			t.Fatalf("row %q value = %q, want the project and state", sample.label, info.Value)
		}
		if strings.Contains(info.Value, "Bot 2") && sample.name == "Bot" {
			t.Fatalf("the primary row carries another bot's value: %q", info.Value)
		}
	}
}

// TestBotRowsOpenTheirOwnChatAndHeader pins the per-bot click: each row opens
// its own bot chat and the page header names the bot that chat belongs to,
// never the project's first record.
func TestBotRowsOpenTheirOwnChatAndHeader(t *testing.T) {
	f := newBotIsolationFixture(t)
	tt := ui.NewTester(f.app.View, 1200, 800)

	if err := tt.Click(botEntryLabel(f.primary.meta.ID, "Bot")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.app.activeChatID != f.primary.meta.ID {
		t.Fatalf("primary row opened %q, want %q", f.app.activeChatID, f.primary.meta.ID)
	}
	if _, ok := tt.Find("bot header name Bot"); !ok {
		t.Fatalf("primary header does not name its bot: %q", tt.Texts())
	}

	if err := tt.Click(botEntryLabel(f.second.meta.ID, "Bot 2")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.app.activeChatID != f.second.meta.ID {
		t.Fatalf("second row opened %q, want %q", f.app.activeChatID, f.second.meta.ID)
	}
	if _, ok := tt.Find("bot header name Bot 2"); !ok {
		t.Fatalf("second header does not name its bot: %q", tt.Texts())
	}
}

// TestBotRowsCarryTheirOwnGoalAndMemoryScope pins the header icons on the
// second bot: Goals and Memory open the (project, bot) pair of the chat on
// screen, not the primary.
func TestBotRowsCarryTheirOwnGoalAndMemoryScope(t *testing.T) {
	f := newBotIsolationFixture(t)
	tt := ui.NewTester(f.app.View, 1200, 800)

	if err := tt.Click(botEntryLabel(f.second.meta.ID, "Bot 2")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("open goals"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.app.botSurface.goalsProjectID != "p1" || f.app.botSurface.goalsBotID != f.secondID {
		t.Fatalf("Goals opened %q/%q, want p1/%q",
			f.app.botSurface.goalsProjectID, f.app.botSurface.goalsBotID, f.secondID)
	}
	f.app.botSurface.goalsOpen = false
	tt.Frame()

	if err := tt.Click("open memory"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.app.botSurface.memoryProjectID != "p1" || f.app.botSurface.memoryBotID != f.secondID {
		t.Fatalf("Memory opened %q/%q, want p1/%q",
			f.app.botSurface.memoryProjectID, f.app.botSurface.memoryBotID, f.secondID)
	}
}

// TestBotPageBoardFollowsTheOpenBot pins the board as the open bot's board:
// the second bot's page shows only its work chat, and switching to the
// primary swaps the rows instead of merging them.
func TestBotPageBoardFollowsTheOpenBot(t *testing.T) {
	f := newBotIsolationFixture(t)
	tt := ui.NewTester(f.app.View, 1200, 800)

	if err := tt.Click(botEntryLabel(f.second.meta.ID, "Bot 2")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("board row " + f.secondWork.meta.ID); !ok {
		t.Fatalf("second bot's board is missing its work chat: %q", tt.Texts())
	}
	if _, ok := tt.Find("board row " + f.primaryWork.meta.ID); ok {
		t.Fatalf("second bot's board shows the primary's work chat: %q", tt.Texts())
	}

	if err := tt.Click(botEntryLabel(f.primary.meta.ID, "Bot")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("board row " + f.primaryWork.meta.ID); !ok {
		t.Fatalf("primary board is missing its work chat: %q", tt.Texts())
	}
	if _, ok := tt.Find("board row " + f.secondWork.meta.ID); ok {
		t.Fatalf("primary board shows the second bot's work chat: %q", tt.Texts())
	}
}

// TestBotSectionPlusCreatesABot pins the Bots header's create control: the
// button is tab reachable, names itself and its hint, creates in the selected
// project, and selects the new chat.
func TestBotSectionPlusCreatesABot(t *testing.T) {
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "PM"
	chats := []Chat{{ID: "bbbb0001", Title: "PM", ProjectID: "p1",
		Role: ChatRoleBot, BotID: primary.Key()}}
	f := newBotLifecycleFixture(t, []Bot{primary}, chats)
	a := f.app
	a.selectedProjectID = "p1"
	tt := ui.NewTester(a.View, 1200, 800)

	info, ok := tt.Access("新建 Bot")
	if !ok {
		t.Fatalf("the Bots header has no create button: %q", tt.Texts())
	}
	if !info.Focusable || !strings.Contains(info.Description, "在当前项目创建一个新 bot") {
		t.Fatalf("create button access = %+v", info)
	}
	if err := tt.Click("新建 Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	project, _ := a.projectByID("p1")
	bots := ProjectBots(project)
	if len(bots) != 2 || bots[1].Name != "Bot 2" {
		t.Fatalf("the + button did not create Bot 2: %+v", bots)
	}
	if a.active() == nil || a.active().meta.Role != ChatRoleBot ||
		a.active().meta.BotID != bots[1].Key() {
		t.Fatalf("the new bot's chat was not selected: %+v", a.active())
	}
}

// TestProjectMenuCreatesABot pins the second create entry: a project row's
// context menu creates in that project and selects the new chat.
func TestProjectMenuCreatesABot(t *testing.T) {
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "PM"
	chats := []Chat{{ID: "bbbb0001", Title: "PM", ProjectID: "p1",
		Role: ChatRoleBot, BotID: primary.Key()}}
	f := newBotLifecycleFixture(t, []Bot{primary}, chats)
	a := f.app
	tt := ui.NewTester(a.View, 1200, 800)

	if err := tt.RightClick("sidebar project One"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("新建 Bot…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	project, _ := a.projectByID("p1")
	bots := ProjectBots(project)
	if len(bots) != 2 {
		t.Fatalf("the project menu did not create a bot: %+v", bots)
	}
	if a.active() == nil || a.active().meta.BotID != bots[1].Key() {
		t.Fatalf("the new bot's chat was not selected: %+v", a.active())
	}
}

// TestBotSectionPlusAsksForProjectWhenNoneSelected pins the + control's
// second mode: without a selected project it opens the project chooser, and
// choosing one creates the bot there.
func TestBotSectionPlusAsksForProjectWhenNoneSelected(t *testing.T) {
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "PM"
	chats := []Chat{{ID: "bbbb0001", Title: "PM", ProjectID: "p1",
		Role: ChatRoleBot, BotID: primary.Key()}}
	f := newBotLifecycleFixture(t, []Bot{primary}, chats)
	a := f.app
	a.selectedProjectID = ""
	tt := ui.NewTester(a.View, 1200, 800)

	if err := tt.Click("新建 Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.sidebarView().botCreatePicker {
		t.Fatal("the + button did not ask which project")
	}
	project, _ := a.projectByID("p1")
	if len(ProjectBots(project)) != 1 {
		t.Fatalf("the chooser created a bot before a project was chosen: %+v", ProjectBots(project))
	}
	if err := tt.Click("bot project One"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	project, _ = a.projectByID("p1")
	if len(ProjectBots(project)) != 2 {
		t.Fatalf("choosing the project did not create a bot: %+v", ProjectBots(project))
	}
	if a.sidebarView().botCreatePicker {
		t.Fatal("the project chooser stayed open after a choice")
	}
}
