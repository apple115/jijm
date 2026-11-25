package app

import (
	"context"
	"jijm/internal/core"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var archiveTestTime = time.UnixMilli(1_763_400_000_000)

// archiveFixture is one project with a finished person chat, a running chat
// and the project's bot chat, all installed in a fresh document store.
type archiveFixture struct {
	app     *App
	posted  chan func()
	store   DocStore
	done    *chatState
	running *chatState
	bot     *chatState
}

func newArchiveFixture(t *testing.T) *archiveFixture {
	t.Helper()
	return newArchiveFixtureOn(t, &chatDocStore{version: 1})
}

func newArchiveFixtureOn(t *testing.T, store DocStore) *archiveFixture {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "conf", "settings.json"))
	t.Setenv("JIJM_DOCS", "")

	a, posted := appWithDocs(store)
	t.Cleanup(func() { drainPosts(t, posted) })
	a.projects = []Project{{ID: "p1", Name: "Project One", Path: filepath.Join(dir, "p1")}}

	done := newChatState("完成的会话", "p1")
	done.meta.ID = "aaaa0001"
	done.meta.Role = ChatRoleUser

	running := newChatState("正在跑的会话", "p1")
	running.meta.ID = "bbbb0001"
	running.meta.Role = ChatRoleUser
	running.sending = true

	bot := newChatState("项目 bot", "p1")
	bot.meta.ID = "cccc0001"
	bot.meta.Role = ChatRoleBot
	bot.meta.BotID = "p1"

	a.chats = []*chatState{done, running, bot}
	a.activeChatID = done.meta.ID
	metas := a.ChatMetas()
	_, version, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	result, err := SaveChats(context.Background(), store, metas, version, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.chatsLoaded = true
	a.chatsVersion = result.Version
	a.chatsBaseline = cloneChats(result.Items)
	return &archiveFixture{app: a, posted: posted, store: store, done: done, running: running, bot: bot}
}

func groupChatIDs(groups []sidebarProjectGroup) map[string]bool {
	ids := make(map[string]bool)
	for _, group := range groups {
		for _, chat := range group.chats {
			ids[chat.meta.ID] = true
		}
	}
	return ids
}

// TestArchiveHidesChatAndRestoreReturnsIt is the reversible-hide rule: an
// archived chat leaves the sidebar groups and the archive list owns it, and a
// restore puts it back where it was.
func TestArchiveHidesChatAndRestoreReturnsIt(t *testing.T) {
	f := newArchiveFixture(t)
	if !groupChatIDs(f.app.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("the chat is missing before archiving")
	}

	changed, err := f.app.setChatArchived(f.done, true, archiveTestTime)
	if err != nil || !changed {
		t.Fatalf("archive changed=%v err=%v", changed, err)
	}
	if !chatArchived(f.done) || f.done.meta.ArchivedAt != archiveTestTime.UnixMilli() {
		t.Fatalf("archive state %+v", f.done.meta)
	}
	if groupChatIDs(f.app.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("an archived chat is still in the sidebar groups")
	}
	archived := f.app.archivedChats()
	if len(archived) != 1 || archived[0].meta.ID != f.done.meta.ID {
		t.Fatalf("archive list %+v", chatIDsOf(archived))
	}

	// Archiving twice is idempotent: no second write.
	changed, err = f.app.setChatArchived(f.done, true, archiveTestTime.Add(time.Minute))
	if err != nil || changed {
		t.Fatalf("second archive changed=%v err=%v", changed, err)
	}

	changed, err = f.app.setChatArchived(f.done, false, archiveTestTime)
	if err != nil || !changed {
		t.Fatalf("restore changed=%v err=%v", changed, err)
	}
	if chatArchived(f.done) || len(f.app.archivedChats()) != 0 {
		t.Fatalf("chat stayed archived: %+v", f.done.meta)
	}
	if !groupChatIDs(f.app.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("the restored chat did not return to its project group")
	}
}

func chatIDsOf(chats []*chatState) []string {
	out := make([]string, 0, len(chats))
	for _, c := range chats {
		out = append(out, c.meta.ID)
	}
	return out
}

// TestArchiveRepeatIsIdempotentWhileBusy pins the repeat call: once archived,
// a second archive answers "already archived" even if the chat has since
// picked up work — the state it asks for is the one it already has.
func TestArchiveRepeatIsIdempotentWhileBusy(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	f.done.orchWorking = true
	defer func() { f.done.orchWorking = false }()
	changed, err := f.app.setChatArchived(f.done, true, archiveTestTime.Add(time.Minute))
	if err != nil || changed {
		t.Fatalf("repeat archive changed=%v err=%v", changed, err)
	}
	if f.done.meta.ArchivedAt != archiveTestTime.UnixMilli() {
		t.Fatalf("repeat archive moved the stamp: %d", f.done.meta.ArchivedAt)
	}
}

// TestArchivePolicyRefusesRunningWaitingAndBotChats pins the boundary: only a
// settled, person-owned or work chat may be archived.
func TestArchivePolicyRefusesRunningWaitingAndBotChats(t *testing.T) {
	f := newArchiveFixture(t)
	if why := f.app.chatArchiveBlockedReason(f.running); !strings.Contains(why, "running") {
		t.Fatalf("running reason %q", why)
	}
	if _, err := f.app.setChatArchived(f.running, true, archiveTestTime); err == nil {
		t.Fatal("a running chat was archived")
	}

	f.running.sending = false
	f.running.items = []ChatItem{{ID: "q1", Kind: ChatPermission, PermissionState: permissionPending}}
	f.running.touchItems()
	if why := f.app.chatArchiveBlockedReason(f.running); !strings.Contains(why, "waiting") {
		t.Fatalf("waiting reason %q", why)
	}
	if _, err := f.app.setChatArchived(f.running, true, archiveTestTime); err == nil {
		t.Fatal("a waiting chat was archived")
	}

	f.running.items = nil
	f.running.touchItems()
	f.app.runs = []Run{{ID: "r1", ChatID: f.running.meta.ID, State: "live", Status: "working"}}
	if why := f.app.chatArchiveBlockedReason(f.running); !strings.Contains(why, "worker") {
		t.Fatalf("live run reason %q", why)
	}
	f.app.runs = nil

	if why := f.app.chatArchiveBlockedReason(f.bot); !strings.Contains(why, "bot") {
		t.Fatalf("bot reason %q", why)
	}
	if _, err := f.app.setChatArchived(f.bot, true, archiveTestTime); err == nil {
		t.Fatal("a bot chat was archived")
	}

	if changed, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil || !changed {
		t.Fatalf("settled chat archive changed=%v err=%v", changed, err)
	}
}

// TestArchiveStateSurvivesReload re-reads the chats document in a second App:
// the state must come back from persistence, not from memory.
func TestArchiveStateSurvivesReload(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	drainPosts(t, f.posted)

	chats, _, err := LoadChats(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, meta := range chats {
		if meta.ID == f.done.meta.ID {
			found = meta.ArchivedAt == archiveTestTime.UnixMilli()
		}
	}
	if !found {
		t.Fatalf("archived_at did not survive the document: %+v", chats)
	}

	// A restart installs that document in a new App.
	reloaded, posted := appWithDocs(f.store)
	reloaded.loadChats()
	drainPosts(t, posted)
	if c := reloaded.chatByID(f.done.meta.ID); c == nil || !chatArchived(c) {
		t.Fatalf("reload lost the archive state: %+v", reloaded.ChatMetas())
	}
	if ids := chatIDsOf(reloaded.archivedChats()); len(ids) != 1 || ids[0] != f.done.meta.ID {
		t.Fatalf("reloaded archive list %v", ids)
	}
	if groupChatIDs(reloaded.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("a reloaded archived chat is in the sidebar")
	}
}

// TestTurnStartUnarchivesChat is the no-invisible-work rule: speaking into an
// archived chat makes it visible again.
func TestTurnStartUnarchivesChat(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	f.done.orch = &fakeOrch{}
	f.app.runCtx = context.Background()

	f.app.sendTurnFor(f.done, "继续", nil, "")

	if chatArchived(f.done) {
		t.Fatal("a new turn left the chat archived")
	}
	if len(f.app.archivedChats()) != 0 {
		t.Fatalf("archive list %+v", chatIDsOf(f.app.archivedChats()))
	}
	if !groupChatIDs(f.app.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("the chat did not return to the sidebar on its new turn")
	}
}

// TestBotToolChatArchiveHidesRestoresAndPersists is the bot's archive path:
// one done chat disappears from the ordinary lists, appears in the archive
// list, persists to the chats document, and comes back on restore.
func TestBotToolChatArchiveHidesRestoresAndPersists(t *testing.T) {
	f := newArchiveFixture(t)
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{
		"chat_ids": []string{f.done.meta.ID},
	}))
	if err != nil {
		t.Fatal(err)
	}
	result, ok := raw.(botToolChatArchiveResult)
	if !ok {
		t.Fatalf("result %T", raw)
	}
	if !result.Archived || result.Succeeded != 1 || result.Failed != 0 || len(result.Results) != 1 {
		t.Fatalf("result %+v", result)
	}
	item := result.Results[0]
	if !item.OK || !item.Archived || !item.Changed || item.ChatID != f.done.meta.ID {
		t.Fatalf("item %+v", item)
	}
	if !chatArchived(f.done) || groupChatIDs(f.app.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("the archived chat is still in the ordinary list")
	}
	if ids := chatIDsOf(f.app.archivedChats()); len(ids) != 1 || ids[0] != f.done.meta.ID {
		t.Fatalf("archive list %v", ids)
	}
	drainPosts(t, f.posted)
	metas, _, err := LoadChats(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	persisted := false
	for _, meta := range metas {
		if meta.ID == f.done.meta.ID && meta.ArchivedAt > 0 {
			persisted = true
		}
	}
	if !persisted {
		t.Fatalf("archived_at is not in the document: %+v", metas)
	}

	// The same call is idempotent.
	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{
		"chat_ids": []string{f.done.meta.ID}, "archived": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	item = raw.(botToolChatArchiveResult).Results[0]
	if !item.OK || item.Changed {
		t.Fatalf("second archive %+v", item)
	}

	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{
		"chat_ids": []string{f.done.meta.ID}, "archived": false,
	}))
	if err != nil {
		t.Fatal(err)
	}
	item = raw.(botToolChatArchiveResult).Results[0]
	if !item.OK || item.Archived || !item.Changed {
		t.Fatalf("restore %+v", item)
	}
	if chatArchived(f.done) || len(f.app.archivedChats()) != 0 {
		t.Fatal("the chat stayed archived after restore")
	}
	if !groupChatIDs(f.app.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("the restored chat did not return to the ordinary list")
	}
}

// TestBotToolChatArchivePartialBatchReportsEachID checks that a batch is
// validated one id at a time: the done chat is archived and the running and
// bot chats each report their own refusal.
func TestBotToolChatArchivePartialBatchReportsEachID(t *testing.T) {
	f := newArchiveFixture(t)
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{
		"chat_ids": []string{f.done.meta.ID, f.running.meta.ID, f.bot.meta.ID, "ffffffff"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	result, ok := raw.(botToolChatArchiveResult)
	if !ok {
		t.Fatalf("result %T", raw)
	}
	if result.Succeeded != 1 || result.Failed != 3 || len(result.Results) != 4 {
		t.Fatalf("result %+v", result)
	}
	byID := make(map[string]botToolChatArchiveItem)
	for _, item := range result.Results {
		byID[item.ChatID] = item
	}
	if !byID[f.done.meta.ID].OK || !chatArchived(f.done) {
		t.Fatalf("done chat %+v", byID[f.done.meta.ID])
	}
	if byID[f.running.meta.ID].OK || !strings.Contains(byID[f.running.meta.ID].Reason, "running") {
		t.Fatalf("running chat %+v", byID[f.running.meta.ID])
	}
	if byID[f.bot.meta.ID].OK || !strings.Contains(byID[f.bot.meta.ID].Reason, "bot") {
		t.Fatalf("bot chat %+v", byID[f.bot.meta.ID])
	}
	if byID["ffffffff"].OK || byID["ffffffff"].Reason == "" {
		t.Fatalf("missing chat %+v", byID["ffffffff"])
	}
}

// TestBotToolChatArchiveRefusalsAndArgs pins the remaining argument and scope
// rules: ids are required, a never-archived chat stays a no-op on restore,
// and another project's chat is outside the bot's scope.
func TestBotToolChatArchiveRefusalsAndArgs(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{
		"chat_ids": []string{},
	})); err == nil {
		t.Fatal("an empty chat_ids list was accepted")
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{})); err == nil {
		t.Fatal("a missing chat_ids field was accepted")
	}

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{
		"chat_ids": []string{f.done.meta.ID}, "archived": false,
	}))
	if err != nil {
		t.Fatal(err)
	}
	item := raw.(botToolChatArchiveResult).Results[0]
	if !item.OK || item.Changed || item.Archived {
		t.Fatalf("restore of a visible chat %+v", item)
	}

	other := newChatState("别的项目", "p2")
	other.meta.ID = "dddd0001"
	f.app.chats = append(f.app.chats, other)
	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpChatArchive, botToolJSON(t, map[string]any{
		"chat_ids": []string{other.meta.ID},
	}))
	if err != nil {
		t.Fatal(err)
	}
	item = raw.(botToolChatArchiveResult).Results[0]
	if item.OK || item.Reason == "" || chatArchived(other) {
		t.Fatalf("other project chat %+v", item)
	}
}

// TestArchivedChatStaysSilent covers the notification surfaces: a turn end,
// a pending prompt and a worker state on an archived chat do not notify.
func TestArchivedChatStaysSilent(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	c := a.active()
	if _, err := a.setChatArchived(c, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}

	finishNotificationTurn(a, c, "one", false)
	a.notifyChatPrompt(c, "需要批准")
	a.notifyRun(Run{ID: "r1", ChatID: c.meta.ID, Terminal: "t1", Status: "blocked"})
	noNotificationPost(t, posted)
	if _, shown := fake.snapshot(); len(shown) != 0 {
		t.Fatalf("archived chat delivered %d notifications", len(shown))
	}
}

// TestMobileSnapshotOmitsArchivedChats is the phone rule: an archived chat is
// not in the ordinary mobile chat list.
func TestMobileSnapshotOmitsArchivedChats(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	snapshot := f.app.Snapshot()
	for _, chat := range snapshot.Chats {
		if chat.ID == f.done.meta.ID {
			t.Fatalf("the mobile snapshot still lists %s", chat.ID)
		}
	}
}

func TestArchiveSurvivesRealDocumentRestart(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	svc := mustOpenLocalDocs(t, dir)
	f := newArchiveFixtureOn(t, svc)

	if _, err := f.app.applyChatArchive(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	if err := f.app.persistChatsNow(ctx); err != nil {
		t.Fatal(err)
	}
	metas, _, err := LoadChats(ctx, svc)
	if err != nil {
		t.Fatal(err)
	}
	persisted := false
	for _, meta := range metas {
		if meta.ID == f.done.meta.ID {
			persisted = meta.ArchivedAt == archiveTestTime.UnixMilli()
		}
	}
	if !persisted {
		t.Fatalf("archived_at did not reach the workspace document: %+v", metas)
	}

	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	chats, version, err := LoadChats(ctx, reopened)
	if err != nil {
		t.Fatal(err)
	}
	restarted, posted := appWithDocs(reopened)
	restarted.applyLoadedChats(chats, version)
	drainPosts(t, posted)

	c := restarted.chatByID(f.done.meta.ID)
	if c == nil || !chatArchived(c) {
		t.Fatalf("restart lost the archive: %+v", restarted.ChatMetas())
	}
	if groupChatIDs(restarted.sidebarProjectGroups())[f.done.meta.ID] {
		t.Fatal("a restarted archived chat is in the sidebar")
	}
	if ids := chatIDsOf(restarted.archivedChats()); len(ids) != 1 || ids[0] != f.done.meta.ID {
		t.Fatalf("restarted archive list %v", ids)
	}
	for _, summary := range restarted.Snapshot().Chats {
		if summary.ID == f.done.meta.ID {
			t.Fatal("the restarted mobile snapshot lists an archived chat")
		}
	}
}

func TestArchiveSurvivesRemoteChatAdoption(t *testing.T) {
	ctx := context.Background()
	svc := mustOpenLocalDocs(t, t.TempDir())
	f := newArchiveFixtureOn(t, svc)
	if _, err := f.app.applyChatArchive(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	if err := f.app.persistChatsNow(ctx); err != nil {
		t.Fatal(err)
	}

	remote, _, err := LoadChats(ctx, svc)
	if err != nil {
		t.Fatal(err)
	}
	local := f.app.ChatMetas()
	merged, _ := core.MergeDocList(f.app.chatsBaseline, local, remote, chatID, sameChat)
	f.app.adoptChatMetas(merged, local)

	if c := f.app.chatByID(f.done.meta.ID); c == nil || !chatArchived(c) {
		t.Fatal("a remote chat-list adoption cleared the archive")
	}
	if ids := chatIDsOf(f.app.archivedChats()); len(ids) != 1 || ids[0] != f.done.meta.ID {
		t.Fatalf("archive list after adoption %v", ids)
	}
}

func TestTurnStartUnarchivesRealDocument(t *testing.T) {
	ctx := context.Background()
	svc := mustOpenLocalDocs(t, t.TempDir())
	f := newArchiveFixtureOn(t, svc)
	if _, err := f.app.applyChatArchive(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	if err := f.app.persistChatsNow(ctx); err != nil {
		t.Fatal(err)
	}

	f.app.unarchiveChatForTurn(f.done)
	drainPosts(t, f.posted)
	if err := f.app.persistChatsNow(ctx); err != nil {
		t.Fatal(err)
	}
	if chatArchived(f.done) {
		t.Fatal("the turn left the chat archived in memory")
	}
	metas, _, err := LoadChats(ctx, svc)
	if err != nil {
		t.Fatal(err)
	}
	for _, meta := range metas {
		if meta.ID == f.done.meta.ID {
			if meta.ArchivedAt != 0 {
				t.Fatalf("the turn left archived_at %d in the document", meta.ArchivedAt)
			}
			return
		}
	}
	t.Fatalf("chat %s missing from the document: %+v", f.done.meta.ID, metas)
}
