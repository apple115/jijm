package app

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
	"jijm/internal/maingroup"
	"jijm/internal/remote"
)

func whiteboardTestApp(t *testing.T) *App {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.whiteboard.active = true
	a.projects = []Project{
		{
			ID: "p1", Name: "jijm", Path: "/repo-a", Machine: "local",
			Bots: []Bot{
				{ID: "p1", ProjectID: "p1", Name: "jijm-host"},
				{ID: "review-a", ProjectID: "p1", Name: "review"},
			},
		},
		{
			ID: "p2", Name: "wechat", Path: "/repo-b", Machine: "local",
			Bots: []Bot{
				{ID: "p2", ProjectID: "p2", Name: "wechat-bot"},
				{ID: "review-b", ProjectID: "p2", Name: "review"},
			},
		},
	}
	a.selectedProjectID = "p1"
	a.whiteboard.projectID = "p1"
	a.group.projectID = "p1"
	a.group.loaded = map[string]bool{"p1": true}
	a.active().meta.ProjectID = "p1"
	a.execOverride = &fakeExecClient{}
	a.files.rpc = whiteboardTestFilesRPC{}
	return a
}

func whiteboardTestFrame(t *testing.T, a *App, width, height int) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(a.View, width, height)
	tt.Frame()
	return tt
}

// installWhiteboardFeed installs one project's host-backed feed, the same
// shape the host process owns, so the whiteboard never relies on a
// workspace-wide list in tests either.
func installWhiteboardFeed(t *testing.T, a *App, projectID string, items []maingroup.Item) *maingroup.Service {
	t.Helper()
	store := newAppGroupStore()
	for _, item := range items {
		if err := store.Append(nil, item); err != nil {
			t.Fatal(err)
		}
	}
	svc, err := maingroup.Open(maingroup.Config{
		WorkspaceID: "ws", ProjectID: projectID, DeviceID: "dev",
		Store: store, Dispatch: false,
		Async: func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.group.services == nil {
		a.group.services = make(map[string]*maingroup.Service)
	}
	a.group.services[projectID] = svc
	if a.whiteboardProjectID() == projectID {
		a.group.projectID = projectID
		a.group.svc = svc
		a.group.items = svc.Items()
	}
	return svc
}

func wbTestRect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	rect, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%s missing: %q", label, tt.Texts())
	}
	return rect
}

func wbTestNoRect(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if rect, ok := tt.Find(label); ok && rect.W > 0 {
		t.Fatalf("%s present at %+v: %q", label, rect, tt.Texts())
	}
}

func wbTestNear(t *testing.T, name string, got, want float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > 1.5 {
		t.Fatalf("%s = %.2f, want %.2f", name, got, want)
	}
}

func wbState(a *App) *whiteboardProjectState {
	return a.whiteboardProject()
}

func whiteboardHasTool(a *App, kind whiteboardToolKind) (whiteboardTool, bool) {
	state := a.whiteboardProject()
	tools := state.layout.openTools()
	for i := len(tools) - 1; i >= 0; i-- {
		if tools[i].Kind == kind {
			return tools[i], true
		}
	}
	return whiteboardTool{}, false
}

func whiteboardInstallTerminal(a *App, projectID string) *terminalItem {
	item := &terminalItem{
		name: "我的终端", hcName: "shell-1", host: "box", phase: shellLive,
		projectID: projectID, cwd: "/repo-a",
		screen: newFakeTermScreen(), conn: newFakeTermConn("machine-a/shell", 80, 24),
	}
	a.terminals.items = []*terminalItem{item}
	a.terminals.selected = nil
	return item
}

func whiteboardGroupItems() []maingroup.Item {
	return []maingroup.Item{
		{ID: "m1", Kind: maingroup.ItemKindUser, Text: "@jijm-host 把发布说明写一下",
			Target: maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "jijm-host", ProjectName: "jijm"},
			State:  maingroup.StateRunning},
		{ID: "reply-m1", Kind: maingroup.ItemKindReply, Text: "已整理，12 项测试通过。",
			ReplyTo: "m1", ChatID: "chat-a", ChatTitle: "发布说明",
			RowID: "row-a", State: maingroup.StateDone},
		{ID: "m2", Kind: maingroup.ItemKindUser, Text: "项目 B 的消息",
			Target: maingroup.Target{ProjectID: "p2", BotID: "p2", BotName: "wechat-bot", ProjectName: "wechat"},
			State:  maingroup.StateRunning},
		{ID: "m3", Kind: maingroup.ItemKindUser, Text: "无来源的旧消息",
			State: maingroup.StateRecorded},
	}
}

func whiteboardProjectChats(a *App) (*chatState, *chatState) {
	aChat := newChatState("发布说明", "p1")
	aChat.meta.Role = ChatRoleWork
	aChat.items = []ChatItem{{ID: "a1", Kind: ChatAssistant, Text: "整理好了"}}
	bChat := newChatState("发布说明", "p2")
	bChat.meta.Role = ChatRoleWork
	bChat.items = []ChatItem{{ID: "b1", Kind: ChatAssistant, Text: "B 项目的结果"}}
	a.chats = append(a.chats, aChat, bChat)
	return aChat, bChat
}

func TestWhiteboardStartsOnOneProjectCard(t *testing.T) {
	a := whiteboardTestApp(t)
	aChat, _ := whiteboardProjectChats(a)
	items := whiteboardGroupItems()
	for i := range items {
		if items[i].ChatID == "chat-a" {
			items[i].ChatID = aChat.meta.ID
		}
	}
	installWhiteboardFeed(t, a, "p1", items[:2])
	tt := whiteboardTestFrame(t, a, 1200, 800)

	for _, label := range []string{
		"whiteboard", "whiteboard top bar", "whiteboard composer slot",
		"whiteboard chat card", "whiteboard chat header", "whiteboard main feed",
		"whiteboard message", "whiteboard menu", "whiteboard project",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing: %q", label, tt.Texts())
		}
	}
	wbTestNoRect(t, tt, "workbench rail")
	if !tt.HasText("主群聊") {
		t.Fatalf("main group title missing: %q", tt.Texts())
	}
	if !tt.HasText("jijm") {
		t.Fatalf("project name missing: %q", tt.Texts())
	}
	if !tt.HasText("@jijm-host 把发布说明写一下") || !tt.HasText("已整理，12 项测试通过。") {
		t.Fatalf("project history missing: %q", tt.Texts())
	}
	if tt.HasText("项目 B 的消息") || tt.HasText("无来源的旧消息") {
		t.Fatalf("another project's row leaked: %q", tt.Texts())
	}

	chat := wbTestRect(t, tt, "whiteboard chat card")
	header := wbTestRect(t, tt, "whiteboard chat header")
	slot := wbTestRect(t, tt, "whiteboard composer slot")
	wbTestNear(t, "chat width", chat.W, whiteboardChatCardWidth)
	wbTestNear(t, "chat centre", chat.X+chat.W/2, 600)
	wbTestNear(t, "header height", header.H, whiteboardCardHeaderHeight)
	wbTestNear(t, "header top", header.Y, chat.Y)
	wbTestNear(t, "composer centre", slot.X+slot.W/2, 600)
	if slot.Y+slot.H > chat.Y {
		t.Fatalf("composer %+v overlaps the card %+v", slot, chat)
	}

	installWhiteboardFeed(t, a, "p1", nil)
	tt.Frame()
	if !tt.HasText("还没有消息。输入内容，或 @Bot 开始。") {
		t.Fatalf("empty project state missing: %q", tt.Texts())
	}
}

func TestWhiteboardComposerStaysCenteredAcrossLayers(t *testing.T) {
	a := whiteboardTestApp(t)
	whiteboardInstallTerminal(a, "p1")
	tt := whiteboardTestFrame(t, a, 1200, 800)
	check := func(state string) {
		t.Helper()
		slot := wbTestRect(t, tt, "whiteboard composer slot")
		wbTestNear(t, state+" composer centre", slot.X+slot.W/2, 600)
		wbTestNear(t, state+" composer width", slot.W, whiteboardComposerWidth(1200))
	}
	check("main")
	if !a.runWhiteboardCommand("git-history", "") {
		t.Fatal("git-history failed")
	}
	tt.Frame()
	check("git")
	if !a.runWhiteboardCommand("files", "dir/a.go:2") {
		t.Fatal("files failed")
	}
	tt.Frame()
	check("files")
	if !a.runWhiteboardCommand("term", "") {
		t.Fatal("term failed")
	}
	tt.Frame()
	check("terminal")
	if !a.openWhiteboardVisit(a.active().meta.ID, "") {
		t.Fatal("visit failed")
	}
	tt.Frame()
	check("visit")
	if !a.switchWhiteboardProject("p2") {
		t.Fatal("project switch failed")
	}
	tt.Frame()
	check("project switch")

	narrow := whiteboardTestFrame(t, a, 900, 700)
	slot := wbTestRect(t, narrow, "whiteboard composer slot")
	wbTestNear(t, "narrow composer centre", slot.X+slot.W/2, 450)
	wbTestNear(t, "narrow composer width", slot.W, whiteboardComposerWidth(900))
}

func TestWhiteboardCommandDiscoveryAndTypedPaths(t *testing.T) {
	a := whiteboardTestApp(t)
	tt := whiteboardTestFrame(t, a, 1200, 800)

	tt.Type("/")
	tt.Frame()
	if _, ok := tt.Find("whiteboard palette"); !ok {
		t.Fatalf("command palette missing: %q", tt.Texts())
	}
	for _, want := range []string{
		"打开任务", "文件", "Git 历史", "终端", "切换项目", "命令帮助",
		"/visit [任务、对话 ID 或 Bot]", "/files <路径>[:行号]", "/git-history",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing command %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("/create-bot [名称]") {
		t.Fatalf("bare palette is not the small context list: %q", tt.Texts())
	}

	tt.Type("git")
	tt.Frame()
	if !tt.HasText("/git-history") {
		t.Fatalf("filtered command missing: %q", tt.Texts())
	}
	if tt.HasText("/term") {
		t.Fatalf("unrelated command still shown: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	wbTestNoRect(t, tt, "whiteboard palette")
	if wbState(a).draft != "/git" {
		t.Fatalf("Escape changed the draft: %q", wbState(a).draft)
	}

	tt.Type("-history")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if _, ok := whiteboardHasTool(a, whiteboardToolGit); !ok {
		t.Fatalf("git tool did not open: %v", wbState(a).layout.openTools())
	}
	if wbState(a).draft != "" {
		t.Fatalf("command draft not cleared: %q", wbState(a).draft)
	}
	if len(a.group.items) != 0 {
		t.Fatalf("command became a group message: %+v", a.group.items)
	}

	tt.Type("/files dir/a.go:2")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tool, ok := whiteboardHasTool(a, whiteboardToolFiles)
	if !ok {
		t.Fatalf("files tool did not open: %v", wbState(a).layout.openTools())
	}
	state := wbState(a).tools.files[tool.Target]
	if state == nil || state.target.Rel != "dir/a.go" || state.target.Line != 2 ||
		state.target.Root != "/repo-a" || state.target.ProjectID != "p1" {
		t.Fatalf("files target = %+v", state)
	}
	if !tt.HasText("/files") || !tt.HasText("local:/repo-a/dir/a.go:2") {
		t.Fatalf("files header missing: %q", tt.Texts())
	}

	tt.Type("/files ../secret")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.whiteboard.commandError == "" {
		t.Fatal("outside-root path did not report an error")
	}
	if !tt.HasText("路径无法解析，或不在当前项目目录内：../secret") {
		t.Fatalf("error not shown near the input: %q", tt.Texts())
	}
	if a.whiteboardDraftValue() != "/files ../secret" {
		t.Fatalf("failed command lost the draft: %q", a.whiteboardDraftValue())
	}
}

func TestWhiteboardGitHidesAndRestoresLightTools(t *testing.T) {
	a := whiteboardTestApp(t)
	item := whiteboardInstallTerminal(a, "p1")
	fake := item.screen.(*fakeTermScreen)
	item.screen = &focusableTermScreen{fakeTermScreen: fake}
	if !a.runWhiteboardCommand("term", "") {
		t.Fatal("term failed")
	}
	if !a.runWhiteboardCommand("files", "dir/a.go:2") {
		t.Fatal("files failed")
	}
	tt := whiteboardTestFrame(t, a, 1200, 800)
	termTool, ok := whiteboardHasTool(a, whiteboardToolTerminal)
	if !ok {
		t.Fatal("terminal tool missing")
	}
	fileTool, ok := whiteboardHasTool(a, whiteboardToolFiles)
	if !ok {
		t.Fatal("files tool missing")
	}
	wbTestRect(t, tt, "whiteboard tool card "+termTool.key())
	wbTestRect(t, tt, "whiteboard tool card "+fileTool.key())

	if !a.runWhiteboardCommand("git-history", "") {
		t.Fatal("git-history failed")
	}
	tt.Frame()
	gitTool, ok := whiteboardHasTool(a, whiteboardToolGit)
	if !ok {
		t.Fatal("git tool missing")
	}
	wbTestRect(t, tt, "whiteboard tool card "+gitTool.key())
	wbTestNoRect(t, tt, "whiteboard tool card "+termTool.key())
	wbTestNoRect(t, tt, "whiteboard tool card "+fileTool.key())
	if wbState(a).tools.files[fileTool.Target] == nil ||
		wbState(a).tools.term[termTool.Target] == nil {
		t.Fatal("Git opening dropped the light tools' captured state")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	wbTestNoRect(t, tt, "whiteboard tool card "+gitTool.key())
	wbTestRect(t, tt, "whiteboard tool card "+termTool.key())
	wbTestRect(t, tt, "whiteboard tool card "+fileTool.key())
	if wbState(a).tools.git[gitTool.Target] != nil {
		t.Fatal("closing Git kept its adapter state")
	}
	if wbState(a).tools.files[fileTool.Target] == nil ||
		wbState(a).tools.term[termTool.Target] == nil {
		t.Fatal("restored light tools lost their state")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	wbTestNoRect(t, tt, "whiteboard tool card "+fileTool.key())
	wbTestRect(t, tt, "whiteboard tool card "+termTool.key())

	// A focused terminal keeps plain Escape for its PTY.
	card := wbTestRect(t, tt, "whiteboard tool card "+termTool.key())
	tt.ClickAt(card.X+card.W/2, card.Y+card.H/2)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	wbTestRect(t, tt, "whiteboard tool card "+termTool.key())
	tt.Key(ui.Cmd, ui.KeyEscape)
	tt.Frame()
	wbTestNoRect(t, tt, "whiteboard tool card "+termTool.key())
	if wbState(a).tools.term[termTool.Target] != nil {
		t.Fatal("Cmd+Esc did not close the terminal card")
	}
	if fake.isClosed() {
		t.Fatal("closing the terminal card ended the terminal")
	}
}

func TestWhiteboardNarrowShowsOneSurface(t *testing.T) {
	a := whiteboardTestApp(t)
	whiteboardInstallTerminal(a, "p1")
	if !a.runWhiteboardCommand("term", "") {
		t.Fatal("term failed")
	}
	if !a.runWhiteboardCommand("files", "dir/a.go:2") {
		t.Fatal("files failed")
	}
	tt := whiteboardTestFrame(t, a, 900, 700)
	fileTool, _ := whiteboardHasTool(a, whiteboardToolFiles)
	termTool, _ := whiteboardHasTool(a, whiteboardToolTerminal)
	wbTestNoRect(t, tt, "whiteboard chat card")
	wbTestRect(t, tt, "whiteboard tool card "+fileTool.key())
	wbTestNoRect(t, tt, "whiteboard tool card "+termTool.key())
	wbTestRect(t, tt, "whiteboard back")
	card := wbTestRect(t, tt, "whiteboard tool card "+fileTool.key())
	wbTestNear(t, "narrow tool width", card.W, 900-2*whiteboardNarrowInset)

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	wbTestNoRect(t, tt, "whiteboard tool card "+fileTool.key())
	wbTestRect(t, tt, "whiteboard tool card "+termTool.key())
	wbTestNoRect(t, tt, "whiteboard chat card")

	tt.Key(ui.Cmd, ui.KeyEscape)
	tt.Frame()
	wbTestNoRect(t, tt, "whiteboard tool card "+termTool.key())
	chat := wbTestRect(t, tt, "whiteboard chat card")
	wbTestNear(t, "narrow chat centre", chat.X+chat.W/2, 450)
	wbTestNoRect(t, tt, "whiteboard back")
}

func TestWhiteboardVisitRestoresDraftsAndKeepsMainGroup(t *testing.T) {
	a := whiteboardTestApp(t)
	b := newChatState("发布说明", "p1")
	b.meta.Role = ChatRoleWork
	b.draft = "B 草稿"
	b.items = []ChatItem{{ID: "b1", Kind: ChatAssistant, Text: "整理好了"}}
	c := newChatState("测试任务", "p1")
	c.draft = "C 草稿"
	a.chats = append(a.chats, b, c)
	wbState(a).draft = "主群草稿"
	tt := whiteboardTestFrame(t, a, 1200, 800)

	if !a.runWhiteboardCommand("visit", "发布说明") {
		t.Fatalf("visit failed: %s", a.whiteboard.commandError)
	}
	tt.Frame()
	if wbState(a).layout.chatID() != b.meta.ID {
		t.Fatalf("visit = %q, want %q", wbState(a).layout.chatID(), b.meta.ID)
	}
	if a.draft != "B 草稿" {
		t.Fatalf("visit draft = %q", a.draft)
	}
	if wbState(a).draft != "主群草稿" {
		t.Fatalf("main group draft changed: %q", wbState(a).draft)
	}
	if !tt.HasText("发布说明") || !tt.HasText("整理好了") {
		t.Fatalf("visit body missing: %q", tt.Texts())
	}

	a.draft = "B 新草稿"
	if !a.runWhiteboardCommand("visit", "测试任务") {
		t.Fatalf("second visit failed: %s", a.whiteboard.commandError)
	}
	tt.Frame()
	if wbState(a).layout.chatID() != c.meta.ID || a.draft != "C 草稿" {
		t.Fatalf("second visit = %q draft=%q", wbState(a).layout.chatID(), a.draft)
	}

	if !a.runWhiteboardCommand("visit", "发布说明") {
		t.Fatalf("return visit failed: %s", a.whiteboard.commandError)
	}
	tt.Frame()
	if wbState(a).layout.chatID() != b.meta.ID || a.draft != "B 新草稿" {
		t.Fatalf("draft not restored: visit=%q draft=%q", wbState(a).layout.chatID(), a.draft)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if wbState(a).layout.inVisit() {
		t.Fatal("Escape did not close the visit")
	}
	if wbState(a).draft != "主群草稿" {
		t.Fatalf("main group draft after visit = %q", wbState(a).draft)
	}
	if !tt.HasText("主群聊") {
		t.Fatalf("main group did not return: %q", tt.Texts())
	}
}

func TestWhiteboardVisitAmbiguityKeepsDraft(t *testing.T) {
	a := whiteboardTestApp(t)
	first := newChatState("发布说明", "p1")
	second := newChatState("发布说明", "p1")
	a.chats = append(a.chats, first, second)
	wbState(a).draft = "/visit 发布说明"
	tt := whiteboardTestFrame(t, a, 1200, 800)

	if !a.runWhiteboardCommand("visit", "发布说明") {
		t.Fatalf("ambiguous visit failed: %s", a.whiteboard.commandError)
	}
	tt.Frame()
	if !a.whiteboard.palette.open || a.whiteboard.palette.mode != whiteboardPaletteVisits {
		t.Fatalf("visit picker = %+v", a.whiteboard.palette)
	}
	if len(a.whiteboard.palette.visits) != 2 {
		t.Fatalf("visit candidates = %d", len(a.whiteboard.palette.visits))
	}
	if wbState(a).layout.inVisit() {
		t.Fatal("ambiguous visit opened a task without a choice")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.whiteboard.palette.open {
		t.Fatal("Escape did not close the visit picker")
	}
	if wbState(a).draft != "/visit 发布说明" {
		t.Fatalf("dismissed picker lost the draft: %q", wbState(a).draft)
	}
}

func TestWhiteboardProjectScrollIsSeparate(t *testing.T) {
	a := whiteboardTestApp(t)
	p1 := maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "jijm-host", ProjectName: "jijm"}
	p2 := maingroup.Target{ProjectID: "p2", BotID: "p2", BotName: "wechat-bot", ProjectName: "wechat"}
	var itemsP1, itemsP2 []maingroup.Item
	for i := 0; i < 24; i++ {
		itemsP1 = append(itemsP1, maingroup.Item{
			ID: "a" + string(rune('a'+i)), Kind: maingroup.ItemKindUser,
			Text: "A 消息 " + string(rune('a'+i)), Target: p1,
			Time: time.Unix(int64(1000+i), 0),
		})
		itemsP2 = append(itemsP2, maingroup.Item{
			ID: "b" + string(rune('a'+i)), Kind: maingroup.ItemKindUser,
			Text: "B 消息 " + string(rune('a'+i)), Target: p2,
			Time: time.Unix(int64(1000+i), 0),
		})
	}
	installWhiteboardFeed(t, a, "p1", itemsP1)
	installWhiteboardFeed(t, a, "p2", itemsP2)
	tt := whiteboardTestFrame(t, a, 900, 700)

	wbState(a).draft = "A 最新"
	a.sendWhiteboardMainGroup()
	tt.Frame()
	items := a.mainGroupItemsFor("p1")
	newest := ""
	for _, item := range items {
		if item.Text == "A 最新" {
			newest = "group row " + item.ID
		}
	}
	anchor := wbTestRect(t, tt, newest)
	if anchor.W == 0 {
		t.Fatalf("p1 anchor not visible: %+v", anchor)
	}

	if !a.switchWhiteboardProject("p2") {
		t.Fatal("switch to p2 failed")
	}
	tt.Frame()
	first := wbTestRect(t, tt, "group row b"+string(rune('a')))
	if first.W == 0 {
		t.Fatalf("p2 feed did not start at its top: %+v", first)
	}
	wbTestNoRect(t, tt, newest)

	if !a.switchWhiteboardProject("p1") {
		t.Fatal("switch back failed")
	}
	tt.Frame()
	restored := wbTestRect(t, tt, newest)
	wbTestNear(t, "p1 scroll anchor restored", restored.Y, anchor.Y)
}

func TestWhiteboardSourceLinkOpensVisitLayer(t *testing.T) {
	a := whiteboardTestApp(t)
	b := newChatState("发布说明", "p1")
	b.meta.Role = ChatRoleWork
	b.items = []ChatItem{{ID: "b1", Kind: ChatAssistant, Text: "整理好了"}}
	a.chats = append(a.chats, b)
	installWhiteboardFeed(t, a, "p1", []maingroup.Item{{
		ID: "reply-m1", Kind: maingroup.ItemKindReply, Text: "正在整理。",
		ReplyTo: "m1", ChatID: b.meta.ID, ChatTitle: "发布说明", RowID: "row-1",
		State: maingroup.StateDone,
	}})
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if err := tt.Click("group open chat " + b.meta.ID); err != nil {
		t.Fatalf("source link click: %v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if wbState(a).layout.chatID() != b.meta.ID {
		t.Fatalf("source link visit = %q, want %q", wbState(a).layout.chatID(), b.meta.ID)
	}
	if !tt.HasText("整理好了") {
		t.Fatalf("visited conversation missing: %q", tt.Texts())
	}
}

func TestWhiteboardMainGroupDraftAndScrollSurviveTools(t *testing.T) {
	a := whiteboardTestApp(t)
	svc, _ := appTestGroupService(t, false, nil)
	target := maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "jijm-host", ProjectName: "jijm"}
	for i := 0; i < 24; i++ {
		if _, err := svc.SubmitID("m"+string(rune('a'+i)), "消息 "+string(rune('a'+i)), &target); err != nil {
			t.Fatal(err)
		}
	}
	a.group.services["p1"] = svc
	a.group.svc = svc
	a.group.items = svc.Items()
	tt := whiteboardTestFrame(t, a, 900, 700)

	wbState(a).draft = "最新消息"
	a.sendWhiteboardMainGroup()
	tt.Frame()
	items := svc.Items()
	if len(items) != 25 {
		t.Fatalf("sent items = %d", len(items))
	}
	newest := items[len(items)-1]
	anchor := "group row " + newest.ID
	before := wbTestRect(t, tt, anchor)
	if before.W == 0 {
		t.Fatalf("new message not scrolled into view: %+v", before)
	}
	wbState(a).draft = "主群草稿"

	if !a.runWhiteboardCommand("files", "dir/a.go:2") {
		t.Fatal("files failed")
	}
	tt.Frame()
	wbTestNoRect(t, tt, "whiteboard chat card")
	if wbState(a).draft != "主群草稿" {
		t.Fatalf("draft changed behind the tool: %q", wbState(a).draft)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	wbTestRect(t, tt, "whiteboard chat card")
	after := wbTestRect(t, tt, anchor)
	wbTestNear(t, "restored feed anchor", after.Y, before.Y)
	if wbState(a).draft != "主群草稿" {
		t.Fatalf("draft after closing the tool: %q", wbState(a).draft)
	}
}

func TestWhiteboardLegacySettingsAndArchiveRemainReachable(t *testing.T) {
	a := whiteboardTestApp(t)
	wbState(a).draft = "保留草稿"
	tt := whiteboardTestFrame(t, a, 1200, 800)

	if err := tt.Click("whiteboard menu"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("whiteboard menu panel"); !ok {
		t.Fatalf("menu missing: %q", tt.Texts())
	}
	if err := tt.Click("whiteboard menu item workbench"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("workbench rail"); !ok {
		t.Fatalf("workbench did not open: %q", tt.Texts())
	}
	wbTestNoRect(t, tt, "whiteboard")
	if err := tt.Click("rail whiteboard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wbTestRect(t, tt, "whiteboard")
	if wbState(a).draft != "保留草稿" {
		t.Fatalf("whiteboard draft lost across the rail: %q", wbState(a).draft)
	}

	if err := tt.Click("whiteboard menu"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("whiteboard menu item settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen {
		t.Fatal("settings did not open")
	}
	if _, ok := tt.Find("close settings"); !ok {
		t.Fatalf("settings frame missing: %q", tt.Texts())
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if err := tt.Click("whiteboard menu"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("whiteboard menu item archive"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("archive frame"); !ok {
		t.Fatalf("archive did not open: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.archive.open {
		t.Fatal("Escape did not close the archive")
	}
	wbTestRect(t, tt, "whiteboard")

	if err := tt.Click("whiteboard menu"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("whiteboard menu item projects"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsForm.section != settingsSectionProjects {
		t.Fatalf("projects page = open:%v section:%v", a.settingsOpen, a.settingsForm.section)
	}
}

func TestWhiteboardToolsCaptureTargetsAtOpen(t *testing.T) {
	a := whiteboardTestApp(t)
	tt := whiteboardTestFrame(t, a, 1200, 800)

	if !a.runWhiteboardCommand("files", "dir/a.go:2") {
		t.Fatal("files failed")
	}
	first, ok := whiteboardHasTool(a, whiteboardToolFiles)
	if !ok {
		t.Fatal("first files tool missing")
	}
	firstState := wbState(a).tools.files[first.Target]
	if firstState == nil || firstState.target.Root != "/repo-a" ||
		firstState.target.ProjectID != "p1" {
		t.Fatalf("first files target = %+v", firstState)
	}

	if !a.switchWhiteboardProject("p2") {
		t.Fatal("project switch failed")
	}
	tt.Frame()
	if firstState.target.Root != "/repo-a" {
		t.Fatalf("first files target retargeted to %q", firstState.target.Root)
	}
	if !a.runWhiteboardCommand("files", "other/b.go") {
		t.Fatal("second files failed")
	}
	second, ok := whiteboardHasTool(a, whiteboardToolFiles)
	if !ok || second.Target == first.Target {
		t.Fatalf("second files tool = %+v", second)
	}
	secondState := wbState(a).tools.files[second.Target]
	if secondState == nil || secondState.target.Root != "/repo-b" ||
		secondState.target.ProjectID != "p2" {
		t.Fatalf("second files target = %+v", secondState)
	}
	if firstState.target.Root != "/repo-a" {
		t.Fatalf("opening a second target retargeted the first: %q", firstState.target.Root)
	}

	if !a.switchWhiteboardProject("p1") {
		t.Fatal("project switch back failed")
	}
	if !a.runWhiteboardCommand("git-history", "") {
		t.Fatal("first git failed")
	}
	firstGit, _ := whiteboardHasTool(a, whiteboardToolGit)
	firstGitState := wbState(a).tools.git[firstGit.Target]
	if firstGitState == nil || firstGitState.target.Cwd != "/repo-a" ||
		firstGitState.target.ProjectID != "p1" {
		t.Fatalf("first git target = %+v", firstGitState)
	}
	if !a.switchWhiteboardProject("p2") {
		t.Fatal("second project switch failed")
	}
	tt.Frame()
	if firstGitState.target.Cwd != "/repo-a" {
		t.Fatalf("first git target retargeted to %q", firstGitState.target.Cwd)
	}
	if !a.runWhiteboardCommand("git-history", "") {
		t.Fatalf("explicit git target failed: %s", a.whiteboard.commandError)
	}
	secondGit, _ := whiteboardHasTool(a, whiteboardToolGit)
	secondGitState := wbState(a).tools.git[secondGit.Target]
	if secondGitState == nil || secondGitState.target.Cwd != "/repo-b" {
		t.Fatalf("second git target = %+v", secondGitState)
	}
	if firstGit.Target == secondGit.Target {
		t.Fatal("distinct projects share a git identity")
	}
	if a.whiteboard.projects["p1"].tools.git[firstGit.Target] == nil {
		t.Fatal("p1's git adapter was lost on project switch")
	}
	if wbState(a).tools.git[secondGit.Target] == nil {
		t.Fatal("p2's git adapter missing")
	}
}

func TestWhiteboardFullPagesKeepCapturedTargets(t *testing.T) {
	a := whiteboardTestApp(t)
	if !a.runWhiteboardCommand("files", "dir/a.go:2") {
		t.Fatal("files failed")
	}
	fileTool, _ := whiteboardHasTool(a, whiteboardToolFiles)
	if !a.switchWhiteboardProject("p2") {
		t.Fatal("project switch failed")
	}
	a.whiteboardFullPage(fileTool)
	if a.whiteboard.active {
		t.Fatal("files full page did not leave the whiteboard")
	}
	if a.workbenchPage != pageFiles {
		t.Fatalf("page = %v, want files", a.workbenchPage)
	}
	if a.files.req.target.Root != "/repo-a" || a.files.req.file != "/repo-a/dir/a.go" {
		t.Fatalf("files full target = %+v", a.files.req)
	}
	if a.selectedProjectID != "p1" {
		t.Fatalf("files full page kept selection %q", a.selectedProjectID)
	}

	a.openWhiteboard()
	if !a.switchWhiteboardProject("p2") {
		t.Fatal("second project switch failed")
	}
	if !a.runWhiteboardCommand("git-history", "") {
		t.Fatal("git failed")
	}
	gitTool, _ := whiteboardHasTool(a, whiteboardToolGit)
	a.whiteboardFullPage(gitTool)
	if a.whiteboard.active || a.workbenchPage != pageGit {
		t.Fatalf("git full page = active:%v page:%v", a.whiteboard.active, a.workbenchPage)
	}
	if a.selectedProjectID != "p2" {
		t.Fatalf("git full page selection = %q", a.selectedProjectID)
	}
}

func TestWhiteboardCreateBotUsesScopedProject(t *testing.T) {
	a := whiteboardTestApp(t)
	tt := whiteboardTestFrame(t, a, 1200, 800)

	tt.Type("/create-bot reviewer")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !a.newBotDialog.open || a.newBotDialog.projectID != "p1" ||
		a.newBotDialog.name != "reviewer" || !a.newBotDialog.returnToGroup {
		t.Fatalf("create-bot dialog = %+v", a.newBotDialog)
	}
	if wbState(a).draft != "" {
		t.Fatalf("create-bot draft not cleared: %q", wbState(a).draft)
	}
	if !tt.HasText("项目") || !tt.HasText("jijm") {
		t.Fatalf("dialog does not name its project: %q", tt.Texts())
	}
	a.cancelNewBotDialog()
}

func TestWhiteboardMainGroupSendIsProjectQualified(t *testing.T) {
	a := whiteboardTestApp(t)
	svc, _ := appTestGroupService(t, false, nil)
	a.group.services["p1"] = svc
	a.group.svc = svc
	a.group.items = svc.Items()
	tt := whiteboardTestFrame(t, a, 1200, 800)
	primary := a.projects[0].Bots[0]

	tt.Type("@jijm-host 把发布说明写一下")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	items := svc.Items()
	if len(items) != 1 {
		t.Fatalf("delivered items = %+v", items)
	}
	if items[0].Target.ProjectID != "p1" || items[0].Target.BotID != primary.Key() {
		t.Fatalf("target = %+v", items[0].Target)
	}
	if wbState(a).draft != "" {
		t.Fatalf("sent draft not cleared: %q", wbState(a).draft)
	}

	tt.Type("普通消息")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	items = svc.Items()
	if len(items) != 2 {
		t.Fatalf("plain send items = %+v", items)
	}
	if items[1].Target.Valid() || items[1].Text != "普通消息" {
		t.Fatalf("plain message gained authority: %+v", items[1])
	}
	if svc.ProjectID() != "p1" {
		t.Fatalf("service project = %q", svc.ProjectID())
	}
}

func TestWhiteboardProjectFeedAndToolsAreIsolated(t *testing.T) {
	a := whiteboardTestApp(t)
	items := whiteboardGroupItems()
	installWhiteboardFeed(t, a, "p1", items[:2])
	installWhiteboardFeed(t, a, "p2", items[2:3])
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if !tt.HasText("@jijm-host 把发布说明写一下") {
		t.Fatalf("project one message missing: %q", tt.Texts())
	}
	if tt.HasText("项目 B 的消息") {
		t.Fatalf("project B leaked into p1: %q", tt.Texts())
	}

	wbState(a).draft = "A 草稿"
	if !a.runWhiteboardCommand("files", "dir/a.go:2") {
		t.Fatal("A files failed")
	}
	tt.Frame()
	aTool, _ := whiteboardHasTool(a, whiteboardToolFiles)

	if !a.switchWhiteboardProject("p2") {
		t.Fatal("switch to p2 failed")
	}
	tt.Frame()
	if wbState(a).draft != "" {
		t.Fatalf("p2 inherited p1 draft: %q", wbState(a).draft)
	}
	if _, ok := whiteboardHasTool(a, whiteboardToolFiles); ok {
		t.Fatal("p2 inherited p1 tools")
	}
	if !tt.HasText("项目 B 的消息") || tt.HasText("@jijm-host 把发布说明写一下") {
		t.Fatalf("p2 feed is wrong: %q", tt.Texts())
	}
	wbState(a).draft = "B 草稿"
	if !a.runWhiteboardCommand("files", "other/b.go") {
		t.Fatal("B files failed")
	}
	tt.Frame()
	bTool, _ := whiteboardHasTool(a, whiteboardToolFiles)

	if !a.switchWhiteboardProject("p1") {
		t.Fatal("switch back failed")
	}
	tt.Frame()
	if wbState(a).draft != "A 草稿" {
		t.Fatalf("p1 draft not restored: %q", wbState(a).draft)
	}
	restored, ok := whiteboardHasTool(a, whiteboardToolFiles)
	if !ok || restored.Target != aTool.Target {
		t.Fatalf("p1 tool not restored: %+v", restored)
	}
	if restored.Target == bTool.Target {
		t.Fatal("project tools share identity")
	}
	if wbState(a).tools.files[aTool.Target] == nil {
		t.Fatal("p1 adapter state missing")
	}
}

func TestWhiteboardVisitAndMentionsAreProjectScoped(t *testing.T) {
	a := whiteboardTestApp(t)
	aChat, bChat := whiteboardProjectChats(a)
	tt := whiteboardTestFrame(t, a, 1200, 800)

	tt.Type("/visit 发布说明")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if wbState(a).layout.chatID() != aChat.meta.ID {
		t.Fatalf("visit = %q, want p1 chat %q", wbState(a).layout.chatID(), aChat.meta.ID)
	}
	if wbState(a).layout.chatID() == bChat.meta.ID {
		t.Fatal("visit opened the other project's task")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	tt.Type("@re")
	tt.Frame()
	if _, ok := tt.Find("whiteboard mention review-a"); !ok {
		t.Fatalf("p1 mention palette missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("whiteboard mention review-b"); ok {
		t.Fatalf("p2 mention leaked into p1: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if wbState(a).draft != "@re" {
		t.Fatalf("dismissing the mention changed the draft: %q", wbState(a).draft)
	}
	wbState(a).draft = ""

	if !a.switchWhiteboardProject("p2") {
		t.Fatal("switch to p2 failed")
	}
	tt.Frame()
	if !a.runWhiteboardCommand("visit", "发布说明") {
		t.Fatalf("p2 visit failed: %s", a.whiteboard.commandError)
	}
	tt.Frame()
	if wbState(a).layout.chatID() != bChat.meta.ID {
		t.Fatalf("p2 visit = %q, want %q", wbState(a).layout.chatID(), bChat.meta.ID)
	}
	if wbState(a).layout.chatID() == aChat.meta.ID {
		t.Fatal("p2 visit opened p1's same-named task")
	}
}

func TestWhiteboardTerminalTargetIsProjectScoped(t *testing.T) {
	a := whiteboardTestApp(t)
	first := &terminalItem{
		name: "jijm shell", hcName: "shell-p1", host: "box", projectID: "p1",
		cwd: "/repo-a", phase: shellLive, screen: newFakeTermScreen(),
		conn: newFakeTermConn("box/shell-p1", 80, 24),
	}
	second := &terminalItem{
		name: "wechat shell", hcName: "shell-p2", host: "box", projectID: "p2",
		cwd: "/repo-b", phase: shellLive, screen: newFakeTermScreen(),
		conn: newFakeTermConn("box/shell-p2", 80, 24),
	}
	a.terminals.items = []*terminalItem{first, second}
	a.terminals.selected = nil

	target, ok := a.resolveWhiteboardTerminalTarget()
	if !ok || target.Item != first || target.ProjectID != "p1" {
		t.Fatalf("p1 terminal target = %+v, ok=%v", target, ok)
	}
	if !a.switchWhiteboardProject("p2") {
		t.Fatal("switch to p2 failed")
	}
	next, ok := a.resolveWhiteboardTerminalTarget()
	if !ok || next.Item != second || next.ProjectID != "p2" {
		t.Fatalf("p2 terminal target = %+v, ok=%v", next, ok)
	}
	if target.Item != first {
		t.Fatal("captured p1 terminal retargeted")
	}
}

func TestWhiteboardSourceLinkSwitchesProjectFirst(t *testing.T) {
	a := whiteboardTestApp(t)
	_, bChat := whiteboardProjectChats(a)
	wbState(a).draft = "A 草稿"
	installWhiteboardFeed(t, a, "p1", []maingroup.Item{
		{ID: "m-x", Kind: maingroup.ItemKindUser, Text: "项目 B 的任务",
			Target: maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "jijm-host", ProjectName: "jijm"},
			State:  maingroup.StateRunning},
		{ID: "reply-x", Kind: maingroup.ItemKindReply, Text: "项目 B 的结果",
			ReplyTo: "m-x", ChatID: bChat.meta.ID, ChatTitle: "发布说明", RowID: "row-b",
			State: maingroup.StateDone},
	})
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if err := tt.Click("group open chat " + bChat.meta.ID); err != nil {
		t.Fatalf("source link click: %v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if a.whiteboardProjectID() != "p2" {
		t.Fatalf("project = %q, want p2", a.whiteboardProjectID())
	}
	if wbState(a).layout.chatID() != bChat.meta.ID {
		t.Fatalf("visit = %q, want %q", wbState(a).layout.chatID(), bChat.meta.ID)
	}
	if a.whiteboard.projects["p1"].draft != "A 草稿" {
		t.Fatalf("p1 draft lost: %q", a.whiteboard.projects["p1"].draft)
	}
}

func TestWhiteboardAsyncToolLoadKeepsCapturedProject(t *testing.T) {
	a := whiteboardTestApp(t)
	a.post = func(fn func()) { fn() }
	started := make(chan struct{})
	release := make(chan struct{})
	gitHost := &blockingWhiteboardGit{
		whiteboardTestGit: whiteboardTestGit{status: hostStatus("main")},
		started:           started,
		release:           release,
	}
	target, ok := newWhiteboardGitTarget(gitHost, hostRef("p1", "/repo-a"), "local", "/repo-a", "")
	if !ok {
		t.Fatal("target failed")
	}
	state := wbState(a)
	tool, ok := state.tools.openGit(target)
	if !ok {
		t.Fatal("open git failed")
	}
	state.layout.openTool(tool)
	<-started

	if !a.switchWhiteboardProject("p2") {
		t.Fatal("project switch failed")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for state.tools.git[tool.Target].loading && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	entry := state.tools.git[tool.Target]
	if entry == nil || entry.target.Cwd != "/repo-a" || entry.target.ProjectID != "p1" {
		t.Fatalf("async load retargeted: %+v", entry)
	}
	if entry.loading {
		t.Fatal("async load did not finish")
	}
	if _, ok := whiteboardHasTool(a, whiteboardToolGit); ok {
		t.Fatal("p1's tool rendered in p2")
	}
}

func TestWhiteboardProjectChipSwitchesProject(t *testing.T) {
	a := whiteboardTestApp(t)
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if err := tt.Click("whiteboard project"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("whiteboard project picker"); !ok {
		t.Fatalf("project picker missing: %q", tt.Texts())
	}
	if !tt.HasText("wechat") || !tt.HasText("jijm") {
		t.Fatalf("project names missing: %q", tt.Texts())
	}
	if err := tt.Click("whiteboard project option p2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.whiteboardProjectID() != "p2" {
		t.Fatalf("project = %q", a.whiteboardProjectID())
	}
	if !tt.HasText("wechat") {
		t.Fatalf("chip did not update: %q", tt.Texts())
	}
}

// whiteboardGUIFixture makes the app the desktop replica: every feed read
// and acceptance goes through the host RPC seam, never an in-process service.
func whiteboardGUIFixture(t *testing.T, a *App) (*fakeMainGroupRPC, *guiGroupQueue) {
	t.Helper()
	a.guiClient = true
	queue := &guiGroupQueue{}
	a.post = queue.post
	rpc := newFakeMainGroupRPC()
	a.groupRPC = rpc.Call
	a.group.projectID = "p1"
	a.group.loaded["p1"] = true
	return rpc, queue
}

func TestWhiteboardGUIFeedUsesPerProjectHostSnapshots(t *testing.T) {
	a := whiteboardTestApp(t)
	rpc, queue := whiteboardGUIFixture(t, a)
	rpc.mu.Lock()
	rpc.snapshots = map[string]remote.MainGroupSnapshotResult{
		"p1": {ProjectID: "p1", Entries: []remote.MainGroupEntry{{
			ID: "m1", CreatedMS: 1000, Kind: "user", Text: "项目一的消息",
			ProjectID: "p1", BotID: "p1", BotName: "jijm-host", State: maingroup.StateDone,
		}}},
		"p2": {ProjectID: "p2", Entries: []remote.MainGroupEntry{{
			ID: "m2", CreatedMS: 2000, Kind: "user", Text: "项目二的消息",
			ProjectID: "p2", BotID: "p2", BotName: "wechat-bot", State: maingroup.StateDone,
		}}},
	}
	rpc.mu.Unlock()

	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool { return len(a.mainGroupItemsFor("p1")) == 1 })
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if !tt.HasText("项目一的消息") || tt.HasText("项目二的消息") {
		t.Fatalf("p1 feed = %q", tt.Texts())
	}

	if !a.switchWhiteboardProject("p2") {
		t.Fatal("switch to p2 failed")
	}
	waitGroupPredicate(t, queue, func() bool { return len(a.mainGroupItemsFor("p2")) == 1 })
	tt.Frame()
	if !tt.HasText("项目二的消息") || tt.HasText("项目一的消息") {
		t.Fatalf("p2 feed = %q", tt.Texts())
	}

	rpc.mu.Lock()
	calls := append([]string(nil), rpc.snapCalls...)
	rpc.mu.Unlock()
	for _, call := range calls {
		if call == "" {
			t.Fatalf("a snapshot was requested without a project key: %v", calls)
		}
	}
}

func TestWhiteboardGUITwoRapidSendsWhileTheFirstIsBlocked(t *testing.T) {
	a := whiteboardTestApp(t)
	rpc, queue := whiteboardGUIFixture(t, a)
	gate := make(chan struct{})
	rpc.mu.Lock()
	rpc.sendGate = gate
	rpc.snapshot = remote.MainGroupSnapshotResult{ProjectID: "p1"}
	rpc.mu.Unlock()

	state := wbState(a)
	state.draft = "第一条"
	a.sendWhiteboardMainGroup()
	if state.draft != "" {
		t.Fatalf("first draft not cleared: %q", state.draft)
	}
	state.draft = "第二条"
	a.sendWhiteboardMainGroup()
	if state.draft != "" {
		t.Fatalf("second draft not cleared: %q", state.draft)
	}

	var sent []remote.MainGroupSendParams
	for len(sent) < 2 {
		select {
		case params := <-rpc.sent:
			sent = append(sent, params)
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d sends reached the host while the first was blocked", len(sent))
		}
	}
	byText := make(map[string]remote.MainGroupSendParams)
	for _, params := range sent {
		byText[params.Text] = params
	}
	first, okFirst := byText["第一条"]
	second, okSecond := byText["第二条"]
	if !okFirst || !okSecond || first.ID == second.ID {
		t.Fatalf("rapid sends = %+v", sent)
	}
	for _, params := range sent {
		if params.ProjectID != "p1" {
			t.Fatalf("send left its project: %+v", params)
		}
	}

	close(gate)
	waitGroupPredicate(t, queue, func() bool {
		pending := a.group.pending["p1"]
		return len(pending) == 2 && pending[0].State == maingroup.StateQueued &&
			pending[1].State == maingroup.StateQueued
	})
}

func TestWhiteboardProjectKeyOutranksABackgroundChatSelection(t *testing.T) {
	a := whiteboardTestApp(t)
	rpc, queue := whiteboardGUIFixture(t, a)
	rpc.mu.Lock()
	rpc.snapshot = remote.MainGroupSnapshotResult{ProjectID: "p1", Entries: []remote.MainGroupEntry{{
		ID: "m1", CreatedMS: 1000, Kind: "user", Text: "白板仍在项目一",
		ProjectID: "p1", BotID: "p1", BotName: "jijm-host",
	}}}
	rpc.mu.Unlock()
	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool { return len(a.mainGroupItemsFor("p1")) == 1 })

	// A background chat from another project moves the legacy selection, but
	// the whiteboard's own key must keep the view, the target and the RPC on
	// project one.
	a.selectedProjectID = "p2"
	state := wbState(a)
	state.draft = "只发给项目一"
	a.sendWhiteboardMainGroup()
	select {
	case params := <-rpc.sent:
		if params.ProjectID != "p1" {
			t.Fatalf("send followed the background selection: %+v", params)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("send never reached the host")
	}
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if !tt.HasText("白板仍在项目一") {
		t.Fatalf("background selection moved the feed: %q", tt.Texts())
	}
}

func TestWhiteboardGUIExplainsAnOlderHost(t *testing.T) {
	a := whiteboardTestApp(t)
	rpc, queue := whiteboardGUIFixture(t, a)
	rpc.mu.Lock()
	rpc.snapErr = &remote.ProtocolError{Code: "unsupported", Message: "main-group.snapshot"}
	rpc.mu.Unlock()
	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool { return a.group.err != "" })
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if !tt.HasText("本机 host 版本过旧，不支持项目主群组；请更新 host 后重试") {
		t.Fatalf("older-host reason missing: %q", tt.Texts())
	}
}

func TestWhiteboardGUIMemoryOutcomeIsVisible(t *testing.T) {
	a := whiteboardTestApp(t)
	rpc, queue := whiteboardGUIFixture(t, a)
	rpc.mu.Lock()
	rpc.snapshot = remote.MainGroupSnapshotResult{ProjectID: "p1", Entries: []remote.MainGroupEntry{{
		ID: "m1", CreatedMS: 1000, Kind: "user", Text: "记住这条",
		ProjectID: "p1", BotID: "p1", BotName: "jijm-host",
		MemoryScope: "project", MemoryState: maingroup.MemoryFailed,
		MemoryError: "该 Bot 不能写入这个范围的记忆",
	}}}
	rpc.mu.Unlock()
	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool { return len(a.mainGroupItemsFor("p1")) == 1 })
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if !tt.HasText("记忆：Bot 私有 · 写入失败 · 该 Bot 不能写入这个范围的记忆") {
		t.Fatalf("failed memory missing: %q", tt.Texts())
	}

	rpc.mu.Lock()
	rpc.snapshot = remote.MainGroupSnapshotResult{ProjectID: "p1", Entries: []remote.MainGroupEntry{{
		ID: "m1", CreatedMS: 1000, Kind: "user", Text: "记住这条",
		ProjectID: "p1", BotID: "p1", BotName: "jijm-host",
		MemoryScope: "project", MemoryState: maingroup.MemoryCommitted,
	}}}
	rpc.mu.Unlock()
	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool {
		items := a.mainGroupItemsFor("p1")
		return len(items) == 1 && items[0].MemoryState == maingroup.MemoryCommitted
	})
	tt.Frame()
	if !tt.HasText("记忆：Bot 私有 · 已写入") {
		t.Fatalf("committed memory missing: %q", tt.Texts())
	}
}

func TestWhiteboardCommandAliasesAndRealizableRoutes(t *testing.T) {
	cases := map[string]string{
		"/g": "git-history", "/git": "git-history", "/history": "git-history",
		"/v": "visit", "/task": "visit", "/f": "files", "/file": "files",
		"/t": "term", "/shell": "term", "/p": "project", "/proj": "project",
		"/h": "home", "/main": "home", "/?": "help", "/bot": "create-bot",
	}
	for draft, want := range cases {
		name, _, ok := parseWhiteboardCommand(draft)
		if !ok || name != want {
			t.Fatalf("%s resolved to %q, ok=%v, want %q", draft, name, ok, want)
		}
	}

	a := whiteboardTestApp(t)
	installWhiteboardFeed(t, a, "p1", nil)
	installWhiteboardFeed(t, a, "p2", nil)
	a.setWhiteboardDraft("/project p2")
	a.submitWhiteboardDraft()
	if a.whiteboardProjectID() != "p2" {
		t.Fatalf("/project did not switch: %q", a.whiteboardProjectID())
	}
	if a.whiteboardDraftValue() != "" {
		t.Fatalf("/project left its command in the draft: %q", a.whiteboardDraftValue())
	}

	a.setWhiteboardDraft("/help")
	a.submitWhiteboardDraft()
	if !a.whiteboard.palette.open || a.whiteboard.palette.mode != whiteboardPaletteHelp {
		t.Fatalf("/help palette = %+v", a.whiteboard.palette)
	}
	if len(a.whiteboard.palette.rows) != len(whiteboardCommandSpecs) {
		t.Fatalf("/help rows = %d", len(a.whiteboard.palette.rows))
	}
	tt := whiteboardTestFrame(t, a, 1200, 800)
	for _, want := range []string{"创建 Bot", "打开任务", "Git 历史", "终端", "文件", "切换项目", "回到主群", "命令帮助"} {
		if !tt.HasText(want) {
			t.Fatalf("/help missing %q: %q", want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	a.setWhiteboardDraft("/home")
	if !a.runWhiteboardCommand("home", "") {
		t.Fatal("/home failed")
	}
	if a.whiteboardProject().layout.inVisit() || len(a.whiteboardProject().layout.openTools()) != 0 {
		t.Fatalf("/home left a layer open: %+v", a.whiteboardProject().layout.openTools())
	}
}

func TestWhiteboardDrilldownKeysAndPinnedTargets(t *testing.T) {
	a := whiteboardTestApp(t)
	aChat, _ := whiteboardProjectChats(a)
	installWhiteboardFeed(t, a, "p1", nil)

	a.setWhiteboardDraft("/visit ")
	tt := whiteboardTestFrame(t, a, 1200, 800)
	if !a.whiteboard.palette.open || a.whiteboard.palette.mode != whiteboardPaletteVisits {
		t.Fatalf("visit drilldown = %+v", a.whiteboard.palette)
	}
	found := false
	for _, candidate := range a.whiteboard.palette.visits {
		if candidate.chatID == aChat.meta.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("visit drilldown omitted the project chat: %+v", a.whiteboard.palette.visits)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.whiteboard.palette.open || a.whiteboardDraftValue() != "/visit " {
		t.Fatalf("dismissed drilldown: open=%v draft=%q", a.whiteboard.palette.open, a.whiteboardDraftValue())
	}

	files := &whiteboardTestFiles{reads: map[string]host.FilesReadResult{
		"dir/a.go": {Text: "one\n"},
	}}
	target, ok := whiteboardFilesTargetFromInput(files, host.ProjectRef{ProjectID: "p1", Cwd: "/repo-a"}, "local", "/repo-a", "dir/a.go")
	if !ok {
		t.Fatal("files target failed")
	}
	state := wbState(a)
	tool, ok := state.tools.openFiles(target)
	if !ok {
		t.Fatal("open files failed")
	}
	state.layout.openTool(tool)
	if !a.switchWhiteboardProject("p2") {
		t.Fatal("switch failed")
	}
	if entry := state.tools.files[tool.Target]; entry == nil || entry.target.ProjectID != "p1" ||
		entry.target.Root != "/repo-a" {
		t.Fatalf("pinned files target moved: %+v", entry)
	}
}

func TestWhiteboardFileDrilldownReadsThroughCapturedHost(t *testing.T) {
	a := whiteboardTestApp(t)
	queue := &guiGroupQueue{}
	a.post = queue.post
	files := &whiteboardListingFiles{entries: map[string][]host.FileEntry{
		"":        {{Name: "dir", Path: "dir", Dir: true}},
		"dir":     {{Name: "a.go", Path: "dir/a.go"}},
		"dir/sub": {},
	}}
	a.whiteboard.palette = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteFiles, filesHost: files,
		filesRef: host.ProjectRef{ProjectID: "p1", Cwd: "/repo-a"},
	}
	a.startWhiteboardFileList("dir/a")
	waitGroupPredicate(t, queue, func() bool { return !a.whiteboard.palette.filesLoading })
	if len(a.whiteboard.palette.files) != 1 || a.whiteboard.palette.files[0].path != "dir/a.go" {
		t.Fatalf("drilldown rows = %+v", a.whiteboard.palette.files)
	}
	a.whiteboard.palette.cursor = 0
	a.chooseWhiteboardFile()
	if tool, ok := whiteboardHasTool(a, whiteboardToolFiles); !ok ||
		stateToolProject(a, tool) != "p1" {
		t.Fatalf("chosen file tool = %+v", tool)
	}
}

func stateToolProject(a *App, tool whiteboardTool) string {
	entry := wbState(a).tools.files[tool.Target]
	if entry == nil {
		return ""
	}
	return entry.target.ProjectID
}

type whiteboardListingFiles struct {
	host.Files
	entries map[string][]host.FileEntry
}

func (f *whiteboardListingFiles) List(_ context.Context, _ host.ProjectRef, dir string) (host.FilesListResult, error) {
	return host.FilesListResult{Path: dir, Entries: f.entries[dir]}, nil
}

func TestNewDesktopStartsOnTheHostBackedWhiteboard(t *testing.T) {
	settingsFile(t)
	a := NewDesktop("", true)
	if !a.whiteboard.active {
		t.Fatal("the desktop did not open on the whiteboard")
	}
	if !a.guiClient {
		t.Fatal("the bundled desktop is not the GUI replica")
	}
	if a.mainGroupServiceFor("p1") != nil {
		t.Fatal("the GUI replica opened an in-process group service")
	}
}

// --- fixtures -------------------------------------------------------------

type focusableTermScreen struct {
	*fakeTermScreen
}

func (s *focusableTermScreen) View(c *ui.Context) ui.Element {
	return ui.Box(c).Fill().Focusable().Label("fake focusable terminal")
}

type blockingWhiteboardGit struct {
	whiteboardTestGit
	started chan struct{}
	release chan struct{}
}

func (g *blockingWhiteboardGit) Status(context.Context, host.ProjectRef, string, int) (host.StatusResult, error) {
	select {
	case <-g.started:
	default:
		close(g.started)
	}
	<-g.release
	return g.whiteboardTestGit.status, nil
}

func hostStatus(branch string) host.StatusResult {
	return host.StatusResult{Branch: branch}
}

func hostRef(projectID, cwd string) host.ProjectRef {
	return host.ProjectRef{ProjectID: projectID, Cwd: cwd}
}
