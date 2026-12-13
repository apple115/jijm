package app

import (
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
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

// A work chat the bot opened carries its source on the title line and the
// latest message on the second line; a chat with no text keeps that line.
func TestWorkbenchChatRowShowsBotSourceAndPreview(t *testing.T) {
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
	tt.Frame()

	if !tt.HasText("chat bot tag iOS Bot") {
		t.Fatalf("work chat is missing its bot source tag: %q", tt.Texts())
	}
	if !tt.HasText("正在改测试夹具") {
		t.Fatalf("work chat row is missing its message preview: %q", tt.Texts())
	}

	empty := newChatState("empty chat", "")
	empty.meta.ProjectID = "p1"
	a.chats = append(a.chats, empty)
	tt.Frame()
	if !tt.HasText("No messages yet") {
		t.Fatalf("a chat with no text collapsed its second line: %q", tt.Texts())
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

// TestWorkbenchChatRowShowsAHibernatedEngineAsARing covers the sleeping
// row: an idle chat whose engine the host reclaimed loses the dot's fill (a
// ring, not a disc), and a chat that still has something to say keeps it.
func TestWorkbenchChatRowShowsAHibernatedEngineAsARing(t *testing.T) {
	a, tt := workbenchFixture(t)
	chat := a.active()
	chat.meta.HostID = "host-1"
	tt.Frame()
	dot, ok := tt.Find("chat status " + chat.meta.ID)
	if !ok {
		t.Fatalf("the chat row has no status dot: %q", tt.Texts())
	}
	cx, cy := int(dot.X+dot.W/2), int(dot.Y+dot.H/2)
	filled := tt.Image().RGBAAt(cx, cy)

	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: "watched-elsewhere",
		hostChats: map[string]remote.ChatSummary{chat.meta.ID: {Status: "idle", Hibernated: true}},
	}}
	tt.Frame()
	asleep, ok := tt.Find("chat status " + chat.meta.ID)
	if !ok {
		t.Fatalf("the sleeping chat row lost its status dot: %q", tt.Texts())
	}
	if asleep != dot {
		t.Fatalf("the status dot moved while asleep: %+v -> %+v", dot, asleep)
	}
	if hole := tt.Image().RGBAAt(cx, cy); hole == filled {
		t.Fatalf("a hibernated row still draws a filled dot: %v", hole)
	}

	// Running outranks hibernation: only a resting row reads quieter.
	a.remoteChats["host-1"].hostChats[chat.meta.ID] = remote.ChatSummary{Status: "running", Hibernated: true}
	tt.Frame()
	dot, ok = tt.Find("chat status " + chat.meta.ID)
	if !ok {
		t.Fatalf("the running chat row lost its status dot: %q", tt.Texts())
	}
	if running := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2)); !sidebarSameColor(running, s.Hex(jui.JadeApple)) {
		t.Fatalf("a running chat with a reclaimed engine drew %v, want the running green %v", running, s.Hex(jui.JadeApple))
	}
}

func TestWorkbenchUnreadFilterIncludesChatsWaitingForYou(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	unread := newChatState("Review complete", "p1")
	approval := newChatState("Approve deployment", "p1")
	approval.items = []ChatItem{{Kind: ChatPermission, PermissionState: permissionPending}}
	question := newChatState("Choose a target", "p1")
	question.items = []ChatItem{{
		Kind: ChatPermission, PermissionState: permissionPending,
		Questions: []ChatQuestion{{Question: "Which target?"}},
	}}
	blocked := newChatState("Worker needs input", "p1")
	a.runs = []Run{{ChatID: blocked.meta.ID, State: "live", Status: "blocked"}}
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
	if err := tt.Click("unread filter"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, chat := range []*chatState{unread, approval, question, blocked, background} {
		if _, ok := tt.Find("chat row " + chat.meta.ID); !ok {
			t.Errorf("Unread hid %q", chat.meta.Title)
		}
	}
	// The open chat is kept by design; a running chat with nothing to read is not.
	if _, ok := tt.Find("chat row " + running.meta.ID); ok {
		t.Errorf("Unread included %q", running.meta.Title)
	}
	if _, ok := tt.Find("chat row " + a.active().meta.ID); !ok {
		t.Errorf("Unread dropped the chat being read")
	}

	approval.items[0].PermissionState = "allowed"
	approval.touchItems()
	// The background chat still has a cached question after another device answered it.
	background.items = question.items
	background.touchItems()
	link.applyHostChats([]remote.ChatSummary{{ID: background.meta.ID, Status: "running"}})
	tt.Frame()
	for _, chat := range []*chatState{approval, background} {
		if _, ok := tt.Find("chat row " + chat.meta.ID); ok {
			t.Errorf("Unread kept %q after the prompt was resolved", chat.meta.Title)
		}
	}
}

// The chat the person is in stays in the list under either filter: a row
// they are reading is never the one a filter hides.
func TestWorkbenchHistoryKeepsTheOpenChatUnderAFilter(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	open := a.active()
	other := newChatState("Fix the login retry", "p1")
	a.chats = append(a.chats, other)
	a.setChatUnread(other.meta.ID, true)
	tt.Frame()

	if err := tt.Click("unread filter"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, chat := range []*chatState{open, other} {
		if _, ok := tt.Find("chat row " + chat.meta.ID); !ok {
			t.Fatalf("Unread dropped a chat the list still needs: %q", chat.meta.Title)
		}
	}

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

// A turn that ended in an error keeps the chat in the Unread list, with the
// error dot, until the person answers it.
func TestWorkbenchErroredChatStaysInUnreadUntilAnswered(t *testing.T) {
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
	if err := tt.Click("unread filter"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if _, ok := tt.Find("chat row " + errored.meta.ID); !ok {
		t.Fatalf("an errored chat is missing from Unread: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row " + recovered.meta.ID); ok {
		t.Fatal("a turn that recovered kept its chat in Unread")
	}
	dot, ok := tt.Find("chat status " + errored.meta.ID)
	if !ok {
		t.Fatalf("the errored row has no status dot: %q", tt.Texts())
	}
	if px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2)); !sidebarSameColor(px, s.Hex(jui.CrimsonMuji)) {
		t.Fatalf("the errored row's dot = %v, want the danger crimson %v", px, s.Hex(jui.CrimsonMuji))
	}

	// Answering it starts a new turn, which clears the state.
	errored.items = append(errored.items, ChatItem{ID: "u3", Kind: ChatUser, Text: "retry on the cheaper model"})
	errored.touchItems()
	tt.Frame()
	if _, ok := tt.Find("chat row " + errored.meta.ID); ok {
		t.Fatal("an answered error stayed in Unread")
	}
}

func TestWorkbenchChatRowUnreadIsBlueUntilOpened(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	chat := a.active()
	tt.Frame()
	dot, ok := tt.Find("chat status " + chat.meta.ID)
	if !ok {
		t.Fatalf("the chat row has no status dot: %q", tt.Texts())
	}
	idle := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2))

	a.setChatUnread(chat.meta.ID, true)
	tt.Frame()
	blue := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2))
	if !sidebarSameColor(blue, s.Hex("#2D5B8E")) {
		t.Fatalf("unread dot = %v, want the unread blue %v", blue, s.Hex("#2D5B8E"))
	}
	waitSettings()
	if !loadSettings().UnreadChats[chat.meta.ID] {
		t.Fatal("the unread mark did not reach the settings file")
	}

	a.selectChat(chat.meta.ID)
	tt.Frame()
	read := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2))
	if read != idle {
		t.Fatalf("opened dot = %v, want the idle gray %v", read, idle)
	}
	waitSettings()
	if loadSettings().UnreadChats[chat.meta.ID] {
		t.Fatal("the read chat is still unread on disk")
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

func TestWorkbenchTerminalEmptyStateStartsATerminal(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	a.openChatTools(inspectorTerminal)
	a.sidebarWidth = workbenchRailWidth
	tt.Frame()
	tools, ok := tt.Find("chat tools")
	if !ok {
		t.Fatalf("tools card missing: %q", tt.Texts())
	}
	plus, ok := tt.Find("new terminal")
	if !ok {
		t.Fatalf("the tools card has no + control: %q", tt.Texts())
	}
	if plus.X < tools.X || plus.X+plus.W > tools.X+tools.W {
		t.Fatalf("the + control %+v is outside the tools card %+v", plus, tools)
	}
	if err := tt.Click("new terminal"); err != nil {
		t.Fatal(err)
	}
	h.waitFor("the terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()
	if _, ok := tt.Find("terminal page"); !ok {
		t.Fatalf("the terminal page did not open: %q", tt.Texts())
	}
}

func TestWorkbenchNewTerminalAsksWhichMachineWhenSeveralAreOnline(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	a.openChatTools(inspectorTerminal)
	a.sidebarWidth = workbenchRailWidth
	a.machines = []Machine{{Name: "local", Local: true}, {Name: "box", State: "connected"}}
	tt.Frame()
	// The panel's + asks which machine when more than one is online; the
	// chooser is a popover of that control, so the test opens it the same way.
	a.newTerminalFromSidebar()
	a.publishUI()
	tt.Frame()
	if !a.terminals.picker {
		t.Fatal("the + did not open the host picker")
	}
	if err := tt.Click("terminal host box"); err != nil {
		t.Fatal(err)
	}
	h.waitFor("the box terminal is live", func() bool { return selectedPhase(a) == shellLive })
	if a.terminals.picker {
		t.Fatal("choosing a machine left the host picker open")
	}
	tt.Frame()
	if _, ok := tt.Find("terminal page"); !ok {
		t.Fatalf("the chosen terminal is not on screen: %q", tt.Texts())
	}
}

func TestWorkbenchTerminalsAreIsolatedPerProject(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host-1"}
	a.projects = []Project{
		{ID: "p1", Name: "jijm", Path: "/code/jijm", HostID: "local-host-1"},
		{ID: "p2", Name: "other", Path: "/code/other", HostID: "local-host-1"},
	}
	a.chats = []*chatState{
		{meta: Chat{ID: "c1", Title: "c1", ProjectID: "p1"}},
		{meta: Chat{ID: "c2", Title: "c2", ProjectID: "p2"}},
	}
	a.selectedProjectID = "p1"
	a.openChatTools(inspectorTerminal)
	a.sidebarWidth = workbenchRailWidth
	tt.Frame()

	a.newTerminalFromSidebar()
	a.publishUI()
	h.waitFor("p1 terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()
	p1Term := a.terminals.selected
	if p1Term == nil || p1Term.projectID != "p1" || p1Term.cwd != "/code/jijm" {
		t.Fatalf("p1 terminal = %+v, want projectID=p1 cwd=/code/jijm", p1Term)
	}
	if _, ok := tt.Find("terminal page"); !ok {
		t.Fatalf("the new terminal is not on screen: %q", tt.Texts())
	}

	// Switch to p2: p1's terminal disappears from rail and terminal page clears.
	a.selectSidebarProject("p2")
	tt.Frame()
	if _, ok := tt.Find("open terminal " + terminalRowKey(p1Term)); ok {
		t.Fatalf("p1 terminal leaked into p2: %q", tt.Texts())
	}
	if a.terminals.selected != nil {
		t.Fatalf("p2 kept p1's terminal selected: %+v", a.terminals.selected)
	}
	if _, ok := tt.Find("terminal page"); ok {
		t.Fatalf("p1 terminal page survived the project switch: %q", tt.Texts())
	}

	// Creating a terminal in p2 binds to p2 and opens in /code/other.
	a.newTerminalFromSidebar()
	a.publishUI()
	h.waitFor("p2 terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()
	p2Term := a.terminals.selected
	if p2Term == nil || p2Term.projectID != "p2" || p2Term.cwd != "/code/other" {
		t.Fatalf("p2 terminal = %+v, want projectID=p2 cwd=/code/other", p2Term)
	}
	if _, ok := tt.Find("terminal page name " + p1Term.name); ok {
		t.Fatalf("p1 terminal appeared in p2: %q", tt.Texts())
	}

	// Switch back to p1: p1's terminal returns and p2's terminal is hidden.
	a.selectSidebarProject("p1")
	tt.Frame()
	if _, ok := tt.Find("sidebar terminal " + p2Term.name); ok {
		t.Fatalf("p2 terminal leaked into p1: %q", tt.Texts())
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
		"history project more p1",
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

	if err := tt.Click("history project more p1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("New Bot", "新建 Bot")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.newBotDialog.open || a.newBotDialog.projectID != "p1" {
		t.Fatal("the project menu did not open the new bot dialog for p1")
	}
}

// TestWorkbenchChatRowKeepsItsStatusDot covers the chat row's state slot: it
// is drawn at one fixed place, inside the row, and starting a turn on the
// host does not move or resize it.
func TestWorkbenchChatRowKeepsItsStatusDot(t *testing.T) {
	a, tt := workbenchFixture(t)
	tt.Frame()
	chat := a.active()
	chat.meta.HostID = "host-1"
	label := "chat status " + chat.meta.ID
	idle, ok := tt.Find(label)
	if !ok {
		t.Fatalf("the idle chat row has no status dot: %q", tt.Texts())
	}
	if idle.W != 6 || idle.H != 6 {
		t.Fatalf("status dot = %vx%v, want 6x6", idle.W, idle.H)
	}
	row, ok := tt.Find("chat row " + chat.meta.ID)
	if !ok {
		t.Fatalf("the chat row is missing: %q", tt.Texts())
	}
	if idle.X < row.X || idle.X+idle.W > row.X+row.W {
		t.Fatalf("status dot %+v is outside the row %+v", idle, row)
	}
	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: "watched-elsewhere",
		hostChats: map[string]remote.ChatSummary{chat.meta.ID: {Status: "running"}},
	}}
	tt.Frame()
	working, ok := tt.Find(label)
	if !ok {
		t.Fatalf("the working chat row lost its status dot: %q", tt.Texts())
	}
	if working != idle {
		t.Fatalf("the status dot moved when the chat started working: %+v -> %+v", idle, working)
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
