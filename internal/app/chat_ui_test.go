package app

import (
	"context"
	"errors"
	"sync"
	"testing"

	"jijm/internal/claude"
	"jijm/internal/remote"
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

func TestNewChatInheritsTheProjectAndBecomesActive(t *testing.T) {
	a := New("")
	// A chat needs a workspace to write its row and a host to run on: the
	// shell never keeps one of its own.
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host"}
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
