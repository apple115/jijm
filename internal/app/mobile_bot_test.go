package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/memory"
	"jijm/internal/remote"
)

// mobileBotFixture is one project with its bot chat and four work chats, one
// per board group. It is deliberately separate from botSurfaceFixture: the
// phone's projection must cover the anomaly group too.
func mobileBotFixture(t *testing.T) (*App, *chatState, map[string]*chatState) {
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
	bot.meta.Updated = 9_000
	running := newChatState("修登录", "p1")
	running.meta.Role = ChatRoleWork
	running.meta.BotID = "p1"
	running.meta.Updated = 8_000
	running.orchWorking = true
	waiting := newChatState("跑测试", "p1")
	waiting.meta.Role = ChatRoleWork
	waiting.meta.BotID = "p1"
	waiting.meta.Updated = 7_000
	waiting.items = []ChatItem{{
		ID: "perm-1", Kind: ChatPermission, Text: "git push",
		PermissionID: 1, PermissionState: permissionPending,
	}}
	done := newChatState("部署", "p1")
	done.meta.Role = ChatRoleWork
	done.meta.BotID = "p1"
	done.meta.Updated = 6_000
	done.items = []ChatItem{{ID: "u-done", Kind: ChatUser, Text: "deploy it"}}
	anomaly := newChatState("发布", "p1")
	anomaly.meta.Role = ChatRoleWork
	anomaly.meta.BotID = "p1"
	anomaly.meta.Updated = 5_000
	anomaly.items = []ChatItem{{ID: "u-bad", Kind: ChatUser, Text: "ship it"}}
	anomaly.orchErr = "worker 退出码 1"
	a.chats = []*chatState{bot, running, waiting, done, anomaly}
	a.activeChatID = bot.meta.ID
	a.loadActiveMirror(bot)
	a.selectedProjectID = "p1"
	return a, bot, map[string]*chatState{
		"running": running, "waiting": waiting, "done": done, "anomaly": anomaly,
	}
}

func TestMobileSnapshotCarriesChatRoleAndBotID(t *testing.T) {
	a, bot, chats := mobileBotFixture(t)
	snapshot := a.Snapshot()
	byID := make(map[string]remote.ChatSummary, len(snapshot.Chats))
	for _, chat := range snapshot.Chats {
		byID[chat.ID] = chat
	}
	if got := byID[bot.meta.ID]; got.Role != ChatRoleBot || got.BotID != "p1" {
		t.Fatalf("bot chat role/bot_id = %q/%q", got.Role, got.BotID)
	}
	if got := byID[chats["running"].meta.ID]; got.Role != ChatRoleWork || got.BotID != "p1" {
		t.Fatalf("work chat role/bot_id = %q/%q", got.Role, got.BotID)
	}
}

func TestBotBoardProjectsLiveState(t *testing.T) {
	a, bot, chats := mobileBotFixture(t)

	board, err := a.BotBoard("p1")
	if err != nil {
		t.Fatalf("BotBoard: %v", err)
	}
	if board.ProjectID != "p1" {
		t.Fatalf("project id = %q", board.ProjectID)
	}
	if len(board.Groups) != 4 {
		t.Fatalf("groups = %d, want 4", len(board.Groups))
	}
	wantKeys := []string{"running", "waiting", "done", "anomaly"}
	wantTitles := []string{"进行中", "等你", "完成", "异常"}
	for i, group := range board.Groups {
		if group.Key != wantKeys[i] || group.Title != wantTitles[i] {
			t.Fatalf("group %d = %s/%s, want %s/%s", i,
				group.Key, group.Title, wantKeys[i], wantTitles[i])
		}
		if len(group.Rows) != 1 {
			t.Fatalf("group %s rows = %+v, want one", group.Key, group.Rows)
		}
		if group.Rows[0].ChatID == bot.meta.ID {
			t.Fatalf("the bot's own chat must stay off the board")
		}
	}
	if got := board.Groups[0].Rows[0].ChatID; got != chats["running"].meta.ID {
		t.Fatalf("running row = %q", got)
	}
	if got := board.Groups[0].Rows[0].Status; got != "进行中" {
		t.Fatalf("running status = %q", got)
	}
	if got := board.Groups[1].Rows[0].Status; got != "等你批准" {
		t.Fatalf("waiting status = %q", got)
	}
	if got := board.Groups[2].Rows[0].Status; got != "完成" {
		t.Fatalf("done status = %q", got)
	}
	if got := board.Groups[3].Rows[0].Status; !strings.HasPrefix(got, "异常：worker 退出码 1") {
		t.Fatalf("anomaly status = %q", got)
	}
	if board.Groups[3].Rows[0].LastActivityMS != 5_000 {
		t.Fatalf("anomaly last activity = %d", board.Groups[3].Rows[0].LastActivityMS)
	}
}

// TestBotWireGroupVocabularyMatchesDesktop pins the phone's group vocabulary to
// the desktop board's: the wire cannot drift from BuildBoard without failing
// here first.
func TestBotWireGroupVocabularyMatchesDesktop(t *testing.T) {
	keys := remote.BotBoardGroupKeys()
	if len(keys) != len(boardGroupOrder) {
		t.Fatalf("wire keys = %v, desktop keys = %v", keys, boardGroupOrder)
	}
	for i, key := range keys {
		if key != boardGroupOrder[i] {
			t.Fatalf("wire key %d = %q, desktop = %q", i, key, boardGroupOrder[i])
		}
		if title := remote.BotBoardGroupTitle(key); title != BoardGroupTitle(key) {
			t.Fatalf("wire title for %q = %q, desktop = %q", key, title, BoardGroupTitle(key))
		}
	}
}

func TestBotSurfaceRejectsProjectWithoutBotChat(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{
		{ID: "p1", Name: "jijm"},
		{ID: "p2", Name: "other"},
	}
	a.projectsLoaded = true
	// p1 has no bot chat; p2 is not even loaded as a chat.
	for _, projectID := range []string{"", "  ", "p1", "p2", "missing"} {
		if _, err := a.BotBoard(projectID); !errors.Is(err, remote.ErrUnknownProject) {
			t.Fatalf("BotBoard(%q) error = %v, want unknown_project", projectID, err)
		}
		if _, err := a.BotGoals(projectID); !errors.Is(err, remote.ErrUnknownProject) {
			t.Fatalf("BotGoals(%q) error = %v, want unknown_project", projectID, err)
		}
		if _, err := a.BotMemory(projectID); !errors.Is(err, remote.ErrUnknownProject) {
			t.Fatalf("BotMemory(%q) error = %v, want unknown_project", projectID, err)
		}
	}
}

func TestBotGoalsAndMemoryReadProjectFiles(t *testing.T) {
	a, bot, chats := mobileBotFixture(t)
	_ = bot
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", Title: "旧目标", Status: memory.GoalDone,
		Source: "chat/a turn 1", Updated: now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", Title: "上线项目 bot", Status: memory.GoalActive,
		Source:   "chat/b turn 2",
		Plan:     []memory.PlanStep{{Text: "看板", Done: true}, {Text: "Goals"}},
		Progress: []memory.Progress{{At: now, Conclusion: "看板已上线"}},
		Chats:    []string{chats["running"].meta.ID},
		Runs:     []string{"t7"},
	}); err != nil {
		t.Fatal(err)
	}

	expired := now.Add(-time.Hour)
	if _, err := store.Remember(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", Kind: memory.KindInstruction,
		Body: "汇报用中文", Tags: []string{"reporting"},
		Source: "chat/b turn 2", Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remember(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", Kind: memory.KindNote,
		Body: "旧规则", Tags: []string{"fact"}, ValidTo: &expired,
		Source: "chat/c turn 1", Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remember(memory.Entry{
		Scope: memory.ScopeGlobal, Kind: memory.KindNote,
		Body: "回答尽量简短", Source: "chat/d turn 1",
		Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remember(memory.Entry{
		Scope: memory.ScopeGlobal, Kind: memory.KindNote,
		Body: "全局事实", Tags: []string{"fact"}, Source: "chat/d turn 2",
		Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remember(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", Kind: memory.KindDecision,
		Body: "看板状态不由模型书写", Source: "chat/e turn 1",
		Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.Remember(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", Kind: memory.KindNote,
		Body: "被删掉的结论", Source: "chat/e turn 2",
		Confidence: memory.ConfidenceExplicit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteWithReason(deleted.Entry.ID, "已被新结论取代"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendPending("p1", "", memory.Candidate{
		Kind: memory.KindNote, Body: "提交信息用中文",
		Source: "chat/f turn 1", Created: now,
	}); err != nil {
		t.Fatal(err)
	}

	goals, err := a.BotGoals("p1")
	if err != nil {
		t.Fatalf("BotGoals: %v", err)
	}
	if len(goals.Goals) != 2 || goals.Goals[0].Title != "上线项目 bot" {
		t.Fatalf("goals = %+v, want the active goal first", goals.Goals)
	}
	first := goals.Goals[0]
	if len(first.Plan) != 2 || !first.Plan[0].Done || first.Plan[1].Done {
		t.Fatalf("plan = %+v", first.Plan)
	}
	if len(first.Progress) != 1 || first.Progress[0].Conclusion != "看板已上线" {
		t.Fatalf("progress = %+v", first.Progress)
	}
	if len(first.Chats) != 1 || len(first.Runs) != 1 || first.Runs[0] != "t7" {
		t.Fatalf("links = chats %v runs %v", first.Chats, first.Runs)
	}
	if first.UpdatedMS == 0 {
		t.Fatalf("updated_ms = 0")
	}

	memoryResult, err := a.BotMemory("p1")
	if err != nil {
		t.Fatalf("BotMemory: %v", err)
	}
	var instruction, deletedEntry, expiredEntry, globalFact remote.BotMemoryEntry
	for _, entry := range memoryResult.Entries {
		switch entry.Body {
		case "汇报用中文":
			instruction = entry
		case "被删掉的结论":
			deletedEntry = entry
		case "旧规则":
			expiredEntry = entry
		case "全局事实":
			globalFact = entry
		}
	}
	if instruction.ID == "" {
		t.Fatalf("project instruction missing from %+v", memoryResult.Entries)
	}
	if !instruction.Core || instruction.Fact || !instruction.Active {
		t.Fatalf("instruction flags = %+v", instruction)
	}
	if instruction.Scope != "project" || instruction.Kind != "instruction" {
		t.Fatalf("instruction scope/kind = %s/%s", instruction.Scope, instruction.Kind)
	}
	if len(instruction.Tags) != 1 || instruction.Tags[0] != "reporting" {
		t.Fatalf("instruction tags = %v", instruction.Tags)
	}
	if deletedEntry.ID != "" {
		t.Fatalf("a deleted entry must not stay in the current view: %+v", deletedEntry)
	}
	if expiredEntry.ID == "" || expiredEntry.Active {
		t.Fatalf("expired entry = %+v, want it present and inactive", expiredEntry)
	}
	if globalFact.ID != "" {
		t.Fatalf("a global fact must not travel next to a project: %+v", globalFact)
	}
	if len(memoryResult.Goals) != 2 {
		t.Fatalf("memory goals = %d, want 2", len(memoryResult.Goals))
	}
	if len(memoryResult.Pending) != 1 || memoryResult.Pending[0].ID != "pending-1" {
		t.Fatalf("pending = %+v", memoryResult.Pending)
	}
	if memoryResult.Pending[0].Kind != "note" || memoryResult.Pending[0].Scope != "project" {
		t.Fatalf("pending kind/scope = %+v", memoryResult.Pending[0])
	}
	if len(memoryResult.Tombstones) != 1 || memoryResult.Tombstones[0].ID != deleted.Entry.ID {
		t.Fatalf("tombstones = %+v", memoryResult.Tombstones)
	}
	if memoryResult.Tombstones[0].Body != "已被新结论取代" {
		t.Fatalf("tombstone body = %q", memoryResult.Tombstones[0].Body)
	}
}
