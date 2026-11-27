package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/memory"
)

// botToolFixture is one project's bot, a bot-created work chat, a person's
// chat and another project's chat, all installed in a fresh in-memory document
// store. The bot chat has two person turns, so a memory source reads turn 2.
type botToolFixture struct {
	app    *App
	posted chan func()
	store  *chatDocStore
	bot    *chatState
	work   *chatState
	person *chatState
	other  *chatState
}

func newBotToolFixture(t *testing.T) *botToolFixture {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "conf", "settings.json"))
	t.Setenv("JIJM_DOCS", "")

	store := &chatDocStore{version: 1}
	a, posted := appWithDocs(store)
	t.Cleanup(func() { drainPosts(t, posted) })
	a.projects = []Project{
		{ID: "p1", Name: "Project One", Path: filepath.Join(dir, "p1"),
			Bot: &Bot{ProjectID: "p1", Name: "PM", MemoryScope: BotMemoryScopeProject,
				ProactiveLevel: BotProactiveQuiet}},
		{ID: "p2", Name: "Project Two", Path: filepath.Join(dir, "p2"),
			Bot: &Bot{ProjectID: "p2", Name: "Other PM", MemoryScope: BotMemoryScopeProject,
				ProactiveLevel: BotProactiveQuiet}},
	}

	bot := newChatState("PM bot", "p1")
	bot.meta.ID = "bbbb0001"
	bot.meta.Role = ChatRoleBot
	bot.meta.BotID = "p1"
	bot.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "拆一下发布"},
		{ID: "u2", Kind: ChatUser, Text: "再拆一下"},
	}
	bot.seq = 2

	work := newChatState("修登录", "p1")
	work.meta.ID = "cccc0001"
	work.meta.Role = ChatRoleWork
	work.meta.BotID = "p1"
	work.meta.ParentChat = bot.meta.ID

	person := newChatState("我的会话", "p1")
	person.meta.ID = "dddd0001"
	person.meta.Role = ""

	other := newChatState("别的项目", "p2")
	other.meta.ID = "eeee0001"
	other.meta.Role = ChatRoleWork
	other.meta.BotID = "p2"

	a.chats = []*chatState{bot, work, person, other}
	a.activeChatID = bot.meta.ID
	metas := a.ChatMetas()
	if _, err := SaveChats(context.Background(), store, metas, 1, nil); err != nil {
		t.Fatal(err)
	}
	a.chatsLoaded = true
	a.chatsVersion = 2
	a.chatsBaseline = cloneChats(metas)
	return &botToolFixture{app: a, posted: posted, store: store, bot: bot, work: work, person: person, other: other}
}

func botToolJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestHandleBotToolRefusesNonBotChat is the seam's first rule: a tool call is
// only meaningful from a bot chat, and the project comes from that chat.
func TestHandleBotToolRefusesNonBotChat(t *testing.T) {
	f := newBotToolFixture(t)
	if _, err := f.app.handleBotTool(f.person.meta.ID, BotOpProjectBoard, nil); !errors.Is(err, ErrBotToolNotBotChat) {
		t.Fatalf("person chat error %v", err)
	}
	if _, err := f.app.handleBotTool("ffffffff", BotOpProjectBoard, nil); !errors.Is(err, ErrBotToolNotBotChat) {
		t.Fatalf("missing chat error %v", err)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, "drop_database", nil); !errors.Is(err, ErrBotToolUnknownOp) {
		t.Fatalf("unknown op error %v", err)
	}
}

// TestHandleBotToolProjectBoardIsScoped checks the read-only board: only this
// project's chats appear, the bot's own chat is not a row, and another
// project's chat and run never leak in.
func TestHandleBotToolProjectBoardIsScoped(t *testing.T) {
	f := newBotToolFixture(t)
	f.work.items = []ChatItem{{ID: "w1", Kind: ChatUser, Text: "开始"}}
	f.app.runs = []Run{
		{ID: "run1", ChatID: f.work.meta.ID, Project: "p1", State: "live", Status: "working"},
		{ID: "run2", ChatID: f.other.meta.ID, Project: "p2", State: "live", Status: "working"},
	}
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpProjectBoard, nil)
	if err != nil {
		t.Fatal(err)
	}
	board, ok := raw.(botToolBoardResult)
	if !ok {
		t.Fatalf("result %T", raw)
	}
	if board.ProjectID != "p1" {
		t.Fatalf("project %q", board.ProjectID)
	}
	seen := map[string]bool{}
	for _, group := range board.Groups {
		for _, row := range group.Rows {
			seen[row.ChatID] = true
			if row.ChatID == f.bot.meta.ID || row.ChatID == f.other.meta.ID {
				t.Fatalf("out-of-scope row %+v", row)
			}
		}
	}
	if !seen[f.work.meta.ID] {
		t.Fatalf("work chat missing from board: %+v", board)
	}
	if seen[f.person.meta.ID] {
		t.Fatalf("an untouched person chat should stay off the board: %+v", board)
	}
}

// TestHandleBotToolChatReadIsScopedAndOrdered checks the chat reader: recent
// rows come back oldest-first, run state comes from this chat, and another
// project's chat is refused.
func TestHandleBotToolChatReadIsScopedAndOrdered(t *testing.T) {
	f := newBotToolFixture(t)
	f.work.items = []ChatItem{
		{ID: "w1", Kind: ChatUser, Text: "修登录"},
		{ID: "w2", Kind: ChatAssistant, Text: "改好了"},
		{ID: "w3", Kind: ChatTool, Text: "", ToolName: "Bash", ToolDetail: "go test", ToolDone: true, ToolOK: true},
	}
	f.app.runs = []Run{{ID: "run1", ChatID: f.work.meta.ID, Project: "p1", State: "live", Status: "working"}}
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatRead, botToolJSON(t, map[string]any{
		"chat_id": f.work.meta.ID, "limit": 2,
	}))
	if err != nil {
		t.Fatal(err)
	}
	read, ok := raw.(botToolChatReadResult)
	if !ok {
		t.Fatalf("result %T", raw)
	}
	if len(read.Messages) != 2 {
		t.Fatalf("messages %+v", read.Messages)
	}
	if read.Messages[0].ID != "w2" || read.Messages[1].ID != "w3" {
		t.Fatalf("order %+v", read.Messages)
	}
	if len(read.Runs) != 1 || read.Runs[0].ID != "run1" {
		t.Fatalf("runs %+v", read.Runs)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatRead, botToolJSON(t, map[string]any{
		"chat_id": f.other.meta.ID,
	})); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("foreign chat error %v", err)
	}
}

// TestHandleBotToolChatNewCreatesBackgroundWorkChat checks delegation: the new
// chat carries its owner and parent, its brief is the first turn, the result
// names where it was placed, and the bot chat keeps focus.
func TestHandleBotToolChatNewCreatesBackgroundWorkChat(t *testing.T) {
	f := newBotToolFixture(t)
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatNew, botToolJSON(t, map[string]any{
		"title": "跑回归",
		"brief": "目标：跑完回归。验收：全部通过。回报：失败清单。",
	}))
	if err != nil {
		t.Fatal(err)
	}
	created, ok := raw.(botToolChatNewResult)
	if !ok {
		t.Fatalf("result %T", raw)
	}
	if created.ChatID == "" || created.ProjectID != "p1" || created.Placement != "project/p1" {
		t.Fatalf("result %+v", created)
	}
	c := f.app.chatByID(created.ChatID)
	if c == nil {
		t.Fatalf("chat %q not installed", created.ChatID)
	}
	if ChatRoleOf(c.meta) != ChatRoleWork || c.meta.BotID != "p1" || c.meta.ParentChat != f.bot.meta.ID {
		t.Fatalf("new chat meta %+v", c.meta)
	}
	if c.meta.Mode != "auto" {
		t.Fatalf("new chat mode %q, want auto", c.meta.Mode)
	}
	if permissionModeForChat(c.meta) != "auto" {
		t.Fatalf("new chat permission mode %q, want auto", permissionModeForChat(c.meta))
	}
	if c.meta.Title != "跑回归" {
		t.Fatalf("title %q", c.meta.Title)
	}
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || !strings.Contains(c.items[0].Text, "验收") {
		t.Fatalf("brief rows %+v", c.items)
	}
	if f.app.activeChatID != f.bot.meta.ID {
		t.Fatalf("chat_new stole focus: active %q", f.app.activeChatID)
	}
	drainPosts(t, f.posted)
	chats, _, err := LoadChats(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, meta := range chats {
		if meta.ID == created.ChatID {
			found = true
			if meta.Mode != "auto" {
				t.Fatalf("persisted mode %q, want auto", meta.Mode)
			}
			if meta.Role != ChatRoleWork || meta.BotID != "p1" {
				t.Fatalf("persisted meta %+v", meta)
			}
		}
	}
	if !found {
		t.Fatalf("new chat not persisted: %+v", chats)
	}
}

// TestHandleBotToolChatSendNeverApprovesOrChangesMode checks the send
// boundary: it appends a person row, leaves a pending approval pending and
// never touches the permission mode; a non-work chat is refused.
func TestHandleBotToolChatSendNeverApprovesOrChangesMode(t *testing.T) {
	f := newBotToolFixture(t)
	orch := &fakeOrch{turns: make(chan string, 1)}
	f.work.orch = orch
	f.work.meta.Mode = "plan"
	f.work.items = []ChatItem{{ID: "perm1", Kind: ChatPermission,
		PermissionState: permissionPending, Text: "Run rm?"}}
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatSend, botToolJSON(t, map[string]any{
		"chat_id": f.work.meta.ID, "text": "先别删，改成 dry-run",
	}))
	if err != nil {
		t.Fatal(err)
	}
	sent, ok := raw.(botToolChatSendResult)
	if !ok || !sent.Sent || sent.ChatID != f.work.meta.ID {
		t.Fatalf("result %+v (%T)", raw, raw)
	}
	select {
	case text := <-orch.turns:
		if !strings.Contains(text, "dry-run") {
			t.Fatalf("turn text %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the instruction never reached the chat's sidecar")
	}
	drainPosts(t, f.posted)
	if f.work.meta.Mode != "plan" {
		t.Fatalf("permission mode changed to %q", f.work.meta.Mode)
	}
	if f.work.items[0].PermissionState != permissionPending {
		t.Fatalf("permission card changed to %q", f.work.items[0].PermissionState)
	}
	foundUser := false
	for _, item := range f.work.items {
		if item.Kind == ChatUser && strings.Contains(item.Text, "dry-run") {
			foundUser = true
		}
	}
	if !foundUser {
		t.Fatalf("instruction row missing: %+v", f.work.items)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatSend, botToolJSON(t, map[string]any{
		"chat_id": f.person.meta.ID, "text": "hi",
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("person chat send error %v", err)
	}
}

// TestHandleBotToolChatRenameOnlyChangesTitle checks the rename boundary: the
// title moves, content and ownership do not, and the bot chat and other
// projects are out of scope.
func TestHandleBotToolChatRenameOnlyChangesTitle(t *testing.T) {
	f := newBotToolFixture(t)
	f.work.items = []ChatItem{{ID: "w1", Kind: ChatUser, Text: "修登录"}}
	before := append([]ChatItem(nil), f.work.items...)
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatRename, botToolJSON(t, map[string]any{
		"chat_id": f.work.meta.ID, "title": "  修好登录  ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	renamed, ok := raw.(botToolChatRenameResult)
	if !ok || renamed.Title != "修好登录" {
		t.Fatalf("result %+v (%T)", raw, raw)
	}
	if f.work.meta.Title != "修好登录" {
		t.Fatalf("title %q", f.work.meta.Title)
	}
	if len(f.work.items) != len(before) || f.work.items[0].Text != before[0].Text {
		t.Fatalf("rename changed content: %+v", f.work.items)
	}
	if f.work.meta.Role != ChatRoleWork || f.work.meta.BotID != "p1" {
		t.Fatalf("rename changed ownership: %+v", f.work.meta)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatRename, botToolJSON(t, map[string]any{
		"chat_id": f.bot.meta.ID, "title": "x",
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("bot chat rename error %v", err)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatRename, botToolJSON(t, map[string]any{
		"chat_id": f.other.meta.ID, "title": "x",
	})); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("foreign rename error %v", err)
	}
}

// TestHandleBotToolChatInterruptOnlyBotCreatedRunningChats checks the hardest
// boundary: a person's chat is never interrupted, an idle chat is refused, and
// a running chat this bot created is interrupted.
func TestHandleBotToolChatInterruptOnlyBotCreatedRunningChats(t *testing.T) {
	f := newBotToolFixture(t)
	personOrch := &fakeOrch{}
	f.person.orch = personOrch
	f.person.orchWorking = true
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatInterrupt, botToolJSON(t, map[string]any{
		"chat_id": f.person.meta.ID,
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("person chat interrupt error %v", err)
	}
	if personOrch.interrupts != 0 {
		t.Fatal("a person's chat was interrupted")
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatInterrupt, botToolJSON(t, map[string]any{
		"chat_id": f.work.meta.ID,
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("idle chat interrupt error %v", err)
	}

	orch := &fakeOrch{}
	f.work.orch = orch
	f.work.orchWorking = true
	f.work.generation = 3
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatInterrupt, botToolJSON(t, map[string]any{
		"chat_id": f.work.meta.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	result, ok := raw.(botToolChatInterruptResult)
	if !ok || !result.Interrupted || result.ChatID != f.work.meta.ID {
		t.Fatalf("result %+v (%T)", raw, raw)
	}
	waitPost(t, f.posted)
	if orch.interrupts != 1 {
		t.Fatalf("interrupt count %d", orch.interrupts)
	}
}

// TestHandleBotToolChatWatchIsIdempotentAndCapped checks the watch registry:
// registering twice is a no-op, the cap refuses instead of queueing, and the
// file lives under the bot runtime directory.
func TestHandleBotToolChatWatchIsIdempotentAndCapped(t *testing.T) {
	f := newBotToolFixture(t)
	old := botWatchLimit
	botWatchLimit = 1
	t.Cleanup(func() { botWatchLimit = old })

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatWatch, botToolJSON(t, map[string]any{
		"chat_id": f.person.meta.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	first, ok := raw.(botWatchResult)
	if !ok || !first.Watching || !first.Added || first.Watched != 1 {
		t.Fatalf("first watch %+v (%T)", raw, raw)
	}
	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpChatWatch, botToolJSON(t, map[string]any{
		"chat_id": f.person.meta.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	second := raw.(botWatchResult)
	if !second.Watching || second.Added || second.Watched != 1 {
		t.Fatalf("second watch %+v", second)
	}
	// A second unowned chat is what the cap refuses; a chat_new child never
	// reaches the registry (bot_child_completion_test.go covers that).
	another := newChatState("另一个会话", "p1")
	f.app.chats = append(f.app.chats, another)
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatWatch, botToolJSON(t, map[string]any{
		"chat_id": another.meta.ID,
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("cap error %v", err)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatWatch, botToolJSON(t, map[string]any{
		"chat_id": f.bot.meta.ID,
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("watching the bot chat error %v", err)
	}
	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(botWatchPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("watch file mode %v", info.Mode().Perm())
	}
}

// TestHandleBotToolRememberAndMemorySearch checks the memory write and read
// paths: Go stamps the source, confidence and times; a project bot cannot
// write global memory; a status snapshot is refused; and search stays in the
// scope it names.
func TestHandleBotToolRememberAndMemorySearch(t *testing.T) {
	f := newBotToolFixture(t)
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpRemember, botToolJSON(t, map[string]any{
		"kind": "note", "text": "用户偏好：汇报要短", "tags": []string{"reporting"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	remembered, ok := raw.(botToolRememberResult)
	if !ok {
		t.Fatalf("result %T", raw)
	}
	if remembered.ID == "" || remembered.Scope != "project" || remembered.ProjectID != "p1" {
		t.Fatalf("remembered %+v", remembered)
	}
	if remembered.Confidence != "explicit" {
		t.Fatalf("confidence %q", remembered.Confidence)
	}
	if remembered.Source != "chat/"+f.bot.meta.ID+" turn 2" {
		t.Fatalf("source %q", remembered.Source)
	}
	if remembered.Created == "" || remembered.Updated == "" || !remembered.CreatedNew {
		t.Fatalf("stamps %+v", remembered)
	}

	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := store.Current(memory.ScopeProject, "p1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].ID != remembered.ID {
		t.Fatalf("stored entries %+v", entries)
	}

	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpRemember, botToolJSON(t, map[string]any{
		"scope": "global", "kind": "note", "text": "跨项目偏好",
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("global write error %v", err)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpRemember, botToolJSON(t, map[string]any{
		"kind": "note", "text": "chat " + f.work.meta.ID + " 状态：进行中",
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("state snapshot error %v", err)
	}

	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpMemorySearch, botToolJSON(t, map[string]any{
		"query": "汇报",
	}))
	if err != nil {
		t.Fatal(err)
	}
	found, ok := raw.(botToolMemoryResult)
	if !ok || found.Scope != "project" || found.Count != 1 {
		t.Fatalf("search %+v (%T)", raw, raw)
	}
	if found.Entries[0].ID != remembered.ID || !strings.Contains(found.Entries[0].Summary, "汇报") {
		t.Fatalf("entry %+v", found.Entries[0])
	}
	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpMemorySearch, botToolJSON(t, map[string]any{
		"scope": "global", "query": "汇报",
	}))
	if err != nil {
		t.Fatal(err)
	}
	global := raw.(botToolMemoryResult)
	if global.Scope != "global" || global.Count != 0 {
		t.Fatalf("global search %+v", global)
	}

	// A bot whose record grants global memory may write the user's memory.
	f.app.projects[0].Bot.MemoryScope = BotMemoryScopeGlobal
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpRemember, botToolJSON(t, map[string]any{
		"scope": "global", "kind": "instruction", "text": "默认用中文汇报",
	})); err != nil {
		t.Fatalf("global-scope bot write: %v", err)
	}
	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpMemorySearch, botToolJSON(t, map[string]any{
		"scope": "global", "query": "中文",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(botToolMemoryResult); got.Count != 1 {
		t.Fatalf("global search after write %+v", got)
	}
}

// TestHandleBotToolHistorySearch checks the raw-history reader against real
// chat documents: a hit keeps its chat citation, a time bound filters it, a
// chat filter narrows it, a foreign chat filter is refused and a bad RFC3339
// bound is a validation error.
func TestHandleBotToolHistorySearch(t *testing.T) {
	f := newBotToolFixture(t)
	svc := mustOpenLocalDocs(t, filepath.Join(filepath.Dir(filepath.Dir(settingsPath())), "docs"))
	f.app.localDocs = svc
	// The work chat belongs to this bot; the person's chat does not, so a
	// search never returns it.
	for _, meta := range []Chat{f.work.meta, f.person.meta} {
		if err := svc.CreateChatRow(meta); err != nil {
			t.Fatal(err)
		}
	}
	rows := []struct {
		chat Chat
		item ChatItem
	}{
		{f.work.meta, ChatItem{Kind: ChatUser, Text: "please fix the flaky login test",
			Time: time.Date(2026, 11, 4, 8, 22, 56, 0, time.UTC)}},
		{f.work.meta, ChatItem{Kind: ChatAssistant, Text: "fixed the login test",
			Time: time.Date(2026, 11, 4, 8, 23, 0, 0, time.UTC)}},
		{f.person.meta, ChatItem{Kind: ChatUser, Text: "login is private to me",
			Time: time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)}},
	}
	for _, row := range rows {
		if _, err := svc.AppendChatItem(row.chat.ID, row.item); err != nil {
			t.Fatal(err)
		}
	}

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpHistorySearch, botToolJSON(t, map[string]any{
		"terms": "login", "from": "2026-11-04T00:00:00Z", "to": "2026-11-05T00:00:00Z",
	}))
	if err != nil {
		t.Fatal(err)
	}
	found, ok := raw.(botToolHistoryResult)
	if !ok || found.Count == 0 {
		t.Fatalf("search %+v (%T)", raw, raw)
	}
	hit := found.Hits[0]
	if hit.ChatID != f.work.meta.ID || hit.EntryID == "" || hit.Snippet == "" {
		t.Fatalf("hit %+v", hit)
	}
	if !strings.Contains(hit.Citation, f.work.meta.ID) {
		t.Fatalf("citation %q", hit.Citation)
	}

	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpHistorySearch, botToolJSON(t, map[string]any{
		"terms": "login", "from": "2026-11-05T00:00:00Z",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(botToolHistoryResult); got.Count != 0 {
		t.Fatalf("time filter returned %+v", got)
	}

	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpHistorySearch, botToolJSON(t, map[string]any{
		"terms": "login", "chat_id": f.other.meta.ID,
	})); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("foreign chat filter error %v", err)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpHistorySearch, botToolJSON(t, map[string]any{
		"terms": "login", "from": "yesterday",
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("bad time error %v", err)
	}
}

// TestHandleBotToolGoalUpdateRequiresReportForDone checks goals: creation
// stamps the project and source, updates merge only named fields, linking a
// foreign chat is refused, and done needs a progress report in the same call.
func TestHandleBotToolGoalUpdateRequiresReportForDone(t *testing.T) {
	f := newBotToolFixture(t)
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"title":    "发布 v1",
		"plan":     []map[string]any{{"text": "实现工具"}, {"text": "写测试", "done": true}},
		"progress": "已经开始",
	}))
	if err != nil {
		t.Fatal(err)
	}
	created, ok := raw.(botToolGoalResult)
	if !ok || created.GoalID == "" || !created.CreatedNew {
		t.Fatalf("created %+v (%T)", raw, raw)
	}
	if created.ProjectID != "p1" || created.Status != "active" || len(created.Plan) != 2 || len(created.Progress) != 1 {
		t.Fatalf("created goal %+v", created)
	}
	if created.Source != "chat/"+f.bot.meta.ID+" turn 2" {
		t.Fatalf("source %q", created.Source)
	}

	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"goal_id": created.GoalID, "status": "done",
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("done without report error %v", err)
	}
	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"goal_id": created.GoalID, "status": "done",
		"progress": "测试全过，已发布", "linked_chats": []string{f.work.meta.ID},
	}))
	if err != nil {
		t.Fatal(err)
	}
	done := raw.(botToolGoalResult)
	if done.Status != "done" || len(done.Progress) != 2 || len(done.LinkedChats) != 1 {
		t.Fatalf("done goal %+v", done)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"goal_id": created.GoalID, "linked_chats": []string{f.other.meta.ID},
	})); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("foreign link error %v", err)
	}

	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	goals, err := store.Goals("p1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 1 || goals[0].Status != memory.GoalDone || len(goals[0].Progress) != 2 {
		t.Fatalf("stored goals %+v", goals)
	}
}

// TestParseBotToolArgumentsArePure checks the argument rules without an App:
// defaults and caps, required fields, RFC3339 bounds and the memory scope
// policy.
func TestParseBotToolArgumentsArePure(t *testing.T) {
	if got := normalizeBotToolLimit(0, 20, 200); got != 20 {
		t.Fatalf("default limit %d", got)
	}
	if got := normalizeBotToolLimit(500, 20, 200); got != 200 {
		t.Fatalf("capped limit %d", got)
	}

	if _, err := parseBotToolChatReadArgs(nil); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("missing chat_id error %v", err)
	}
	read, err := parseBotToolChatReadArgs(json.RawMessage(`{"chat_id":" abcdef12 ","limit":500}`))
	if err != nil {
		t.Fatal(err)
	}
	if read.ChatID != "abcdef12" || read.Limit != 200 {
		t.Fatalf("read args %+v", read)
	}

	query, args, err := parseBotToolHistoryArgs(json.RawMessage(`{"terms":" login ","from":"2026-11-04T00:00:00Z","to":"2026-11-05T00:00:00Z","chat_id":"ABCDEF12"}`))
	if err != nil {
		t.Fatal(err)
	}
	if query.Terms != "login" || query.ChatID != "abcdef12" || query.Limit != botHistoryDefaultLimit {
		t.Fatalf("query %+v", query)
	}
	if args.From == "" || !query.From.Equal(time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("from %+v", query.From)
	}
	if _, _, err := parseBotToolHistoryArgs(json.RawMessage(`{"terms":"x","from":"2026-11-06T00:00:00Z","to":"2026-11-05T00:00:00Z"}`)); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("reversed bounds error %v", err)
	}
	if _, _, err := parseBotToolHistoryArgs(json.RawMessage(`{"terms":"x","from":"nope"}`)); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("bad bound error %v", err)
	}

	projectBot := botToolScope{Bot: Bot{MemoryScope: BotMemoryScopeProject}}
	if botMayWriteMemoryScope(projectBot.Bot.MemoryScope, memory.ScopeGlobal) {
		t.Fatal("a project bot may not write global memory")
	}
	if !botMayWriteMemoryScope(projectBot.Bot.MemoryScope, memory.ScopeProject) {
		t.Fatal("a project bot must write its project memory")
	}
	globalBot := botToolScope{Bot: Bot{MemoryScope: BotMemoryScopeGlobal}}
	if !botMayWriteMemoryScope(globalBot.Bot.MemoryScope, memory.ScopeGlobal) {
		t.Fatal("a global bot must write global memory")
	}
	if botDefaultMemoryScope(BotMemoryScopeGlobal) != memory.ScopeGlobal ||
		botDefaultMemoryScope(BotMemoryScopeProject) != memory.ScopeProject {
		t.Fatal("default memory scope did not follow the bot record")
	}

	for _, text := range []string{
		"chat abcdef12 状态：进行中",
		"jijm.chat=abcdef12",
		"run abcdef12 status: done",
	} {
		if !botRememberStoresState(text) {
			t.Errorf("%q should read as queryable state", text)
		}
	}
	for _, text := range []string{
		"用户偏好：汇报要短",
		"决定用 SQLite FTS5 做历史索引",
		"the chat is where the person talks",
	} {
		if botRememberStoresState(text) {
			t.Errorf("%q should stay writable", text)
		}
	}
}

// TestResolveBotToolScopeUsesTheChatsBot checks the tool seam's identity: a
// tool call from the second bot's chat gets the second bot's record, not the
// project's primary one, and a chat whose bot record is gone is refused.
func TestResolveBotToolScopeUsesTheChatsBot(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	secondary := Bot{ID: "b2b2b2b2", ProjectID: "p1", Name: "B2",
		Instructions: "second bot instructions", Model: "opus", Effort: "max",
		MemoryScope: BotMemoryScopeGlobal, ProactiveLevel: BotProactiveNormal,
		Created: 200}
	primary := Bot{ID: "p1", ProjectID: "p1", Name: "PM",
		Instructions: "primary bot instructions", Model: "sonnet", Effort: "low",
		MemoryScope: BotMemoryScopeProject, ProactiveLevel: BotProactiveQuiet,
		Created: 100}
	a := New("")
	a.projectsLoaded = true
	a.chatsLoaded = true
	a.projects = []Project{{ID: "p1", Name: "One", Path: dir, Bots: []Bot{primary, secondary}}}
	secondChat := newChatState("B2", "p1")
	secondChat.meta.ID = "bbbb0002"
	secondChat.meta.Role = ChatRoleBot
	secondChat.meta.BotID = secondary.Key()
	a.chats = []*chatState{secondChat}
	a.activeChatID = secondChat.meta.ID

	scope, err := a.resolveBotToolScope(secondChat.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if scope.Bot.Key() != secondary.Key() || scope.BotID != secondary.Key() ||
		scope.ProjectID != "p1" {
		t.Fatalf("scope = bot %q id %q project %q", scope.Bot.Key(), scope.BotID, scope.ProjectID)
	}
	if scope.Bot.Instructions != "second bot instructions" ||
		scope.Bot.MemoryScope != BotMemoryScopeGlobal {
		t.Fatalf("scope bot = %+v, want the second bot's record", scope.Bot)
	}

	if model, effort := a.botChatRuntimePrefs(secondChat); model != "opus" || effort != "max" {
		t.Fatalf("runtime prefs = %q/%q, want the second bot's model and effort", model, effort)
	}
	prompt, _, _ := a.botChatPromptBase(secondChat)
	if !strings.Contains(prompt, "second bot instructions") {
		t.Fatalf("prompt does not carry the second bot's instructions:\n%s", prompt)
	}
	if strings.Contains(prompt, "primary bot instructions") {
		t.Fatal("prompt carries the primary bot's instructions")
	}

	ghost := newChatState("Ghost", "p1")
	ghost.meta.ID = "bbbb0003"
	ghost.meta.Role = ChatRoleBot
	ghost.meta.BotID = "deadbeef"
	a.chats = append(a.chats, ghost)
	if _, err := a.resolveBotToolScope(ghost.meta.ID); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("a deleted bot's tool call error = %v, want scope refusal", err)
	}
}

func TestParseBotToolArgumentAliases(t *testing.T) {
	created, err := parseBotToolChatNewArgs(json.RawMessage(`{"title":"新任务","message":"目标：跑通单测"}`))
	if err != nil {
		t.Fatalf("chat_new message alias failed: %v", err)
	}
	if created.Title != "新任务" || created.Brief != "目标：跑通单测" {
		t.Fatalf("chat_new parsed = %+v", created)
	}

	sent, err := parseBotToolChatSendArgs(json.RawMessage(`{"chat_id":"abcdef12","message":"继续下一步"}`))
	if err != nil {
		t.Fatalf("chat_send message alias failed: %v", err)
	}
	if sent.ChatID != "abcdef12" || sent.Text != "继续下一步" {
		t.Fatalf("chat_send parsed = %+v", sent)
	}

	arch, err := parseBotToolChatArchiveArgs(json.RawMessage(`{"chat_id":"ABCDEF12"}`))
	if err != nil {
		t.Fatalf("chat_archive chat_id alias failed: %v", err)
	}
	if len(arch.ChatIDs) != 1 || arch.ChatIDs[0] != "ABCDEF12" {
		t.Fatalf("chat_archive parsed = %+v", arch)
	}

	rem, err := parseBotToolRememberArgs(json.RawMessage(`{"kind":"note","content":"偏好简短汇报"}`))
	if err != nil {
		t.Fatalf("remember content alias failed: %v", err)
	}
	if rem.Text != "偏好简短汇报" {
		t.Fatalf("remember parsed = %+v", rem)
	}

	hist, _, err := parseBotToolHistoryArgs(json.RawMessage(`{"query":"login"}`))
	if err != nil {
		t.Fatalf("history_search query alias failed: %v", err)
	}
	if hist.Terms != "login" {
		t.Fatalf("history_search parsed = %+v", hist)
	}
}

func TestHandleBotToolChatListIncludesAllProjectChats(t *testing.T) {
	f := newBotToolFixture(t)
	otherBotWork := f.app.freshChatState("Other bot work", "p1")
	otherBotWork.meta.Role = ChatRoleWork
	otherBotWork.meta.BotID = "other-bot"
	archivedChat := f.app.freshChatState("Archived", "p1")
	archivedChat.meta.ArchivedAt = 123456
	f.app.chats = append(f.app.chats, otherBotWork, archivedChat)

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatList, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, ok := raw.(botToolChatListResult)
	if !ok {
		t.Fatalf("result = %T", raw)
	}
	if res.ProjectID != "p1" || res.Total != 4 {
		t.Fatalf("chat_list = %+v", res)
	}
	seen := map[string]bool{}
	for _, c := range res.Chats {
		seen[c.ChatID] = true
		if c.ChatID == f.other.meta.ID {
			t.Fatalf("chat_list leaked another project: %+v", c)
		}
		if c.ChatID == archivedChat.meta.ID {
			t.Fatalf("chat_list included archived chat by default: %+v", c)
		}
	}
	for _, want := range []string{f.bot.meta.ID, f.work.meta.ID, f.person.meta.ID, otherBotWork.meta.ID} {
		if !seen[want] {
			t.Fatalf("missing chat %q in chat_list: %+v", want, res.Chats)
		}
	}

	rawAll, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatList, botToolJSON(t, map[string]any{
		"include_archived": true,
		"limit":            2,
		"offset":           1,
	}))
	if err != nil {
		t.Fatal(err)
	}
	paged := rawAll.(botToolChatListResult)
	if paged.Total != 5 || len(paged.Chats) != 2 || !paged.HasMore || paged.Offset != 1 {
		t.Fatalf("paged chat_list = %+v", paged)
	}
}
