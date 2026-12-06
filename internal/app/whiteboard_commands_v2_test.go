package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/maingroup"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

type whiteboardFailMemory struct{}

func (whiteboardFailMemory) Remember(maingroup.Context, maingroup.Item, string) (string, error) {
	return "", errors.New("记忆服务不可用")
}

func whiteboardV2Chat(t *testing.T, title, projectID, botID string, items ...ChatItem) *chatState {
	t.Helper()
	chat := newChatState(title, projectID)
	chat.meta.BotID = botID
	chat.items = append(chat.items, items...)
	chat.itemsRev++
	return chat
}

func whiteboardV2PendingPermission() ChatItem {
	return ChatItem{ID: "perm-" + newChatID(), Kind: ChatPermission, PermissionState: permissionPending}
}

func whiteboardV2User(text string) ChatItem {
	return ChatItem{ID: "u-" + newChatID(), Kind: ChatUser, Text: text}
}

func whiteboardV2Assistant(text string) ChatItem {
	return ChatItem{ID: "a-" + newChatID(), Kind: ChatAssistant, Text: text}
}

func whiteboardV2RememberService(t *testing.T, a *App, projectID string,
	mem maingroup.MemoryPort) (*maingroup.Service, *appGroupDelivery, *appGroupStore) {
	t.Helper()
	store := newAppGroupStore()
	delivery := newAppGroupDelivery()
	svc, err := maingroup.Open(maingroup.Config{
		WorkspaceID: "ws", ProjectID: projectID, DeviceID: "dev",
		Store: store, Delivery: delivery, Memory: mem, Dispatch: true,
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
	return svc, delivery, store
}

func whiteboardV2Memory(t *testing.T) *memory.Store {
	t.Helper()
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func whiteboardV2WriteMemory(t *testing.T, store *memory.Store, entry memory.Entry) memory.Entry {
	t.Helper()
	written, err := store.WriteEntry(entry)
	if err != nil {
		t.Fatal(err)
	}
	return written
}

func TestWhiteboardCommandV2Registry(t *testing.T) {
	cases := map[string]string{
		"/tasks": "tasks", "/task-list": "tasks", "/search": "search", "/find": "search",
		"/changes": "changes", "/diff": "changes", "/memory": "memory", "/mem": "memory",
		"/remember": "remember", "/memorize": "remember",
	}
	for draft, want := range cases {
		name, _, ok := parseWhiteboardCommand(draft)
		if !ok || name != want {
			t.Fatalf("%s = %q ok=%v, want %q", draft, name, ok, want)
		}
	}
	for _, spec := range whiteboardCommandSpecs {
		switch spec.name {
		case "tasks", "search", "changes", "memory", "remember":
		default:
			continue
		}
		if spec.usage == "" || spec.hint == "" {
			t.Fatalf("%s lost its usage or hint", spec.name)
		}
	}

	a := whiteboardTestApp(t)
	installWhiteboardFeed(t, a, "p1", nil)
	a.setWhiteboardDraft("/tasks")
	if !a.runWhiteboardCommand("tasks", "") {
		t.Fatalf("bare /tasks did not open its picker: %s", a.whiteboard.commandError)
	}
	if !a.whiteboard.palette.open || a.whiteboard.palette.mode != whiteboardPaletteTasks {
		t.Fatalf("/tasks palette = %+v", a.whiteboard.palette)
	}
}

func TestWhiteboardTasksUseProjectBoardAndSource(t *testing.T) {
	a := whiteboardTestApp(t)
	waiting := whiteboardV2Chat(t, "发布", "p1", "p1",
		whiteboardV2User("把发布说明写一下"), whiteboardV2PendingPermission(),
		ChatItem{ID: "row-1", Kind: ChatAssistant, Text: "等你批准后继续"})
	running := whiteboardV2Chat(t, "回归", "p1", "p1", whiteboardV2User("跑回归"))
	running.orchWorking = true
	done := whiteboardV2Chat(t, "文档", "p1", "p1",
		whiteboardV2User("写文档"), whiteboardV2Assistant("写好了"))
	otherProject := whiteboardV2Chat(t, "发布", "p2", "p2",
		whiteboardV2User("另一个项目"), whiteboardV2PendingPermission())
	a.chats = append(a.chats, waiting, running, done, otherProject)
	installWhiteboardFeed(t, a, "p1", []maingroup.Item{{
		ID: "m1", Kind: maingroup.ItemKindReply, Text: "审阅中", ChatID: waiting.meta.ID,
		ChatTitle: waiting.meta.Title, RowID: "row-1", State: maingroup.StateDone,
	}})

	if !a.runWhiteboardCommand("tasks", "") {
		t.Fatalf("/tasks failed: %s", a.whiteboard.commandError)
	}
	p := a.whiteboard.palette
	if p.mode != whiteboardPaletteTasks || p.taskFilter != whiteboardTaskFilterWaiting {
		t.Fatalf("default task picker = mode %v filter %q", p.mode, p.taskFilter)
	}
	if len(p.tasks) != 1 || p.tasks[0].chatID != waiting.meta.ID {
		t.Fatalf("waiting tasks = %+v", p.tasks)
	}
	if p.tasks[0].source != "row-1" {
		t.Fatalf("source row = %q", p.tasks[0].source)
	}
	for _, candidate := range p.tasks {
		if candidate.chatID == otherProject.meta.ID {
			t.Fatal("another project's same-named task leaked")
		}
	}
	if !a.openWhiteboardTasks("p1", whiteboardTaskFilterRunning) {
		t.Fatal("running filter failed")
	}
	if got := a.whiteboard.palette.tasks; len(got) != 1 || got[0].chatID != running.meta.ID {
		t.Fatalf("running tasks = %+v", got)
	}
	if !a.openWhiteboardTasks("p1", whiteboardTaskFilterDone) {
		t.Fatal("done filter failed")
	}
	if got := a.whiteboard.palette.tasks; len(got) != 1 || got[0].chatID != done.meta.ID {
		t.Fatalf("done tasks = %+v", got)
	}

	if !a.openWhiteboardTasks("p1", whiteboardTaskFilterWaiting) {
		t.Fatal("waiting filter failed")
	}
	a.whiteboard.palette.cursor = 0
	a.chooseWhiteboardTask()
	if got := a.whiteboardProject().layout.chatID(); got != waiting.meta.ID {
		t.Fatalf("task visit = %q, want %q", got, waiting.meta.ID)
	}
	if a.draft != "" {
		t.Fatalf("opening a task changed its draft: %q", a.draft)
	}

	if !a.switchWhiteboardProject("p2") {
		t.Fatal("project switch failed")
	}
	if !a.runWhiteboardCommand("tasks", "") {
		t.Fatalf("p2 /tasks failed: %s", a.whiteboard.commandError)
	}
	if got := a.whiteboard.palette.tasks; len(got) != 1 || got[0].chatID != otherProject.meta.ID {
		t.Fatalf("p2 tasks = %+v", got)
	}
}

func TestWhiteboardSearchFindsPersistedProjectHistory(t *testing.T) {
	a := whiteboardTestApp(t)
	if a.localDocs == nil {
		a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	}
	first := newChatState("甲任务", "p1")
	second := newChatState("乙任务", "p2")
	a.chats = append(a.chats, first, second)
	if _, err := a.localDocs.AppendChatItem(first.meta.ID, core.ChatItem{
		Kind: core.ChatAssistant, Text: "发布说明需要补齐 alpha", Time: time.Unix(1000, 0),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.localDocs.AppendChatItem(second.meta.ID, core.ChatItem{
		Kind: core.ChatAssistant, Text: "另一个项目的 alpha", Time: time.Unix(2000, 0),
	}); err != nil {
		t.Fatal(err)
	}
	installWhiteboardFeed(t, a, "p1", []maingroup.Item{{
		ID: "m-old", Kind: maingroup.ItemKindUser, Text: "主群组里的 alpha 结论",
		Time: time.Unix(1500, 0), State: maingroup.StateRecorded,
	}})
	oldDelay := whiteboardSearchDebounce
	whiteboardSearchDebounce = 0
	defer func() { whiteboardSearchDebounce = oldDelay }()
	queue := &guiGroupQueue{}
	a.post = queue.post
	if !a.runWhiteboardCommand("search", "alpha") {
		t.Fatalf("/search failed: %s", a.whiteboard.commandError)
	}
	waitGroupPredicate(t, queue, func() bool {
		return !a.whiteboard.palette.searchLoading && len(a.whiteboard.palette.searchHits) > 0
	})
	p := &a.whiteboard.palette
	if len(p.searchHits) != 2 {
		t.Fatalf("search hits = %+v", p.searchHits)
	}
	mainHits, chatHits := 0, 0
	for _, hit := range p.searchHits {
		switch {
		case hit.main:
			mainHits++
			if hit.mainItem.ID != "m-old" {
				t.Fatalf("main hit = %+v", hit.mainItem)
			}
		default:
			chatHits++
			if hit.chatID != first.meta.ID {
				t.Fatalf("cross-project hit = %+v", hit)
			}
		}
	}
	if mainHits != 1 || chatHits != 1 {
		t.Fatalf("hit scopes = main %d chat %d", mainHits, chatHits)
	}
	if p.searchNote != "范围：当前项目主群组与任务历史" {
		t.Fatalf("scope note = %q", p.searchNote)
	}

	p.cursor = -1
	for i, hit := range p.searchHits {
		if !hit.main && hit.chatID == first.meta.ID {
			p.cursor = i
			break
		}
	}
	if p.cursor < 0 {
		t.Fatal("source chat hit missing")
	}
	a.chooseWhiteboardSearch()
	if a.activeChatID != first.meta.ID || a.whiteboardProject().layout.chatID() != first.meta.ID {
		t.Fatalf("search did not open the source chat: active=%v layout=%q",
			a.activeChatID == first.meta.ID, a.whiteboardProject().layout.chatID())
	}
}

func TestWhiteboardSearchDiscardsLateAndForeignResults(t *testing.T) {
	a := whiteboardTestApp(t)
	p := &a.whiteboard.palette
	*p = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteSearch, searchSeq: 2,
		searchProject: "p1", searchQuery: "alpha", searchLoading: true,
	}
	hit := whiteboardSearchHit{key: "late", main: true, itemID: "m1"}
	a.applyWhiteboardSearch(1, "p1", "alpha", whiteboardSearchData{hits: []whiteboardSearchHit{hit}})
	if len(p.searchHits) != 0 || !p.searchLoading {
		t.Fatalf("older sequence landed: %+v loading=%v", p.searchHits, p.searchLoading)
	}
	a.applyWhiteboardSearch(2, "p2", "alpha", whiteboardSearchData{hits: []whiteboardSearchHit{hit}})
	if len(p.searchHits) != 0 || !p.searchLoading {
		t.Fatalf("foreign project landed: %+v loading=%v", p.searchHits, p.searchLoading)
	}
	a.applyWhiteboardSearch(2, "p1", "beta", whiteboardSearchData{hits: []whiteboardSearchHit{hit}})
	if len(p.searchHits) != 0 || !p.searchLoading {
		t.Fatalf("stale query landed: %+v loading=%v", p.searchHits, p.searchLoading)
	}
	a.applyWhiteboardSearch(2, "p1", "alpha", whiteboardSearchData{hits: []whiteboardSearchHit{hit}})
	if len(p.searchHits) != 1 || p.searchLoading {
		t.Fatalf("current result missing: %+v loading=%v", p.searchHits, p.searchLoading)
	}
}

func TestWhiteboardSearchBoundsOlderMainGroupPages(t *testing.T) {
	a := whiteboardTestApp(t)
	rpc, queue := whiteboardGUIFixture(t, a)
	oldDelay := whiteboardSearchDebounce
	whiteboardSearchDebounce = 0
	defer func() { whiteboardSearchDebounce = oldDelay }()
	rpc.mu.Lock()
	rpc.pages = map[int64]remote.MainGroupSnapshotResult{
		0: {
			ProjectID: "p1", Truncated: true, OldestCreatedMS: 2000,
			Entries: []remote.MainGroupEntry{{
				ID: "m2", CreatedMS: 2000, Kind: "user", Text: "最近的消息",
				ProjectID: "p1", State: maingroup.StateRecorded,
			}},
		},
		2000: {
			ProjectID: "p1",
			Entries: []remote.MainGroupEntry{{
				ID: "m1", CreatedMS: 1000, Kind: "user", Text: "更早的 alpha 结论",
				ProjectID: "p1", State: maingroup.StateRecorded,
			}},
		},
		1001: {
			ProjectID: "p1",
			Entries: []remote.MainGroupEntry{{
				ID: "m1", CreatedMS: 1000, Kind: "user", Text: "更早的 alpha 结论",
				ProjectID: "p1", State: maingroup.StateRecorded,
			}},
		},
	}
	rpc.mu.Unlock()
	if !a.runWhiteboardCommand("search", "alpha") {
		t.Fatalf("/search failed: %s", a.whiteboard.commandError)
	}
	waitGroupPredicate(t, queue, func() bool {
		return !a.whiteboard.palette.searchLoading && len(a.whiteboard.palette.searchHits) > 0
	})
	p := &a.whiteboard.palette
	if len(p.searchHits) != 1 || !p.searchHits[0].main || p.searchHits[0].itemID != "m1" {
		t.Fatalf("older main-group hit = %+v", p.searchHits)
	}
	p.cursor = 0
	a.chooseWhiteboardSearch()
	waitGroupPredicate(t, queue, func() bool {
		for _, item := range a.mainGroupItemsFor("p1") {
			if item.ID == "m1" {
				return true
			}
		}
		return false
	})
	if got := a.whiteboardProject().anchorItem; got != "m1" {
		t.Fatalf("anchored row = %q", got)
	}
}

func TestWhiteboardChangesResolveOnlyRealTaskRepos(t *testing.T) {
	a := whiteboardTestApp(t)
	task := whiteboardV2Chat(t, "发布任务", "p1", "p1", whiteboardV2User("做发布"))
	unassociated := whiteboardV2Chat(t, "未关联任务", "p1", "p1", whiteboardV2User("做点什么"))
	a.chats = append(a.chats, task, unassociated)
	a.runs = []Run{{
		ID: "run-1", ChatID: task.meta.ID, Project: "p1", Host: "local",
		Cwd: "/repo-a/wt", State: "live", Status: "working",
	}}
	if !a.runWhiteboardCommand("changes", "发布任务") {
		t.Fatalf("/changes task failed: %s", a.whiteboard.commandError)
	}
	tool, ok := whiteboardHasTool(a, whiteboardToolGit)
	if !ok {
		t.Fatal("changes tool missing")
	}
	state := a.whiteboardProject().tools.git[tool.Target]
	if state == nil || state.target.ProjectID != "p1" || state.target.Repo != "/repo-a/wt" ||
		state.target.Cwd != "/repo-a/wt" {
		t.Fatalf("captured changes target = %+v", state)
	}
	if state.historyTab || !state.changesFirst {
		t.Fatalf("changes did not start on the working tree: history=%v first=%v",
			state.historyTab, state.changesFirst)
	}
	if !a.switchWhiteboardProject("p2") {
		t.Fatal("project switch failed")
	}
	if state.target.ProjectID != "p1" || state.target.Repo != "/repo-a/wt" {
		t.Fatalf("captured target retargeted: %+v", state.target)
	}
	if _, ok := whiteboardHasTool(a, whiteboardToolGit); ok {
		t.Fatal("p1 changes rendered in p2")
	}
	if !a.switchWhiteboardProject("p1") {
		t.Fatal("switch back failed")
	}
	a.runs = []Run{{
		ID: "run-1", ChatID: task.meta.ID, Project: "p1", Host: "local",
		Cwd: "/repo-a/wt", State: "live", Status: "working",
	}}

	a.setWhiteboardDraft("/changes 未关联任务")
	a.submitWhiteboardDraft()
	if a.whiteboard.commandError == "" {
		t.Fatal("an unassociated task silently resolved to the current worktree")
	}
	if a.whiteboardDraftValue() != "/changes 未关联任务" {
		t.Fatalf("failed /changes lost its input: %q", a.whiteboardDraftValue())
	}
	if len(a.runs) != 1 || !MatchRun(a.projects[0], a.runs[0]) ||
		!samePath(a.runs[0].Cwd, "/repo-a/wt") {
		t.Fatalf("run association = %+v", a.runs)
	}
	if _, ok := a.whiteboardAssociatedRepo(a.projects[0], "/repo-a/wt"); !ok {
		t.Fatal("associated repo was not recognised")
	}
	if !a.runWhiteboardCommand("changes", "/repo-a/wt") {
		t.Fatalf("/changes explicit repo failed: %s", a.whiteboard.commandError)
	}
	repoTool, _ := whiteboardHasTool(a, whiteboardToolGit)
	repoState := a.whiteboardProject().tools.git[repoTool.Target]
	if repoState == nil || repoState.target.Repo != "/repo-a/wt" {
		t.Fatalf("explicit repo target = %+v", repoState)
	}
}

func TestWhiteboardMemoryIsProjectScopedAndSourceAware(t *testing.T) {
	settingsFile(t)
	a := whiteboardTestApp(t)
	source := whiteboardV2Chat(t, "来源任务", "p1", "p1", whiteboardV2Assistant("已经发布"))
	foreign := whiteboardV2Chat(t, "外部任务", "p2", "p2")
	a.chats = append(a.chats, source, foreign)
	installWhiteboardFeed(t, a, "p1", []maingroup.Item{{
		ID: "m-src", Kind: maingroup.ItemKindReply, Text: "已经发布",
		ChatID: source.meta.ID, RowID: "row-1", State: maingroup.StateDone,
	}})
	store := whiteboardV2Memory(t)
	whiteboardV2WriteMemory(t, store, memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", BotID: "p1",
		Kind: memory.KindNote, Body: "p1 私有的发布关键字", Source: "chat/" + source.meta.ID + " turn 1",
		Confidence: memory.ConfidenceExplicit,
	})
	whiteboardV2WriteMemory(t, store, memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", BotID: "review-a",
		Kind: memory.KindNote, Body: "review 的发布关键字", Source: "manual",
		Confidence: memory.ConfidenceExplicit,
	})
	whiteboardV2WriteMemory(t, store, memory.Entry{
		Scope: memory.ScopeProjectShared, ProjectID: "p1",
		Kind: memory.KindDecision, Body: "项目共享的发布关键字", Source: "chat/" + source.meta.ID + " turn 2",
		Confidence: memory.ConfidenceExplicit,
	})
	whiteboardV2WriteMemory(t, store, memory.Entry{
		Scope: memory.ScopeGlobal, Kind: memory.KindInstruction,
		Body: "全局发布关键字", Source: "chat/global turn 1",
		Confidence: memory.ConfidenceExplicit,
	})
	whiteboardV2WriteMemory(t, store, memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p2", BotID: "p2",
		Kind: memory.KindNote, Body: "p2 的发布关键字", Source: "chat/" + foreign.meta.ID + " turn 1",
		Confidence: memory.ConfidenceExplicit,
	})

	if !a.runWhiteboardCommand("memory", "") {
		t.Fatalf("/memory failed: %s", a.whiteboard.commandError)
	}
	if a.whiteboard.palette.mode != whiteboardPaletteMemoryBots {
		t.Fatalf("multiple bots did not open a picker: %+v", a.whiteboard.palette.mode)
	}
	for _, bot := range a.whiteboard.palette.memoryBots {
		if bot.Key() == "p2" {
			t.Fatal("p2 bot leaked into p1 memory picker")
		}
	}
	a.whiteboard.palette.cursor = 0
	a.chooseWhiteboardMemoryBot()
	memoryPalette := a.whiteboard.palette
	if memoryPalette.mode != whiteboardPaletteMemory || len(memoryPalette.memoryRows) == 0 {
		t.Fatalf("memory rows = %+v", memoryPalette)
	}
	for _, row := range memoryPalette.memoryRows {
		if strings.Contains(row.body, "p2 的") || strings.Contains(row.body, "全局") {
			t.Fatalf("out-of-scope memory leaked: %+v", row)
		}
	}
	if !a.runWhiteboardCommand("memory", "发布关键字") {
		t.Fatalf("/memory keyword failed: %s", a.whiteboard.commandError)
	}
	rows := a.whiteboard.palette.memoryRows
	if len(rows) != 3 {
		t.Fatalf("project keyword rows = %+v", rows)
	}
	shared := 0
	for _, row := range rows {
		if strings.Contains(row.body, "p2 的") || strings.Contains(row.body, "全局") {
			t.Fatalf("cross-project or global memory leaked: %+v", row)
		}
		if row.scopeLabel == "项目共享 · jijm" {
			shared++
			if row.source == "" {
				t.Fatal("shared memory lost its source")
			}
		}
	}
	if shared != 1 {
		t.Fatalf("shared rows = %d, rows %+v", shared, rows)
	}
	if !a.runWhiteboardCommand("memory", "@review 发布关键字") {
		t.Fatalf("/memory @Bot failed: %s", a.whiteboard.commandError)
	}
	for _, row := range a.whiteboard.palette.memoryRows {
		if row.botKey != "review-a" && row.scopeLabel != "项目共享 · jijm" {
			t.Fatalf("@Bot returned another bot's memory: %+v", row)
		}
	}

	if !a.runWhiteboardCommand("memory", "p1 私有的发布关键字") {
		t.Fatalf("source memory lookup failed: %s", a.whiteboard.commandError)
	}
	a.whiteboard.palette.cursor = 0
	a.chooseWhiteboardMemory()
	if got := a.whiteboardProject().layout.chatID(); got != source.meta.ID {
		t.Fatalf("memory source opened %q, want %q", got, source.meta.ID)
	}

	whiteboardV2WriteMemory(t, store, memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", BotID: "p1",
		Kind: memory.KindNote, Body: "外部来源关键字", Source: "chat/" + foreign.meta.ID + " turn 1",
		Confidence: memory.ConfidenceExplicit,
	})
	if !a.runWhiteboardCommand("memory", "外部来源关键字") {
		t.Fatalf("foreign source lookup failed: %s", a.whiteboard.commandError)
	}
	a.whiteboard.palette.cursor = 0
	a.chooseWhiteboardMemory()
	if a.whiteboard.palette.memoryNotice == "" {
		t.Fatal("a cross-project source was not labelled unavailable")
	}
	if got := a.whiteboardProject().layout.chatID(); got == foreign.meta.ID {
		t.Fatal("a cross-project memory source was opened")
	}
}

func TestWhiteboardRememberWritesDurableNoteAndKeepsTheBarrier(t *testing.T) {
	settingsFile(t)
	a := whiteboardTestApp(t)
	a.post = func(fn func()) { fn() }
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	svc, delivery, _ := whiteboardV2RememberService(t, a, "p1", appMainGroupMemory{a: a})
	target := maingroup.Target{ProjectID: "p1", BotID: "p1"}

	if !a.runWhiteboardCommand("remember", "记住发布用中文") {
		t.Fatalf("/remember failed: %s", a.whiteboard.commandError)
	}
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteRemember || p.rememberBotKey != "" {
		t.Fatalf("remember picker = mode %v bot %q", p.mode, p.rememberBotKey)
	}
	for _, row := range p.rememberRows {
		if row.kind == whiteboardRememberKindSave && !row.disabled {
			t.Fatal("save was enabled before a Bot was selected")
		}
	}
	if row := whiteboardRememberRowAt(p, whiteboardRememberKindBot, "p1"); row < 0 {
		t.Fatal("primary Bot row missing")
	} else {
		p.cursor = row
		a.chooseWhiteboardRemember()
	}
	if p.rememberBotKey != "p1" {
		t.Fatalf("selected bot = %q", p.rememberBotKey)
	}
	if row := whiteboardRememberRowAt(p, whiteboardRememberKindScope, whiteboardRememberScopeShared); row < 0 {
		t.Fatal("shared scope row missing")
	} else {
		p.cursor = row
		a.chooseWhiteboardRemember()
	}
	if p.rememberScope != whiteboardRememberScopeShared {
		t.Fatalf("selected scope = %q", p.rememberScope)
	}
	if row := whiteboardRememberRowAt(p, whiteboardRememberKindSave, ""); row < 0 {
		t.Fatal("save row missing")
	} else {
		p.cursor = row
		a.chooseWhiteboardRemember()
	}
	if a.whiteboard.palette.open {
		t.Fatal("remember palette stayed open after a successful save")
	}
	items := svc.Items()
	if len(items) != 1 {
		t.Fatalf("remember note items = %+v", items)
	}
	item := items[0]
	if item.Text != "记住发布用中文" || item.Kind != maingroup.ItemKindUser ||
		item.State != maingroup.StateRecorded || item.MemoryScope != string(memory.ScopeProjectShared) ||
		item.MemoryState != maingroup.MemoryCommitted || item.MemoryID == "" {
		t.Fatalf("remember note = %+v", item)
	}
	if item.Target.ProjectID != "p1" || item.Target.BotID != "p1" {
		t.Fatalf("remember target = %+v", item.Target)
	}
	if calls := delivery.callList(); len(calls) != 0 {
		t.Fatalf("remember note was delivered as a prompt: %v", calls)
	}
	store := whiteboardV2Memory(t)
	entries, err := store.ListEntries(memory.ScopeProjectShared, "p1", "")
	if err != nil {
		t.Fatal(err)
	}
	wantSource := "maingroup/" + a.localDocs.WorkspaceID() + "/p1/" + item.ID
	if len(entries) != 1 || entries[0].Body != "记住发布用中文" ||
		entries[0].Source != wantSource {
		t.Fatalf("remember memory = %+v, want source %q", entries, wantSource)
	}

	if _, err := svc.SubmitID("task-after", "后续任务", &target); err != nil {
		t.Fatal(err)
	}
	got, ok := svc.Item("task-after")
	if !ok || got.State != maingroup.StateQueued {
		t.Fatalf("task behind a committed remember = %+v", got)
	}
	if calls := delivery.callList(); len(calls) != 1 || calls[0] != "task-after" {
		t.Fatalf("delivery calls = %v", calls)
	}
}

func whiteboardRememberRowAt(p *whiteboardPaletteState, kind, value string) int {
	for i, row := range p.rememberRows {
		switch kind {
		case whiteboardRememberKindBot:
			if row.kind == kind && row.botKey == value {
				return i
			}
		case whiteboardRememberKindScope:
			if row.kind == kind && row.scope == value {
				return i
			}
		default:
			if row.kind == kind {
				return i
			}
		}
	}
	return -1
}

func TestWhiteboardRememberFailureBlocksFollowingTask(t *testing.T) {
	settingsFile(t)
	a := whiteboardTestApp(t)
	a.post = func(fn func()) { fn() }
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	svc, delivery, _ := whiteboardV2RememberService(t, a, "p1", whiteboardFailMemory{})
	target := maingroup.Target{ProjectID: "p1", BotID: "p1"}
	if !a.runWhiteboardCommand("remember", "这条会失败") {
		t.Fatalf("/remember failed: %s", a.whiteboard.commandError)
	}
	p := &a.whiteboard.palette
	p.cursor = whiteboardRememberRowAt(p, whiteboardRememberKindBot, "p1")
	a.chooseWhiteboardRemember()
	p.cursor = whiteboardRememberRowAt(p, whiteboardRememberKindSave, "")
	a.chooseWhiteboardRemember()
	items := svc.Items()
	if len(items) != 1 || items[0].MemoryState != maingroup.MemoryFailed {
		t.Fatalf("failed remember = %+v", items)
	}
	noteID := items[0].ID

	if _, err := svc.SubmitID("task-blocked", "后续任务", &target); err != nil {
		t.Fatal(err)
	}
	task, ok := svc.Item("task-blocked")
	if !ok {
		t.Fatal("following task missing")
	}
	if task.State != maingroup.StateError || !strings.Contains(task.Error, "前置记忆写入失败") {
		t.Fatalf("task behind a failed remember = %+v", task)
	}
	if len(task.Requires) != 1 || task.Requires[0] != noteID {
		t.Fatalf("task dependency = %+v", task.Requires)
	}
	if calls := delivery.callList(); len(calls) != 0 {
		t.Fatalf("a task behind a failed remember was delivered: %v", calls)
	}
}

func TestWhiteboardRememberNoteSurvivesRestartWithoutDelivery(t *testing.T) {
	settingsFile(t)
	store := newAppGroupStore()
	target := maingroup.Target{ProjectID: "p1", BotID: "p1"}
	first, err := maingroup.Open(maingroup.Config{
		WorkspaceID: "ws", ProjectID: "p1", DeviceID: "dev", Store: store, Dispatch: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	note, err := first.RememberNote("", "stable-note", "重启后仍在", target, "project")
	if err != nil {
		t.Fatal(err)
	}
	if note.State != maingroup.StateRecorded || note.MemoryState != maingroup.MemoryPending {
		t.Fatalf("stored note = %+v", note)
	}
	second, err := maingroup.Open(maingroup.Config{
		WorkspaceID: "ws", ProjectID: "p1", DeviceID: "dev", Store: store,
		Delivery: newAppGroupDelivery(), Memory: whiteboardFailMemory{}, Dispatch: true,
		Async: func(fn func()) { fn() },
	})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := second.Item("stable-note")
	if !ok || got.State != maingroup.StateRecorded || got.MemoryState != maingroup.MemoryPending {
		t.Fatalf("reloaded note = %+v", got)
	}
	second.Pump()
	got, ok = second.Item("stable-note")
	if !ok || got.State != maingroup.StateRecorded || got.MemoryState != maingroup.MemoryFailed {
		t.Fatalf("pumped note = %+v", got)
	}
	replay, err := second.RememberNote("", "stable-note", "重启后仍在", target, "project")
	if err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	if replay.ID != "stable-note" {
		t.Fatalf("replay id = %q", replay.ID)
	}
	if items := second.Items(); len(items) != 1 {
		t.Fatalf("replay duplicated the note: %+v", items)
	}
	if _, err := second.RememberNote("", "stable-note", "不同内容", target, "project"); !errors.Is(err, maingroup.ErrIDConflict) {
		t.Fatalf("reused id error = %v, want conflict", err)
	}
}

func TestWhiteboardRememberGUISendsOneRememberNote(t *testing.T) {
	a := whiteboardTestApp(t)
	rpc, queue := whiteboardGUIFixture(t, a)
	rpc.mu.Lock()
	rpc.remRes = remote.MainGroupRememberResult{Accepted: true}
	rpc.mu.Unlock()
	if !a.runWhiteboardCommand("remember", "记住界面路径") {
		t.Fatalf("/remember failed: %s", a.whiteboard.commandError)
	}
	p := &a.whiteboard.palette
	p.cursor = whiteboardRememberRowAt(p, whiteboardRememberKindBot, "p1")
	a.chooseWhiteboardRemember()
	p.cursor = whiteboardRememberRowAt(p, whiteboardRememberKindSave, "")
	a.chooseWhiteboardRemember()
	waitGroupPredicate(t, queue, func() bool {
		rpc.mu.Lock()
		defer rpc.mu.Unlock()
		return len(rpc.rememberNotes) == 1
	})
	rpc.mu.Lock()
	notes := append([]remote.MainGroupRememberNoteParams(nil), rpc.rememberNotes...)
	sends := append([]remote.MainGroupSendParams(nil), rpc.sends...)
	rpc.mu.Unlock()
	if len(sends) != 0 {
		t.Fatalf("remember note was sent as a prompt: %+v", sends)
	}
	if len(notes) != 1 {
		t.Fatalf("remember-note calls = %+v", notes)
	}
	note := notes[0]
	if note.ProjectID != "p1" || note.BotID != "p1" || note.Text != "记住界面路径" ||
		note.Scope != "project" || note.ID == "" {
		t.Fatalf("remember-note params = %+v", note)
	}
	pending := a.group.pending["p1"]
	if len(pending) != 1 {
		t.Fatalf("pending rows = %d", len(pending))
	}
	if pending[0].ID != note.ID {
		t.Fatalf("pending id = %q, want %q", pending[0].ID, note.ID)
	}
	if pending[0].State != maingroup.StateRecorded {
		t.Fatalf("pending state = %q", pending[0].State)
	}
	if pending[0].MemoryState != maingroup.MemoryPending {
		t.Fatalf("pending memory state = %q", pending[0].MemoryState)
	}
}

func TestWhiteboardVisitKeepsPendingSourceScrollTarget(t *testing.T) {
	a := whiteboardTestApp(t)
	chat := whiteboardV2Chat(t, "来源任务", "p1", "p1",
		ChatItem{ID: "row-9", Kind: ChatAssistant, Text: "来源行"})
	a.chats = append(a.chats, chat)
	installWhiteboardFeed(t, a, "p1", []maingroup.Item{{
		ID: "m1", Kind: maingroup.ItemKindReply, Text: "来源行", ChatID: chat.meta.ID,
		RowID: "row-9", State: maingroup.StateDone,
	}})
	if !a.openWhiteboardTasks("p1", whiteboardTaskFilterWaiting) {
		t.Fatal("task picker failed")
	}
	_ = a.whiteboard.palette
	if !a.openWhiteboardVisit(chat.meta.ID, "row-9") {
		t.Fatal("source visit failed")
	}
	if a.chatRefScroll != nil && a.chatRefScroll.Item != "row-9" {
		t.Fatalf("source scroll target = %+v", a.chatRefScroll)
	}
	if got := a.whiteboardProject().layout.chatID(); got != chat.meta.ID {
		t.Fatalf("source visit = %q, want %q", got, chat.meta.ID)
	}
}
