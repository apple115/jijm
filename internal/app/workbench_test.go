package app

import (
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/memory"
	"jijm/internal/remote"
	jui "jijm/internal/ui"
)

func workbenchFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a, chat, _ := composerFixture(t)
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	chat.meta.ProjectID = "p1"
	a.selectedProjectID = "p1"
	a.workbenchPage = pageChat
	a.sidebarWidth = workbenchRailWidth
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	return a, tt
}

func openProjectRail(t *testing.T, tt *ui.Tester) {
	t.Helper()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
}

// A work chat the bot opened carries its source tag on the single title line.
// The newest message lives in the hover card now: a resting row shows only
// dot, title and age, and a chat with no text keeps the placeholder there.
func TestWorkbenchChatRowShowsBotSourceAndPreviewInHoverCard(t *testing.T) {
	a, tt := workbenchFixture(t)
	iosBot := Bot{
		ID: "bot-ios", ProjectID: "p1", Name: "iOS Bot",
		MemoryScope: BotMemoryScopeProject, ProactiveLevel: BotProactiveQuiet, Created: 101,
	}
	a.projects[0].Bots = []Bot{iosBot}
	chat := a.active()
	chat.meta.Role = ChatRoleWork
	chat.meta.BotID = iosBot.Key()
	chat.items = []ChatItem{{ID: "i1", Kind: ChatUser, Text: "正在改测试夹具"}}
	other := newChatState("另一条会话", "bbbb0002")
	other.meta.ProjectID = "p1"
	other.items = []ChatItem{{ID: "i2", Kind: ChatUser, Text: "只在悬停卡里出现的消息"}}
	empty := newChatState("empty chat", "")
	empty.meta.ProjectID = "p1"
	a.chats = append(a.chats, other, empty)
	tt.Frame()

	if !tt.HasText("chat bot tag iOS Bot") {
		t.Fatalf("work chat is missing its bot source tag: %q", tt.Texts())
	}
	if tt.HasText("只在悬停卡里出现的消息") {
		t.Fatalf("the resting row still shows a message preview: %q", tt.Texts())
	}
	if tt.HasText("No messages yet") {
		t.Fatalf("a chat with no text still draws a placeholder line: %q", tt.Texts())
	}

	if err := tt.Hover("chat row " + other.meta.ID); err != nil {
		t.Fatalf("hovering the chat row: %v", err)
	}
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("只在悬停卡里出现的消息") {
		t.Fatalf("the hover card is missing the message preview: %q", tt.Texts())
	}

	tt.MoveTo(ui.Point{X: 1100, Y: 700})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if err := tt.Hover("chat row " + empty.meta.ID); err != nil {
		t.Fatalf("hovering the empty chat row: %v", err)
	}
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("No messages yet") {
		t.Fatalf("the hover card is missing its empty-chat placeholder: %q", tt.Texts())
	}
}

// The workbench composer keeps the turn's agent, model, effort and permission
// controls on the Chat page: the inspector shell's meta row is the only place
// they were drawn, and the new shell removed the inspector.
func TestWorkbenchComposerKeepsAgentModelEffortPermission(t *testing.T) {
	_, tt := workbenchFixture(t)
	tt.Frame()
	for _, label := range []string{"chat engine", "chat model", "chat effort", "chat permission"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing from the workbench composer: %q", label, tt.Texts())
		}
	}
	if err := tt.Click("chat effort"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("effort palette"); !ok {
		t.Fatalf("the effort palette did not open from the workbench composer: %q", tt.Texts())
	}
}

// A host-bound chat still offers engine switching. The desktop runs as a GUI
// client with a bundled host, so every chat is remote to this process; hiding
// the chip there left the control unreachable everywhere.
func TestWorkbenchComposerEngineChipOnHostChat(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.active().meta.HostID = "host-1"
	tt.Frame()
	if _, ok := tt.Find("chat engine"); !ok {
		t.Fatalf("host chat has no engine chip: %q", tt.Texts())
	}
	if err := tt.Click("chat engine"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("engine palette"); !ok {
		t.Fatalf("the engine palette did not open for a host chat: %q", tt.Texts())
	}
	if _, ok := tt.Find("carry recent turns"); ok {
		t.Fatalf("the host chat still offers this client's carry toggle: %q", tt.Texts())
	}
}

func TestWorkbenchChatRowDotTurnsGreenForAHostRun(t *testing.T) {
	a, tt := workbenchFixture(t)
	chat := a.active()
	chat.meta.HostID = "host-1"
	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: "watched-elsewhere",
		hostChats: map[string]remote.ChatSummary{chat.meta.ID: {Status: "running"}},
	}}
	tt.Frame()
	dot, ok := tt.Find("chat status " + chat.meta.ID)
	if !ok {
		t.Fatalf("the host chat row has no status dot: %q", tt.Texts())
	}
	px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2))
	if !sidebarSameColor(px, s.Hex(jui.JadeApple)) {
		t.Fatalf("host run dot = %v, want %v", px, s.Hex(jui.JadeApple))
	}
}

func TestWorkbenchChatRowDotTurnsGreenForTheOpenHostChat(t *testing.T) {
	a, tt := workbenchFixture(t)
	chat := a.active()
	chat.meta.HostID = "host-1"
	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: chat.meta.ID,
		hasVersion: true, projectedChatID: chat.meta.ID,
		snapshot: remote.ChatSnapshot{Items: []remote.ChatItem{{ID: "u-1", Kind: "user", ExecState: "running"}}},
	}}
	tt.Frame()
	dot, ok := tt.Find("chat status " + chat.meta.ID)
	if !ok {
		t.Fatalf("the open host chat row has no status dot: %q", tt.Texts())
	}
	px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2))
	if !sidebarSameColor(px, s.Hex(jui.JadeApple)) {
		t.Fatalf("open host chat dot = %v, want %v", px, s.Hex(jui.JadeApple))
	}
}

// TestWorkbenchChatRowHibernatedDrawsNoDot covers the sleeping row under
// the quiet-default rule: an idle chat whose engine the host reclaimed
// draws no trailing mark at all (nor does a plain idle chat), and a
// running chat still draws its green dot even with a reclaimed engine.
func TestWorkbenchChatRowHibernatedDrawsNoDot(t *testing.T) {
	a, tt := workbenchFixture(t)
	chat := a.active()
	chat.meta.HostID = "host-1"
	label := "chat status " + chat.meta.ID
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		t.Fatalf("the idle chat row drew a status dot: %q", tt.Texts())
	}

	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: "watched-elsewhere",
		hostChats: map[string]remote.ChatSummary{chat.meta.ID: {Status: "idle", Hibernated: true}},
	}}
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		t.Fatalf("the sleeping chat row drew a status dot: %q", tt.Texts())
	}

	// Running outranks hibernation: a working chat keeps its green dot.
	a.remoteChats["host-1"].hostChats[chat.meta.ID] = remote.ChatSummary{Status: "running", Hibernated: true}
	tt.Frame()
	dot, ok := tt.Find(label)
	if !ok {
		t.Fatalf("the running chat row lost its status dot: %q", tt.Texts())
	}
	if running := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2)); !sidebarSameColor(running, s.Hex(jui.JadeApple)) {
		t.Fatalf("a running chat with a reclaimed engine drew %v, want the running green %v", running, s.Hex(jui.JadeApple))
	}
}

func clickActivityChip(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("activity chip"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func assertInsideRect(t *testing.T, what string, inner, outer ui.Rect) {
	t.Helper()
	if inner.Y < outer.Y-0.5 || inner.Y+inner.H > outer.Y+outer.H+0.5 {
		t.Fatalf("%s %+v is outside %s %+v", what, inner, "its group", outer)
	}
}

func TestWorkbenchActivityChipGroupsChatsAndNeedsCount(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	unread := newChatState("Review complete", "p1")
	unread.items = []ChatItem{{Kind: ChatAssistant, Text: "429 / 5xx 已加指数退避，测试通过。"}}
	approval := newChatState("Approve deployment", "p1")
	approval.items = []ChatItem{{Kind: ChatPermission, PermissionState: permissionPending, ToolName: "Bash", ToolDetail: "go run ./cmd/release preview.23"}}
	question := newChatState("Choose a target", "p1")
	question.items = []ChatItem{{
		Kind: ChatPermission, PermissionState: permissionPending,
		Questions: []ChatQuestion{{Question: "Which target?"}},
	}}
	blocked := newChatState("Worker needs input", "p1")
	a.runs = []Run{{ChatID: blocked.meta.ID, State: "live", Status: "blocked", StatusMsg: "等待你确认是否升级 major 版本"}}
	background := newChatState("Confirm remote build", "p1")
	background.meta.HostID = "host-1"
	link := &remoteChatLink{app: a, state: remoteChatOnline}
	a.remoteChats = map[string]*remoteChatLink{"host-1": link}
	link.applyHostChats([]remote.ChatSummary{{ID: background.meta.ID, Status: "running", NeedsAnswer: true}})
	running := newChatState("Running tests", "p1")
	running.sending = true
	a.chats = append(a.chats, unread, approval, question, blocked, background, running)
	a.setChatUnread(unread.meta.ID, true)
	tt.Frame()

	if _, ok := tt.Find("activity chip"); !ok {
		t.Fatalf("the sidebar header has no Activity chip: %q", tt.Texts())
	}
	if _, ok := tt.Find("activity need count 4"); !ok {
		t.Fatalf("Activity count did not count the four chats waiting on the person: %q", tt.Texts())
	}
	clickActivityChip(t, tt)
	if _, ok := tt.Find("chat row " + unread.meta.ID); ok {
		t.Fatal("Activity left the ordinary chat row list on screen")
	}
	for _, chat := range []*chatState{unread, approval, question, blocked, background, running} {
		if _, ok := tt.Find("activity row " + chat.meta.ID); !ok {
			t.Errorf("Activity hid %q: %q", chat.meta.Title, tt.Texts())
		}
	}
	if _, ok := tt.Find("chat row " + a.active().meta.ID); ok {
		t.Fatal("Activity did not replace the project list")
	}
	needs, _ := tt.Find("activity group needs")
	updates, _ := tt.Find("activity group updates")
	runningGroup, _ := tt.Find("activity group running")
	for _, tc := range []struct {
		chat  *chatState
		group ui.Rect
	}{
		{approval, needs}, {question, needs}, {blocked, needs}, {background, needs},
		{unread, updates}, {running, runningGroup},
	} {
		row, ok := tt.Find("activity row " + tc.chat.meta.ID)
		if !ok {
			t.Fatalf("missing Activity row for %q", tc.chat.meta.Title)
		}
		assertInsideRect(t, "activity row "+tc.chat.meta.Title, row, tc.group)
	}
	if !tt.HasText("go run ./cmd/release preview.23") || !tt.HasText("Which target?") || !tt.HasText("429 / 5xx 已加指数退避，测试通过。") {
		t.Fatalf("Activity rows did not show their preview line: %q", tt.Texts())
	}
	questionDot, ok := tt.Find("activity status " + question.meta.ID)
	if !ok {
		t.Fatalf("the question row has no trailing dot: %q", tt.Texts())
	}
	if px := tt.Image().RGBAAt(int(questionDot.X+questionDot.W/2), int(questionDot.Y+questionDot.H/2)); !sidebarSameColor(px, s.Hex(jui.CrimsonMuji)) {
		t.Fatalf("question dot = %v, want danger crimson", px)
	}
	runDot, ok := tt.Find("activity status " + running.meta.ID)
	if !ok {
		t.Fatalf("the running row has no trailing dot: %q", tt.Texts())
	}
	if px := tt.Image().RGBAAt(int(runDot.X+runDot.W/2), int(runDot.Y+runDot.H/2)); !sidebarSameColor(px, s.Hex(jui.JadeApple)) {
		t.Fatalf("running dot = %v, want running green", px)
	}
	ringDot, ok := tt.Find("activity status " + unread.meta.ID)
	if !ok {
		t.Fatalf("the update row has no trailing ring: %q", tt.Texts())
	}
	if px := tt.Image().RGBAAt(int(ringDot.X+ringDot.W/2), int(ringDot.Y+ringDot.H/2)); sidebarSameColor(px, jui.UnreadDotColor(jui.LightAppearance)) {
		t.Fatalf("the update row still drew a solid unread blue dot: %v", px)
	}

	approval.items[0].PermissionState = "allowed"
	approval.touchItems()
	// The background chat still has a cached question after another device
	// answered it; once the host says it is running it moves out of Needs you.
	background.items = question.items
	background.touchItems()
	link.applyHostChats([]remote.ChatSummary{{ID: background.meta.ID, Status: "running"}})
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("activity row " + approval.meta.ID); ok {
		t.Error("a resolved approval stayed in Activity")
	}
	if _, ok := tt.Find("activity need count 2"); !ok {
		t.Fatalf("Activity count did not drop after prompts were resolved: %q", tt.Texts())
	}
	if row, ok := tt.Find("activity row " + background.meta.ID); !ok {
		t.Error("a remote chat that started running vanished from Activity")
	} else {
		runningGroup, _ = tt.Find("activity group running")
		assertInsideRect(t, "moved background row", row, runningGroup)
	}

	clickActivityChip(t, tt)
	if a.workbenchActivity {
		t.Fatal("clicking the chip again did not return to the chat list")
	}
	if _, ok := tt.Find("chat row " + unread.meta.ID); !ok {
		t.Fatalf("the chat list did not return: %q", tt.Texts())
	}
	if _, ok := tt.Find("activity group needs"); ok {
		t.Fatal("the Activity feed stayed on screen after toggling it off")
	}
}

func TestWorkbenchActivityClickDefersReadUntilInboxCloses(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	other := newChatState("Fix the login retry", "p1")
	other.items = []ChatItem{{Kind: ChatAssistant, Text: "已修好重试逻辑。"}}
	a.chats = append(a.chats, other)
	a.setChatUnread(other.meta.ID, true)
	tt.Frame()
	clickActivityChip(t, tt)
	if _, ok := tt.Find("activity row " + other.meta.ID); !ok {
		t.Fatalf("the unread chat is missing from Activity: %q", tt.Texts())
	}
	if err := tt.Click("activity row " + other.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.active() != other || a.activeChatID != other.meta.ID {
		t.Fatalf("clicking an Activity row opened %q, want %q", a.activeChatID, other.meta.ID)
	}
	if !a.workbenchActivity {
		t.Fatal("clicking an Activity row left the Activity inbox")
	}
	// While the inbox is still on screen the looked-at row keeps its
	// unread state and its place: marking it read here would make the
	// row vanish from Updates and jump the list under the reader.
	if !a.chatUnread(other.meta.ID) {
		t.Fatal("opening the update from Activity marked it read while the inbox was still open")
	}
	if _, ok := tt.Find("activity row " + other.meta.ID); !ok {
		t.Fatalf("the opened update left the inbox while it was still open: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row " + other.meta.ID); ok {
		t.Fatalf("clicking an Activity row replaced the inbox with the chat list: %q", tt.Texts())
	}
	// Leaving the inbox is the finish: the deferred read mark lands then.
	clickActivityChip(t, tt)
	if a.workbenchActivity {
		t.Fatal("clicking the chip did not close the Activity inbox")
	}
	if a.chatUnread(other.meta.ID) {
		t.Fatal("closing the Activity inbox did not apply the deferred read mark")
	}
}

func TestWorkbenchActivityMarkAllSeenKeepsNeedsAndRunning(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	approval := newChatState("Approve deployment", "p1")
	approval.items = []ChatItem{{Kind: ChatPermission, PermissionState: permissionPending}}
	unread := newChatState("Review complete", "p1")
	unread2 := newChatState("Follow up", "p1")
	botChat := newChatState("Bot update", "p1")
	botChat.meta.Role, botChat.meta.BotID = ChatRoleBot, "bot-1"
	running := newChatState("Running tests", "p1")
	running.sending = true
	a.chats = append(a.chats, approval, unread, unread2, botChat, running)
	for _, chat := range []*chatState{unread, unread2, botChat} {
		a.setChatUnread(chat.meta.ID, true)
	}
	tt.Frame()
	clickActivityChip(t, tt)
	for _, chat := range []*chatState{unread, unread2, botChat} {
		if _, ok := tt.Find("activity row " + chat.meta.ID); !ok {
			t.Fatalf("unread %q is missing from Activity: %q", chat.meta.Title, tt.Texts())
		}
	}
	if err := tt.Click("activity mark all seen"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, chat := range []*chatState{unread, unread2, botChat} {
		if _, ok := tt.Find("activity row " + chat.meta.ID); ok {
			t.Errorf("%q stayed in Activity after Mark all seen", chat.meta.Title)
		}
		if a.chatUnread(chat.meta.ID) {
			t.Errorf("%q is still unread after Mark all seen", chat.meta.Title)
		}
	}
	if _, ok := tt.Find("activity row " + approval.meta.ID); !ok {
		t.Fatal("Mark all seen removed a chat waiting for approval")
	}
	if _, ok := tt.Find("activity row " + running.meta.ID); !ok {
		t.Fatal("Mark all seen removed a running chat")
	}
	if _, ok := tt.Find("activity need count 1"); !ok {
		t.Fatalf("Mark all seen changed the Needs you count: %q", tt.Texts())
	}
	if _, ok := tt.Find("activity mark all seen"); ok {
		t.Fatal("Mark all seen stayed clickable with no updates left")
	}
}

// A turn that ended in an error keeps the chat in Activity's Needs you group,
// with the error dot, until the person answers it.
func TestWorkbenchErroredChatStaysInActivityUntilAnswered(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	errored := newChatState("Upgrade the plan", "p1")
	errored.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "run the suite"},
		{ID: "n1", Kind: ChatNotice, Text: "magpie API error (429): usage limit reached", IsErr: true},
	}
	recovered := newChatState("Recovered", "p1")
	recovered.items = []ChatItem{
		{ID: "u2", Kind: ChatUser, Text: "try again"},
		{ID: "n2", Kind: ChatNotice, Text: "magpie API error (429)", IsErr: true},
		{ID: "a2", Kind: ChatAssistant, Text: "跑完了，全部通过。"},
	}
	a.chats = append(a.chats, errored, recovered)
	tt.Frame()
	if _, ok := tt.Find("activity need count 1"); !ok {
		t.Fatalf("errored chat was not counted in Activity: %q", tt.Texts())
	}
	clickActivityChip(t, tt)
	tt.Advance(time.Second)
	tt.Frame()
	if _, ok := tt.Find("activity row " + errored.meta.ID); !ok {
		t.Fatalf("an errored chat is missing from Activity: %q", tt.Texts())
	}
	if _, ok := tt.Find("activity row " + recovered.meta.ID); ok {
		t.Fatal("a turn that recovered stayed in Activity")
	}
	if !tt.HasText("magpie API error (429): usage limit reached") {
		t.Fatalf("the errored row did not preview the error: %q", tt.Texts())
	}
	dot, ok := tt.Find("activity status " + errored.meta.ID)
	if !ok {
		t.Fatalf("the errored row has no status dot: %q", tt.Texts())
	}
	if px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2)); !sidebarSameColor(px, s.Hex(jui.CrimsonMuji)) {
		t.Fatalf("the errored row's dot = %v, want the danger crimson %v", px, s.Hex(jui.CrimsonMuji))
	}

	// Answering it starts a new turn, which clears the state.
	errored.items = append(errored.items, ChatItem{ID: "u3", Kind: ChatUser, Text: "retry on the cheaper model"})
	errored.touchItems()
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("activity row " + errored.meta.ID); ok {
		t.Fatal("an answered error stayed in Activity")
	}
	if _, ok := tt.Find("activity need count 1"); ok {
		t.Fatalf("the answered error stayed in the Activity count: %q", tt.Texts())
	}
}

func TestWorkbenchChatRowUnreadIsHollowRingUntilOpened(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	chat := a.active()
	label := "chat status " + chat.meta.ID
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		t.Fatalf("the idle chat row drew a status dot: %q", tt.Texts())
	}

	a.setChatUnread(chat.meta.ID, true)
	tt.Frame()
	dot, ok := tt.Find(label)
	if !ok {
		t.Fatalf("the unread chat row has no status dot: %q", tt.Texts())
	}
	px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2))
	if sidebarSameColor(px, jui.UnreadDotColor(jui.LightAppearance)) {
		t.Fatalf("unread dot = %v, want a hollow ring instead of solid unread blue", px)
	}
	waitSettings()
	if !loadSettings().UnreadChats[chat.meta.ID] {
		t.Fatal("the unread mark did not reach the settings file")
	}

	a.selectChat(chat.meta.ID)
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		t.Fatalf("the opened chat row still drew a status dot: %q", tt.Texts())
	}
	waitSettings()
	if loadSettings().UnreadChats[chat.meta.ID] {
		t.Fatal("the read chat is still unread on disk")
	}
}

// The chat the person is in stays in the list under the text filter: a row
// they are reading is never the one a filter hides.
func TestWorkbenchHistoryKeepsTheOpenChatUnderAFilter(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	open := a.active()
	other := newChatState("Fix the login retry", "p1")
	a.chats = append(a.chats, other)
	a.setChatUnread(other.meta.ID, true)
	tt.Frame()

	// A text filter that matches nothing else still shows the open chat.
	if err := tt.Click("workbench chat filter button"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.workbenchChatFilter = "zzz"
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("chat row " + open.meta.ID); !ok {
		t.Fatalf("the filter hid the chat being read: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row " + other.meta.ID); ok {
		t.Fatal("a chat outside the filter stayed in the list")
	}
}

func TestChatHeaderDrawsNoMarkWhileIdle(t *testing.T) {
	a, _, _ := composerFixture(t)
	chat := a.active()
	chat.meta.HostID = "host-1"
	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: "watched-elsewhere",
		hostChats: map[string]remote.ChatSummary{chat.meta.ID: {Status: "running"}},
	}}
	tt := ui.NewTester(a.chatHeader, float32(900), float32(jui.ChatHeaderHeight))
	tt.Frame()
	dot, ok := tt.Find("chat header status")
	if !ok {
		t.Fatalf("the running chat header has no state mark: %q", tt.Texts())
	}
	cx, cy := int(dot.X+dot.W/2), int(dot.Y+dot.H/2)
	running := tt.Image().RGBAAt(cx, cy)
	a.remoteChats = nil
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("chat header status"); ok {
		t.Fatalf("an idle chat header drew a state mark: %q", tt.Texts())
	}
	if px := tt.Image().RGBAAt(cx, cy); px == running {
		t.Fatalf("an idle chat header still paints the running mark: %v", px)
	}
}

func TestLocalChatCompletionMarksUnreadEvenWhenHangingInFront(t *testing.T) {
	settingsFile(t)
	a, _ := workbenchFixture(t)
	chat := a.active()
	a.windowActive = func() bool { return true }

	a.markChatUnread(chat.meta.ID)
	if !a.chatUnread(chat.meta.ID) {
		t.Fatal("active foreground chat was not marked unread on turn completion")
	}

	// Passive hover or lone modifier press does not clear unread.
	a.observeActiveChatInput(ui.InputEvent{Kind: ui.InputPointerUp})
	a.observeActiveChatInput(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUnknown, Mods: ui.Cmd})
	if !a.chatUnread(chat.meta.ID) {
		t.Fatal("passive hover, lone modifier, or momentum scroll cleared unread")
	}

	// Explicit pointer press in the chat pane clears unread.
	a.observeActiveChatInput(ui.InputEvent{Kind: ui.InputPointerDown})
	if a.chatUnread(chat.meta.ID) {
		t.Fatal("pointer press in chat pane did not clear unread")
	}
}

func TestRemoteChatUnreadFollowsHostSummary(t *testing.T) {
	settingsFile(t)
	a, _ := workbenchFixture(t)
	chat := a.active()
	chat.meta.HostID = "host-1"
	l := &remoteChatLink{
		app:       a,
		state:     remoteChatOnline,
		hostChats: map[string]remote.ChatSummary{},
	}
	a.remoteChats = map[string]*remoteChatLink{"host-1": l}

	// Host announces unread directly (even without a preceding running frame).
	l.applyHostChats([]remote.ChatSummary{{ID: chat.meta.ID, Status: "idle", Unread: true}})
	if !a.chatUnread(chat.meta.ID) {
		t.Fatal("remote chat did not reflect host Unread=true")
	}

	// Another client reads it on the host; host pushes Unread=false.
	l.applyHostChats([]remote.ChatSummary{{ID: chat.meta.ID, Status: "idle", Unread: false}})
	if a.chatUnread(chat.meta.ID) {
		t.Fatal("remote chat stayed unread after host pushed Unread=false")
	}

	// Status transitions without host Unread=true do not invent local unread.
	l.applyHostChats([]remote.ChatSummary{{ID: chat.meta.ID, Status: "running", Unread: false}})
	l.applyHostChats([]remote.ChatSummary{{ID: chat.meta.ID, Status: "done", Unread: false}})
	if a.chatUnread(chat.meta.ID) {
		t.Fatal("remote chat invented client-side unread without host Unread=true")
	}
}

func TestWorkbenchBotPageShowsBoardAndMemory(t *testing.T) {
	a, _, bot, _, _, _ := botSurfaceFixture(t)
	a.sidebarWidth = workbenchRailWidth
	a.selectedProjectID = "p1"
	a.loadActiveMirror(bot)
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()

	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("Bot page has no board column: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("Bot page has no board card: %q", tt.Texts())
	}
	if !tt.HasText("进行中") {
		t.Fatalf("the board groups are not drawn: %q", tt.Texts())
	}

	if err := tt.Click("open memory"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("bot memory page"); !ok {
		t.Fatalf("memory subpage missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("memory filters"); !ok {
		t.Fatalf("memory filters missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("tool rail"); ok {
		t.Fatalf("the new shell still draws the tool rail")
	}
	if _, ok := tt.Find("memory tab project"); !ok {
		t.Fatalf("the memory tabs are missing: %q", tt.Texts())
	}
	if err := tt.Click("memory tab project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("project memory header"); !ok {
		t.Fatalf("the project memory tab did not open the project memory panel: %q", tt.Texts())
	}
	if err := tt.Click("memory tab bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("memory filters"); !ok {
		t.Fatalf("the bot memory tab did not return: %q", tt.Texts())
	}
	if _, ok := tt.Find("bot board card"); ok {
		t.Fatalf("memory subpage still draws the board")
	}

	if err := tt.Click("memory back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("board did not return: %q", tt.Texts())
	}
}

func TestWorkbenchMemoryCreatesEditsAndDeletes(t *testing.T) {
	f := newBotMemoryFixture(t)
	a := f.app
	a.sidebarWidth = workbenchRailWidth
	a.selectedProjectID = "p1"
	a.openBotMemory("p1", "p1")
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()

	if err := tt.Click("memory new"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("memory edit form"); !ok {
		t.Fatalf("the new form is missing: %q", tt.Texts())
	}
	if err := tt.Click("memory edit title"); err != nil {
		t.Fatal(err)
	}
	tt.Type("手动标题")
	if err := tt.Click("memory edit body"); err != nil {
		t.Fatal(err)
	}
	tt.Type("手动正文")
	tt.Frame()
	if err := tt.Click("memory edit save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	store, err := a.botMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := store.ListEntries(memory.ScopeProject, "p1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	var created memory.Entry
	for _, e := range entries {
		if e.Source == "manual" && e.Summary(80) == "手动标题" {
			created = e
		}
	}
	if created.ID == "" {
		t.Fatalf("the new memory was not stored: %+v", entries)
	}
	if created.Body != "手动标题\n\n手动正文" {
		t.Fatalf("stored body = %q", created.Body)
	}
	if created.Confidence != memory.ConfidenceExplicit {
		t.Fatalf("confidence = %q", created.Confidence)
	}

	if err := tt.Click("memory back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("open memory"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("memory row entry:" + created.ID); !ok {
		t.Fatalf("the reopened page does not list the new memory: %q", tt.Texts())
	}
	if !tt.HasText("手动标题") {
		t.Fatalf("the new title is not on the page: %q", tt.Texts())
	}

	if err := tt.Click("memory row entry:" + created.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("memory edit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("memory edit title"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("改过的标题")
	if err := tt.Click("memory edit body"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("改过的正文")
	tt.Frame()
	if err := tt.Click("memory edit save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	edited, err := store.GetEntry(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if edited.Summary(80) != "改过的标题" || !strings.Contains(edited.Body, "改过的正文") {
		t.Fatalf("the edit did not reach the store: %+v", edited)
	}

	if err := tt.Click("memory delete"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("memory delete dialog"); !ok {
		t.Fatalf("the delete confirmation is missing: %q", tt.Texts())
	}
	if err := tt.Click("memory delete confirm"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if _, err := store.GetEntry(created.ID); err == nil {
		t.Fatal("the deleted memory is still in the store")
	}
	tombs, err := store.Tombstones()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tomb := range tombs {
		if tomb.ID == created.ID && tomb.Reason != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no tombstone for %s: %+v", created.ID, tombs)
	}
}

func TestWorkbenchChatRowContextMenuDeletes(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "workbench alpha", "workbench beta")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	base := time.UnixMilli(1_763_400_000_000)
	for i, c := range chats {
		c.meta.ProjectID = "p1"
		c.meta.Updated = base.Add(time.Duration(i) * time.Minute).UnixMilli()
	}
	a.selectedProjectID = "p1"
	a.workbenchPage = pageChat
	a.sidebarWidth = workbenchRailWidth
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()

	row := "chat row " + chats[1].meta.ID
	if err := tt.RightClick(row); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, item := range []string{"重命名", "归档", "删除"} {
		if !tt.HasText(item) {
			t.Fatalf("the workbench chat menu has no %s item: %q", item, tt.Texts())
		}
	}
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	if !a.confirmDialog.open {
		t.Fatal("delete did not ask first")
	}
	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.chats) != 1 || a.chats[0].meta.ID != chats[0].meta.ID {
		t.Fatalf("chats after delete %+v", a.chats)
	}

	if err := tt.RightClick(row); err == nil {
		t.Fatal("the deleted row still takes a right-click")
	}
	if err := tt.RightClick("chat row " + chats[0].meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("更换 host…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("host rebind picker"); !ok {
		t.Fatalf("the rebind picker is not anchored on the workbench row: %q", tt.Texts())
	}
}

func TestWorkbenchRailShowsMultipleBotsWithAvatarsAndSwitches(t *testing.T) {
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "默认 Bot"
	iosBot := Bot{
		ID: "bot-ios", ProjectID: "p1", Name: "iOS Bot",
		Instructions: "负责 iOS 客户端", Created: 101,
	}
	chats := []Chat{
		{ID: "bbbb0001", Title: "默认 Bot", ProjectID: "p1", Role: ChatRoleBot, BotID: primary.Key()},
		{ID: "bbbb0002", Title: "iOS Bot", ProjectID: "p1", Role: ChatRoleBot, BotID: iosBot.Key()},
	}
	f := newBotLifecycleFixture(t, []Bot{primary, iosBot}, chats)
	a := f.app
	a.workbenchPage = pageChat
	a.sidebarWidth = workbenchRailWidth
	a.selectedProjectID = "p1"
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()

	for _, label := range []string{
		"bot row 默认 Bot", "bot row iOS Bot",
		"bot row avatar " + primary.Key(), "bot row avatar " + iosBot.Key(),
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing from the history rail: %q", label, tt.Texts())
		}
	}

	if err := tt.Click("bot row iOS Bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeBotChat() == nil {
		t.Fatalf("clicking bot row did not open the bot chat")
	}
	if a.activeChatID != "bbbb0002" {
		t.Fatalf("clicking iOS Bot row selected chat %q, want bbbb0002", a.activeChatID)
	}

	if err := tt.Click("sidebar new standalone bot"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.newBotDialog.open {
		t.Fatal("the Bots section did not open the standalone bot dialog")
	}
}

// TestWorkbenchChatRowStatusDotTrailsAtRightEdge covers the chat row's
// trailing mark: an idle row draws none, and when the chat starts working
// the 6x6 dot appears at the row's right edge, after the age.
func TestWorkbenchChatRowStatusDotTrailsAtRightEdge(t *testing.T) {
	a, tt := workbenchFixture(t)
	tt.Frame()
	chat := a.active()
	chat.meta.HostID = "host-1"
	label := "chat status " + chat.meta.ID
	if _, ok := tt.Find(label); ok {
		t.Fatalf("the idle chat row drew a status dot: %q", tt.Texts())
	}
	row, ok := tt.Find("chat row " + chat.meta.ID)
	if !ok {
		t.Fatalf("the chat row is missing: %q", tt.Texts())
	}
	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: "watched-elsewhere",
		hostChats: map[string]remote.ChatSummary{chat.meta.ID: {Status: "running"}},
	}}
	tt.Frame()
	dot, ok := tt.Find(label)
	if !ok {
		t.Fatalf("the working chat row has no status dot: %q", tt.Texts())
	}
	if dot.W != 6 || dot.H != 6 {
		t.Fatalf("status dot = %vx%v, want 6x6", dot.W, dot.H)
	}
	if dot.X < row.X+row.W/2 || dot.X+dot.W > row.X+row.W {
		t.Fatalf("status dot %+v is not at the row's right edge %+v", dot, row)
	}
}

// TestWorkbenchChatRowRunningDotStaysGreenOverUnread covers precedence: a
// chat that is both unread and running on its host shows the running state.
func TestWorkbenchChatRowRunningDotStaysGreenOverUnread(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	chat := a.active()
	chat.meta.HostID = "host-1"
	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: "watched-elsewhere",
		hostChats: map[string]remote.ChatSummary{chat.meta.ID: {Status: "running"}},
	}}
	a.setChatUnread(chat.meta.ID, true)
	tt.Frame()
	dot, ok := tt.Find("chat status " + chat.meta.ID)
	if !ok {
		t.Fatalf("the chat row has no status dot: %q", tt.Texts())
	}
	px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2))
	if !sidebarSameColor(px, s.Hex(jui.JadeApple)) {
		t.Fatalf("running dot = %v, want the running green %v", px, s.Hex(jui.JadeApple))
	}
	waitSettings()
}

// TestWorkbenchComposerDrawsStopWhileRunning covers the workbench composer:
// an idle chat draws no stop control, and a chat with a turn running on its
// host draws one left of and centred with send, which interrupts that turn.
func TestWorkbenchComposerDrawsStopWhileRunning(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() {
		f.app.workbenchPage = pageChat
		f.app.sidebarWidth = workbenchRailWidth
		f.app.syncRemoteChatLink()
	})
	f.waitOnline()

	tt := ui.NewTester(f.app.View, float32(1512), float32(960))
	tt.Frame()
	if _, ok := tt.Find("stop"); ok {
		t.Fatalf("an idle workbench chat drew a stop control: %q", tt.Texts())
	}

	f.backend.setSnapshot(remote.Snapshot{
		Chats: []remote.ChatSummary{{ID: f.chatID, Status: "running"}},
	})
	f.server.Publish()
	waitFor(t, "the host chat list to report the running chat", 10*time.Second, func() bool {
		var working bool
		f.ui.do(t, func() {
			l := f.app.remoteChatLink()
			if l == nil || !l.projected() {
				return
			}
			working = f.app.remoteChatWorking(f.app.chatByID(f.chatID))
		})
		return working
	})

	tt.Frame()
	stop, ok := tt.Find("stop")
	if !ok {
		t.Fatalf("a running workbench chat has no stop control: %q", tt.Texts())
	}
	send, ok := tt.Find("send")
	if !ok {
		t.Fatalf("the workbench composer has no send control: %q", tt.Texts())
	}
	if stop.X+stop.W > send.X+1 {
		t.Fatalf("stop %+v is not left of send %+v", stop, send)
	}
	if math.Abs(float64(stop.Y+stop.H/2-(send.Y+send.H/2))) > 1 {
		t.Fatalf("stop centres at %.2f, send at %.2f", stop.Y+stop.H/2, send.Y+send.H/2)
	}
	if err := tt.Click("stop"); err != nil {
		t.Fatalf("clicking the workbench stop control: %v", err)
	}
	waitFor(t, "the host to receive chat.interrupt", 10*time.Second, func() bool {
		return len(f.backend.chatInterruptCalls()) == 1
	})
}

// The hover card belongs to the chat row: resting on the row opens one white
// card to its right with the row's details, the pointer can move into it to
// keep it open, and leaving closes it. The row's old title tooltip is gone.
func TestWorkbenchChatRowHoverCardShowsChatDetails(t *testing.T) {
	a, tt := workbenchFixture(t)
	chat := a.active()
	chat.meta.Title = "这个 game-server 的 main 分支 是不是已经合并到 master 了"
	chat.meta.RepoPath = "/code/game-server"
	chat.meta.WorktreePath = ""
	chat.items = []ChatItem{
		{ID: "i1", Kind: ChatUser, Text: "我查一下 git log：main 比 master 多两个提交，看起来还没合并。"},
	}
	a.runs = []Run{{ID: "r1", ChatID: chat.meta.ID, State: "live", Status: "working"}}
	tt.Frame()

	row, ok := tt.Find("chat row " + chat.meta.ID)
	if !ok {
		t.Fatalf("the chat row is missing: %q", tt.Texts())
	}
	if row.H != 34 {
		t.Fatalf("chat row height = %v, want the compact single-line 34", row.H)
	}
	if tt.HasText("game-server · main worktree") {
		t.Fatalf("the hover card showed before hovering: %q", tt.Texts())
	}
	if err := tt.Hover("chat row " + chat.meta.ID); err != nil {
		t.Fatalf("hovering the chat row: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if tt.HasText("game-server · main worktree") {
		t.Fatalf("the hover card opened before its delay: %q", tt.Texts())
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	for _, want := range []string{"game-server · main worktree", "main 比 master 多两个提交", "Running"} {
		if !tt.HasText(want) {
			t.Fatalf("the hover card is missing %q: %q", want, tt.Texts())
		}
	}

	// The pointer can move from the row into the card across the gap.
	tt.MoveTo(ui.Point{X: row.X + row.W + 8 + 152, Y: row.Y + row.H/2})
	tt.Advance(450 * time.Millisecond)
	if !tt.HasText("game-server · main worktree") {
		t.Fatalf("the hover card closed while the pointer was inside it: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: 1400, Y: 900})
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if tt.HasText("game-server · main worktree") {
		t.Fatalf("the hover card stayed after the pointer left: %q", tt.Texts())
	}

	// Resting on the title opens the same card and adds no second tooltip:
	// the full title appears twice, once in the row and once in the card.
	title, ok := tt.Find(chat.meta.Title)
	if !ok {
		t.Fatalf("the chat title is missing: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: title.X + title.W/2, Y: title.Y + title.H/2})
	tt.Advance(750 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("game-server · main worktree") {
		t.Fatalf("resting on the title did not open the hover card: %q", tt.Texts())
	}
	titles := 0
	for _, text := range tt.Texts() {
		if text == chat.meta.Title {
			titles++
		}
	}
	if titles != 2 {
		t.Fatalf("the title appears %d times; want the row and the card only (no old tooltip): %q", titles, tt.Texts())
	}
}
