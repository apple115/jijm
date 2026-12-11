package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

// closeRecorder reports when a chat's sidecar is closed.
type closeRecorder struct {
	turns  chan string
	closed chan struct{}
}

func (c *closeRecorder) Turn(_ context.Context, text string, _ ...claude.Image) error {
	c.turns <- text
	return nil
}

func (c *closeRecorder) Interrupt(context.Context) error { return nil }

func (c *closeRecorder) Close() error {
	select {
	case c.closed <- struct{}{}:
	default:
	}
	return nil
}

func (c *closeRecorder) Events() <-chan claude.Message { return nil }

func TestSendOnlyReachesTheActiveChat(t *testing.T) {
	a := New("")
	active := newChatState("chat 1", "")
	background := newChatState("chat 2", "")
	a.chats = []*chatState{active, background}
	a.activeChatID = active.meta.ID
	a.loadActiveMirror(active)

	activeOrch := &fakeOrch{turns: make(chan string, 1)}
	backgroundOrch := &fakeOrch{turns: make(chan string, 1)}
	active.orch = activeOrch
	background.orch = backgroundOrch

	a.send("hello there")

	if len(active.items) != 1 || active.items[0].Text != "hello there" {
		t.Fatalf("active items %+v", active.items)
	}
	if len(background.items) != 0 {
		t.Fatalf("background items %+v", background.items)
	}
	select {
	case got := <-activeOrch.turns:
		if got != "hello there" {
			t.Fatalf("turn %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the active chat's orchestrator never received the turn")
	}
	select {
	case got := <-backgroundOrch.turns:
		t.Fatalf("the background chat received %q", got)
	default:
	}
	if !active.orchWorking || !a.orchWorking {
		t.Fatal("the active chat should show the working spinner")
	}
	if active.meta.Title != "hello there" {
		t.Fatalf("title %q", active.meta.Title)
	}
}

func TestSelectChatSwapsTheMirrorAndKeepsDrafts(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	first.items = []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "one"}}
	first.orchWorking = true
	first.draft = "draft one"
	second.items = []ChatItem{{ID: "msg:2", Kind: ChatUser, Text: "two"}}
	second.draft = "draft two"
	a.chats = []*chatState{first, second}
	a.chatsLoaded = true

	a.loadActiveMirror(first)
	a.selectChat(second.meta.ID)

	if a.activeChatID != second.meta.ID || a.draft != "draft two" {
		t.Fatalf("active %q draft %q", a.activeChatID, a.draft)
	}
	if a.orchWorking || len(a.chat) != 1 || a.chat[0].Text != "two" {
		t.Fatalf("mirror working=%v chat=%+v", a.orchWorking, a.chat)
	}
	if first.draft != "draft one" {
		t.Fatalf("first draft lost: %q", first.draft)
	}

	a.selectChat(first.meta.ID)
	if a.draft != "draft one" || !a.orchWorking || a.chat[0].Text != "one" {
		t.Fatalf("back draft %q working %v chat %+v", a.draft, a.orchWorking, a.chat)
	}
}

func TestNewChatInheritsTheProjectAndBecomesActive(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "app", Path: "/tmp/app"}}
	first := newChatState("chat 1", "p1")
	a.chats = []*chatState{first}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.newChat()

	if len(a.chats) != 2 || a.chats[0] != first {
		t.Fatalf("chats %d", len(a.chats))
	}
	second := a.chats[1]
	if a.active() != second || second.meta.ProjectID != "p1" {
		t.Fatalf("new chat %+v active %+v", second.meta, a.active().meta)
	}
	if second.meta.Title != "chat 2" {
		t.Fatalf("title %q", second.meta.Title)
	}
}

func TestProjectSwitchKeepsTheBusySourceChat(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "app", Path: "/tmp/app"},
		{ID: "p2", Name: "docs", Path: "/tmp/docs"}}
	c := newChatState("chat 1", "p1")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.orchWorking = true
	a.mirrorActive(c)

	a.selectProject("p2")

	if c.meta.ProjectID != "p1" || !c.orchWorking || a.active() == c || a.selectedProjectID != "p2" {
		t.Fatalf("source %+v active %+v selected %q", c.meta, a.active().meta, a.selectedProjectID)
	}
	if len(a.notices) != 0 {
		t.Fatalf("notices %+v", a.notices)
	}
}

func TestProjectSwitchPreservesExistingChatBindings(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "app", Path: "/tmp/app"},
		{ID: "p2", Name: "docs", Path: "/tmp/docs"}}
	first := newChatState("chat 1", "p1")
	second := newChatState("chat 2", "p1")
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.selectProject("p2")

	if a.active() == first || a.active() == second || a.active().meta.ProjectID != "p2" || a.selectedProjectID != "p2" {
		t.Fatalf("active chat %+v selected %q", a.active().meta, a.selectedProjectID)
	}
	if first.meta.ProjectID != "p1" || second.meta.ProjectID != "p1" {
		t.Fatalf("source bindings changed: %q %q", first.meta.ProjectID, second.meta.ProjectID)
	}
}

func TestDeleteChatClosesOnlyItsSidecar(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	firstOrch := &closeRecorder{turns: make(chan string, 1), closed: make(chan struct{}, 1)}
	secondOrch := &closeRecorder{turns: make(chan string, 1), closed: make(chan struct{}, 1)}
	first.orch = firstOrch
	second.orch = secondOrch
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.deleteChat(second.meta.ID)

	select {
	case <-secondOrch.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the deleted chat's sidecar was not closed")
	}
	select {
	case <-firstOrch.closed:
		t.Fatal("the surviving chat's sidecar was closed")
	default:
	}
	if first.orch != firstOrch {
		t.Fatal("the surviving chat lost its sidecar")
	}
}

func TestRunCardsRouteToTheirChat(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.chatsLoaded = true
	a.runs = []Run{
		{ID: "a", ChatID: first.meta.ID},
		{ID: "b", ChatID: second.meta.ID},
		{ID: "c"}, // unlabelled: sidebar only once the document loaded
	}

	a.syncChats()

	if len(first.items) != 1 || first.items[0].RunID != "a" {
		t.Fatalf("first items %+v", first.items)
	}
	if len(second.items) != 1 || second.items[0].RunID != "b" {
		t.Fatalf("second items %+v", second.items)
	}
	if len(a.chat) != 1 || a.chat[0].RunID != "a" {
		t.Fatalf("active mirror %+v", a.chat)
	}
	for _, c := range a.chats {
		for _, item := range c.items {
			if item.Kind == ChatRun && item.RunID == "c" {
				t.Fatal("an unlabelled run must not appear in a chat after the document loads")
			}
		}
	}
}

func TestStartFailureKeepsPendingForRetry(t *testing.T) {
	a := New("")
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.pending = []pendingTurn{{text: "one"}, {text: "two"}}
	c.orchStarting = true
	c.orchWorking = true
	c.sending = true
	a.mirrorActive(c)

	a.failChatStart(c, c.generation, "", chatengine.Claude, "", errors.New("boom"))

	if len(c.pending) != 2 || c.pending[0].text != "one" || c.pending[1].text != "two" {
		t.Fatalf("pending lost: %v", c.pending)
	}
	if c.sending || c.orchWorking || c.orchStarting || c.orchErr != "boom" {
		t.Fatalf("chat after failure %+v", c)
	}
	if len(a.notices) != 1 || !a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, "可重试") {
		t.Fatalf("notices %+v", a.notices)
	}

	// The retry path delivers the kept turns in order instead of dropping
	// messages that already appeared in the conversation.
	orch := &fakeOrch{turns: make(chan string, 2)}
	a.flushChatPending(c, orch, c.generation)
	for _, want := range []string{"one", "two"} {
		select {
		case got := <-orch.turns:
			if got != want {
				t.Fatalf("turn %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("pending turn %q was never sent", want)
		}
	}
	if len(c.pending) != 0 {
		t.Fatalf("pending after flush: %v", c.pending)
	}
}

func TestApplyLoadedChatsKeepsChatsMadeBeforeTheDocument(t *testing.T) {
	a := New("")
	early := newChatState("early work", "")
	early.items = []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "hello"}}
	orch := &closeRecorder{turns: make(chan string, 1), closed: make(chan struct{}, 1)}
	early.orch = orch
	a.chats = []*chatState{early}
	a.activeChatID = early.meta.ID
	a.loadActiveMirror(early)

	a.applyLoadedChats([]Chat{{ID: "abcdef01", Title: "loaded"}}, 4)

	if a.chatByID(early.meta.ID) != early {
		t.Fatal("the chat made before the document was dropped")
	}
	if early.orch != orch {
		t.Fatal("the early chat lost its sidecar")
	}
	select {
	case <-orch.closed:
		t.Fatal("the early chat's sidecar was stopped")
	default:
	}
	if len(a.chats) != 2 || a.chats[0].meta.ID != "abcdef01" {
		t.Fatalf("merged chats %+v", a.chats)
	}
	if !a.chatsDirty {
		t.Fatal("the merged chat was not scheduled for saving")
	}
}

func TestApplyLoadedChatsDropsTheUntouchedStartupChat(t *testing.T) {
	a := New("")
	placeholderID := a.chats[0].meta.ID

	a.applyLoadedChats([]Chat{{ID: "abcdef01", Title: "loaded"}}, 1)

	if len(a.chats) != 1 || a.chats[0].meta.ID != "abcdef01" {
		t.Fatalf("chats %+v", a.chats)
	}
	if a.chatByID(placeholderID) != nil {
		t.Fatal("an untouched startup chat survived a loaded document")
	}
}

// failingSession reports turns and fails the one after failAt successful
// ones.
type failingSession struct {
	mu     sync.Mutex
	turns  []string
	failAt int
}

func (f *failingSession) Turn(_ context.Context, text string, _ ...claude.Image) error {
	f.mu.Lock()
	f.turns = append(f.turns, text)
	n := len(f.turns)
	f.mu.Unlock()
	if n > f.failAt {
		return errors.New("boom")
	}
	return nil
}

func (f *failingSession) Interrupt(context.Context) error { return nil }
func (f *failingSession) Close() error                    { return nil }
func (f *failingSession) Events() <-chan claude.Message   { return nil }

func (f *failingSession) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.turns...)
}

func TestFlushChatPendingKeepsTheFailedTurnAndThoseAfterIt(t *testing.T) {
	a := New("")
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	c.pending = []pendingTurn{{text: "one"}, {text: "two"}, {text: "three"}}
	c.sending = true
	c.orchWorking = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	orch := &failingSession{failAt: 1} // "one" succeeds, "two" fails
	a.flushChatPending(c, orch, c.generation)

	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the flush never reported its failure")
	}
	if got := c.pending; len(got) != 2 || got[0].text != "two" || got[1].text != "three" {
		t.Fatalf("pending %v, want [two three]", got)
	}
	if got := orch.sent(); !slices.Equal(got, []string{"one", "two"}) {
		t.Fatalf("sent %v", got)
	}
	if c.sending || c.orchWorking {
		t.Fatalf("the chat is still busy: %+v", c)
	}
}

func TestLegacyProjectDoesNotBackfillLoadedChats(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "app", Path: "/tmp/app"}}
	a.projectsLoaded = true
	a.restoreSettings(settingsState{SelectedProject: "p1"})

	a.applyLoadedChats([]Chat{{ID: "abcdef01", Title: "chat 1"}}, 2)

	c := a.chats[0]
	if c.meta.ProjectID != "" {
		t.Fatalf("loaded chat inherited %q", c.meta.ProjectID)
	}
	if a.selectedProjectID != "" {
		t.Fatalf("selection %q", a.selectedProjectID)
	}
	waitSettings()
	if got := loadSettings().SelectedProject; got != "" {
		t.Fatalf("stale selected_project %q", got)
	}
}

func TestLegacyProjectSeedsOnlyTheDefaultChat(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "app", Path: "/tmp/app"}}
	a.projectsLoaded = true
	a.restoreSettings(settingsState{SelectedProject: "p1"})

	a.applyLoadedChats(nil, 0)

	if got := a.chats[0].meta.ProjectID; got != "p1" {
		t.Fatalf("default chat project %q", got)
	}
	if a.selectedProjectID != "p1" {
		t.Fatalf("selection %q", a.selectedProjectID)
	}
	waitSettings()
}

func TestLegacySessionSeedsTheDefaultChat(t *testing.T) {
	a := New("")
	a.restoreSettings(settingsState{SessionID: "sess-old"})

	a.applyLoadedChats(nil, 0)

	if got := a.chats[0].meta.SessionID; got != "sess-old" {
		t.Fatalf("default chat session %q", got)
	}
	if a.restoreSessionID != "" {
		t.Fatalf("legacy session not folded: %q", a.restoreSessionID)
	}
}

// TestLegacySessionSeedsAnIneligibleChat checks the chat that adopts the
// single-chat settings' session: that conversation predates automatic
// titles, so it must never rename itself even though this build created the
// row.
func TestLegacySessionSeedsAnIneligibleChat(t *testing.T) {
	a := New("")
	a.restoreSettings(settingsState{SessionID: "sess-old"})

	a.applyLoadedChats(nil, 0)

	if got := a.chats[0].meta.SessionID; got != "sess-old" {
		t.Fatalf("default chat session %q", got)
	}
	if a.chats[0].meta.AutoTitle {
		t.Fatal("a legacy session became auto-title eligible")
	}
}

func TestDeletedProjectIsClearedFromEveryChat(t *testing.T) {
	settingsFile(t)
	// Only the workspace tombstone unbinds a chat; a project missing from a
	// possibly stale list must keep its chats.
	svc := mustOpenLocalDocs(t, t.TempDir())
	writeLocalProjects(t, svc, []Project{
		{ID: "p1", Name: "app", Path: "/tmp/app"},
		{ID: "p2", Name: "docs", Path: "/tmp/docs"},
	})
	writeLocalProjects(t, svc, []Project{{ID: "p2", Name: "docs", Path: "/tmp/docs"}})
	a := New("")
	a.localDocs = svc
	a.projects = svc.ProjectList()
	a.projectsLoaded = true
	first := newChatState("chat 1", "p1")
	second := newChatState("chat 2", "p1")
	third := newChatState("chat 3", "p2")
	a.chats = []*chatState{first, second, third}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.syncOrchestratorProject()

	if first.meta.ProjectID != "" || second.meta.ProjectID != "" {
		t.Fatalf("deleted project kept: %q %q", first.meta.ProjectID, second.meta.ProjectID)
	}
	if third.meta.ProjectID != "p2" {
		t.Fatalf("live project lost: %q", third.meta.ProjectID)
	}
	if a.selectedProjectID != "" {
		t.Fatalf("selection %q", a.selectedProjectID)
	}
	waitSettings()
	if got := loadSettings().SelectedProject; got != "" {
		t.Fatalf("stale selected_project %q", got)
	}
}

func TestTurnEndAlignsAnIdleChatProject(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.projects = []Project{{ID: "p2", Name: "docs", Path: "/tmp/docs"}}
	c := newChatState("chat 1", "p2")
	c.orch = &fakeOrch{turns: make(chan string, 1)}
	c.orchProjectID = "p1"
	c.orchWorking = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.onClaudeFor(c, claude.Message{Type: "turn_end"})

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("turn_end did not restart the sidecar for the new project")
	}
}

func TestTurnEndKeepsAnAlignedChat(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	c := newChatState("chat 1", "p1")
	c.orch = &fakeOrch{turns: make(chan string, 1)}
	c.orchProjectID = "p1"
	c.orchEffort = c.meta.Effort
	c.orchWorking = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.onClaudeFor(c, claude.Message{Type: "turn_end"})

	select {
	case <-started:
		t.Fatal("an aligned sidecar must not restart")
	case <-time.After(150 * time.Millisecond):
	}
}

// TestHCReconnectForgetsTheOldChatDocument covers a changed hc path: the
// new hc has its own jijm.chats, so the old server's version and merge
// base must never be the ones used for the first write there.
func TestHCReconnectForgetsTheOldChatDocument(t *testing.T) {
	t.Cleanup(waitSettings)
	ctx := context.Background()
	oldStore := newMemDocStore()
	if _, err := SaveChats(ctx, oldStore,
		[]Chat{{ID: "aaaaaaaa", Title: "old"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(oldStore)
	oldChats, oldVersion, err := LoadChats(ctx, oldStore)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(oldChats, oldVersion)
	// The settings patch queued by the load reads the chat pointer; let it
	// finish before the second load mutates that chat.
	waitSettings()
	a.historyTried["aaaaaaaa"] = true
	a.chatsLoading = true
	a.chatsSaving = true

	a.resetChatDocuments()

	if a.chatsLoaded || a.chatsVersion != 0 || a.chatsBaseline != nil {
		t.Fatalf("old document state survived: loaded %v version %d baseline %v",
			a.chatsLoaded, a.chatsVersion, a.chatsBaseline)
	}
	if a.chatsLoading || a.chatsSaving {
		t.Fatal("the old server's busy flags survived the reconnect")
	}
	if len(a.historyTried) != 0 {
		t.Fatalf("old history attempts survived: %v", a.historyTried)
	}

	// The new server's document arrives with its own version. The save it
	// triggers must carry that version, not the old server's CAS token.
	newStore := newMemDocStore()
	newStore.setRaw(ChatsDoc,
		`{"chats":[{"id":"bbbbbbbb","title":"fresh","created":2}]}`, 7)
	rec := &gatedDocStore{DocStore: newStore}
	a.docsOverride = rec
	a.loadChats()
	drainPosts(t, posted)

	version, ok := rec.firstSetVersion()
	if !ok {
		t.Fatal("the merged list was never written to the new server")
	}
	if version != 7 {
		t.Fatalf("write used version %d, want the new document's 7", version)
	}
	if a.chatsVersion != 8 {
		t.Fatalf("version after the write %d, want 8", a.chatsVersion)
	}
}

// TestChatsWriteFromTheOldServerIsDroppedAfterReconnect covers a save
// that was already in flight when the hc path changed: its result carries
// the old server's version and must not become the new server's state.
func TestChatsWriteFromTheOldServerIsDroppedAfterReconnect(t *testing.T) {
	t.Cleanup(waitSettings)
	ctx := context.Background()
	oldStore := newMemDocStore()
	if _, err := SaveChats(ctx, oldStore,
		[]Chat{{ID: "aaaaaaaa", Title: "old"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(oldStore)
	chats, version, err := LoadChats(ctx, oldStore)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats, version)

	gate := make(chan struct{})
	gated := &gatedDocStore{DocStore: oldStore, setGate: gate}
	a.docsOverride = gated
	a.chats[0].meta.Title = "local edit"
	a.saveChats() // held inside the old server's DocSet

	newStore := newMemDocStore()
	newStore.setRaw(ChatsDoc,
		`{"chats":[{"id":"bbbbbbbb","title":"fresh","created":2}]}`, 7)
	a.docsOverride = newStore
	a.resetChatDocuments()

	close(gate)
	waitPost(t, posted) // the old write's result arrives late

	if a.chatsLoaded || a.chatsVersion != 0 || a.chatsBaseline != nil {
		t.Fatalf("the old server's result was adopted: loaded %v version %d baseline %v",
			a.chatsLoaded, a.chatsVersion, a.chatsBaseline)
	}
}

// TestChatsReadFromTheOldServerIsDroppedAfterReconnect covers a read
// racing a path change: the old document must not be installed as the new
// server's chat list.
func TestChatsReadFromTheOldServerIsDroppedAfterReconnect(t *testing.T) {
	t.Cleanup(waitSettings)
	ctx := context.Background()
	oldStore := newMemDocStore()
	if _, err := SaveChats(ctx, oldStore,
		[]Chat{{ID: "aaaaaaaa", Title: "old"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	gated := &gatedDocStore{DocStore: oldStore, getGate: gate}
	a, posted := appWithDocs(gated)

	a.reloadChats() // the read is held inside the old server's DocGet

	newStore := newMemDocStore()
	newStore.setRaw(ChatsDoc,
		`{"chats":[{"id":"bbbbbbbb","title":"fresh","created":2}]}`, 7)
	a.docsOverride = newStore
	a.resetChatDocuments()

	close(gate)
	waitPost(t, posted) // the old read's result arrives late

	if a.chatsLoaded || a.chatsVersion != 0 || a.chatsBaseline != nil {
		t.Fatalf("the old server's document was installed: loaded %v version %d baseline %v",
			a.chatsLoaded, a.chatsVersion, a.chatsBaseline)
	}
}

// TestMergeRemovalStopsTheChatSidecarAndPanels covers a three-way merge
// that deletes a chat: its sidecar, tool groups, history attempt and
// attached terminal panel must go with it.
func TestMergeRemovalStopsTheChatSidecarAndPanels(t *testing.T) {
	a := New("")
	keep := newChatState("keep", "")
	gone := newChatState("gone", "")
	gone.items = []ChatItem{{Kind: ChatTool, ID: "tool-1"}}
	rec := &closeRecorder{turns: make(chan string, 1), closed: make(chan struct{}, 1)}
	gone.orch = rec
	a.chats = []*chatState{keep, gone}
	a.activeChatID = keep.meta.ID
	a.loadActiveMirror(keep)
	a.toolGroups["tool-1"] = true
	a.historyTried[gone.meta.ID] = true
	a.runs = []Run{{ID: "run-1", ChatID: gone.meta.ID}}
	a.terminal.runID = "run-1"
	a.terminal.phase = terminalConnecting

	a.adoptChatMetas([]Chat{keep.meta}, []Chat{keep.meta, gone.meta})

	if len(a.chats) != 1 || a.chats[0] != keep {
		t.Fatalf("chats after the merge: %+v", a.chats)
	}
	select {
	case <-rec.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the removed chat's sidecar was not stopped")
	}
	if a.toolGroups["tool-1"] {
		t.Fatal("the removed chat's tool group survived")
	}
	if a.historyTried[gone.meta.ID] {
		t.Fatal("the removed chat's history attempt survived")
	}
	if a.terminal.runID != "" || a.terminal.phase != terminalIdle {
		t.Fatalf("the removed chat's terminal panel survived: %+v", a.terminal)
	}
}
