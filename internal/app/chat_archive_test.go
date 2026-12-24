package app

import (
	"context"
	"errors"
	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/hc"
	"path/filepath"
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
	f.done.sending = true
	defer func() { f.done.sending = false }()
	changed, err := f.app.setChatArchived(f.done, true, archiveTestTime.Add(time.Minute))
	if err != nil || changed {
		t.Fatalf("repeat archive changed=%v err=%v", changed, err)
	}
	if f.done.meta.ArchivedAt != archiveTestTime.UnixMilli() {
		t.Fatalf("repeat archive moved the stamp: %d", f.done.meta.ArchivedAt)
	}
}

// TestArchivePolicyAllowsBusyChatsAndShowsTheirStatus pins the boundary: the
// menu still says what a running, waiting or worker-busy chat is doing, but
// archiving goes through. Only the bot's own conversation is refused.
func TestArchivePolicyAllowsBusyChatsAndShowsTheirStatus(t *testing.T) {
	f := newArchiveFixture(t)
	if got := f.app.chatArchiveStatusLabel(f.running); got != "运行中" {
		t.Fatalf("running status %q", got)
	}
	if changed, err := f.app.setChatArchived(f.running, true, archiveTestTime); err != nil || !changed {
		t.Fatalf("running chat archive changed=%v err=%v", changed, err)
	}
	if !chatArchived(f.running) {
		t.Fatal("a running chat was not archived")
	}

	f.running.meta.ArchivedAt = 0
	f.running.sending = false
	f.running.items = []ChatItem{{ID: "q1", Kind: ChatPermission, PermissionState: permissionPending}}
	f.running.touchItems()
	if got := f.app.chatArchiveStatusLabel(f.running); got != "等待回答" {
		t.Fatalf("waiting status %q", got)
	}
	if changed, err := f.app.setChatArchived(f.running, true, archiveTestTime); err != nil || !changed {
		t.Fatalf("waiting chat archive changed=%v err=%v", changed, err)
	}
	if !chatArchived(f.running) {
		t.Fatal("a waiting chat was not archived")
	}

	f.running.meta.ArchivedAt = 0
	f.running.items = nil
	f.running.touchItems()
	f.app.runs = []Run{{ID: "r1", ChatID: f.running.meta.ID, State: "live", Status: "working"}}
	if got := f.app.chatArchiveStatusLabel(f.running); got != "worker 运行中" {
		t.Fatalf("live run status %q", got)
	}
	if changed, err := f.app.setChatArchived(f.running, true, archiveTestTime); err != nil || !changed {
		t.Fatalf("worker-busy chat archive changed=%v err=%v", changed, err)
	}
	if !chatArchived(f.running) {
		t.Fatal("a worker-busy chat was not archived")
	}
	f.app.runs = nil

	if _, err := f.app.setChatArchived(f.bot, true, archiveTestTime); err == nil {
		t.Fatal("a bot chat was archived")
	}
}

// TestArchiveStateSurvivesReload re-reads the chats document in a second App:
// the state must come back from persistence, not from memory.
func TestArchiveRefusalUsesTheSharedPolicySentinel(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.app.applyChatArchive(f.bot, true, archiveTestTime); !errors.Is(err, ErrChatArchiveRefused) {
		t.Fatalf("error = %v, want ErrChatArchiveRefused", err)
	} else if !errors.Is(err, bottools.ErrPolicy) {
		t.Fatalf("error = %v, want the shared bottools.ErrPolicy", err)
	}
}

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

// TestArchivedChatStaysSilent covers the notification surfaces: a turn end,
// a pending prompt and a worker state on an archived chat do not notify.
func TestArchivedChatStaysSilent(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	c := a.active()
	if _, err := a.setChatArchived(c, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}

	a.notifyChatPrompt(c, "需要批准")
	a.notifyRun(Run{ID: "r1", ChatID: c.meta.ID, Terminal: "t1", Status: "blocked"})
	noNotificationPost(t, posted)
	if _, shown := fake.snapshot(); len(shown) != 0 {
		t.Fatalf("archived chat delivered %d notifications", len(shown))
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

// TestTurnStartKeepsChatArchived pins spec 2026-12-24 §5.1: a new message
// arriving at an archived chat (here: a remote turn starting through
// sendRemoteTurn, the path that used to auto-unarchive on turn start)
// does not cancel the archive. The stamp survives in memory and in the
// document; only an explicit un-archive restores the chat.
func TestTurnStartKeepsChatArchived(t *testing.T) {
	ctx := context.Background()
	svc := mustOpenLocalDocs(t, t.TempDir())
	f := newArchiveFixtureOn(t, svc)
	if _, err := f.app.applyChatArchive(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	if err := f.app.persistChatsNow(ctx); err != nil {
		t.Fatal(err)
	}

	// A turn on a host-bound chat: binding it first keeps sendRemoteTurn
	// on its append path instead of its "still connecting" bail-out.
	f.done.meta.HostID = "host-turn-test"
	f.app.sendRemoteTurn(f.done, "回合开始的新消息", nil, nil)
	drainPosts(t, f.posted)
	if err := f.app.persistChatsNow(ctx); err != nil {
		t.Fatal(err)
	}
	if !chatArchived(f.done) || f.done.meta.ArchivedAt != archiveTestTime.UnixMilli() {
		t.Fatalf("the turn moved the archive stamp: %+v", f.done.meta)
	}
	metas, _, err := LoadChats(ctx, svc)
	if err != nil {
		t.Fatal(err)
	}
	for _, meta := range metas {
		if meta.ID == f.done.meta.ID {
			if meta.ArchivedAt != archiveTestTime.UnixMilli() {
				t.Fatalf("the turn left archived_at %d in the document, want the archive stamp %d", meta.ArchivedAt, archiveTestTime.UnixMilli())
			}
			return
		}
	}
	t.Fatalf("chat %s missing from the document: %+v", f.done.meta.ID, metas)
}

// TestArchiveRunningWorkerRemovesItsHCWorker pins the busy-archive path: the
// status says worker 运行中, the archive still goes through, and only the
// archived chat's hc worker is killed and removed from hc.
func TestArchiveRunningWorkerRemovesItsHCWorker(t *testing.T) {
	f := newArchiveFixture(t)
	f.running.sending = false
	worker := hc.Terminal{Address: "t7", State: "live", Labels: map[string]string{
		"jijm.chat": f.running.meta.ID, "jijm.run": "r1", "jijm.kind": "claude",
	}}
	other := hc.Terminal{Address: "t8", State: "live", Labels: map[string]string{
		"jijm.chat": f.done.meta.ID, "jijm.run": "r2", "jijm.kind": "codex",
	}}
	fake := &fakeWorkerAPI{seq: 2, terminal: []hc.Terminal{worker, other}}
	f.app.hcWorker = fake
	f.app.runs = []Run{{ID: "r1", ChatID: f.running.meta.ID, Terminal: "t7", State: "live", Status: "working"}}

	if got := f.app.chatArchiveStatusLabel(f.running); got != "worker 运行中" {
		t.Fatalf("status = %q, want worker 运行中", got)
	}
	changed, err := f.app.setChatArchived(f.running, true, archiveTestTime)
	if err != nil || !changed {
		t.Fatalf("archive changed=%v err=%v", changed, err)
	}
	if !chatArchived(f.running) {
		t.Fatal("the busy chat was not archived")
	}
	waitFor(t, "chat worker removed from hc", 2*time.Second, func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.removed) > 0
	})
	fake.mu.Lock()
	killed := append([]string(nil), fake.killed...)
	removed := append([]string(nil), fake.removed...)
	fake.mu.Unlock()
	if len(killed) != 1 || killed[0] != "t7" {
		t.Fatalf("killed = %v, want [t7]", killed)
	}
	if len(removed) != 1 || removed[0] != "t7" {
		t.Fatalf("removed = %v, want [t7]", removed)
	}
}

// Archiving the active chat from the middle of the sidebar lands on the
// chat right below it in the displayed list — general group first, then
// project groups — not on the newest chat at the top. Archiving the last
// row lands on the one above it, and archiving a chat that is not active
// leaves the active one alone.
func TestArchiveActiveChatSelectsNeighbourBelowInSidebarOrder(t *testing.T) {
	build := func() (*App, map[string]*chatState) {
		a := New("")
		a.projects = []Project{{ID: "p1", Name: "Project One", Path: filepath.Join(t.TempDir(), "p1")}}
		mk := func(id, projectID string, updated int64) *chatState {
			return &chatState{meta: Chat{ID: id, Title: id, ProjectID: projectID, Updated: updated}}
		}
		chats := map[string]*chatState{
			"g1": mk("g1", "", 40),
			"g2": mk("g2", "", 30),
			"g3": mk("g3", "", 20),
			// Newest overall, but displayed below the whole general group.
			"p1new": mk("p1new", "p1", 50),
		}
		a.chats = []*chatState{chats["g1"], chats["g2"], chats["g3"], chats["p1new"]}
		return a, chats
	}

	a, chats := build()
	a.activeChatID = "g2"
	a.archiveChatFromSidebar(chats["g2"])
	if a.activeChatID != "g3" {
		t.Fatalf("archiving the middle row selected %q, want the row below it g3", a.activeChatID)
	}

	a, chats = build()
	a.activeChatID = "p1new"
	a.archiveChatFromSidebar(chats["p1new"])
	if a.activeChatID != "g3" {
		t.Fatalf("archiving the last row selected %q, want the row above it g3", a.activeChatID)
	}

	a, chats = build()
	a.activeChatID = "g1"
	a.archiveChatFromSidebar(chats["g3"])
	if a.activeChatID != "g1" {
		t.Fatalf("archiving a non-active chat moved the active chat to %q, want g1", a.activeChatID)
	}
}
