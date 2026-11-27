package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/hc"
)

// memDocStore is one hc document store with real CAS versions. Two test
// instances sharing it stand for two jijm processes talking to the same hc.
type memDocStore struct {
	mu   sync.Mutex
	docs map[string]memDoc
}

type memDoc struct {
	value   json.RawMessage
	version uint64
}

func newMemDocStore() *memDocStore {
	return &memDocStore{docs: make(map[string]memDoc)}
}

func (m *memDocStore) DocGet(_ context.Context, name string) (json.RawMessage, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[name]
	if !ok {
		return nil, 0, &hc.RPCError{Code: -32000, Message: "not_found"}
	}
	return append(json.RawMessage(nil), d.value...), d.version, nil
}

func (m *memDocStore) DocSet(_ context.Context, name string, value any, version uint64) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.docs[name]
	if version != current.version {
		return 0, &hc.RPCError{Code: -32000, Message: "document version conflict"}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return 0, err
	}
	current.version++
	current.value = raw
	m.docs[name] = current
	return current.version, nil
}

// setRaw replaces a document without moving its version. It stands for a
// write whose new version the client did not observe before reconnecting.
func (m *memDocStore) setRaw(name string, raw string, version uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.docs[name] = memDoc{value: json.RawMessage(raw), version: version}
}

// gatedDocStore records document calls and can hold one direction open so
// a test switches the hc client while a read or write is still in flight.
type gatedDocStore struct {
	DocStore
	getGate     chan struct{}
	setGate     chan struct{}
	mu          sync.Mutex
	gets        int
	setVersions []uint64
}

func (g *gatedDocStore) DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error) {
	if g.getGate != nil {
		<-g.getGate
	}
	g.mu.Lock()
	g.gets++
	g.mu.Unlock()
	return g.DocStore.DocGet(ctx, name)
}

func (g *gatedDocStore) DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error) {
	if g.setGate != nil {
		<-g.setGate
	}
	g.mu.Lock()
	g.setVersions = append(g.setVersions, version)
	g.mu.Unlock()
	return g.DocStore.DocSet(ctx, name, value, version)
}

func (g *gatedDocStore) getCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gets
}

func (g *gatedDocStore) firstSetVersion() (uint64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.setVersions) == 0 {
		return 0, false
	}
	return g.setVersions[0], true
}

// drainPosts runs every UI callback the test App posted until the channel
// stays quiet, so a load can trigger its follow-up save.
func drainPosts(t *testing.T, posted chan func()) {
	t.Helper()
	for {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(200 * time.Millisecond):
			return
		}
	}
}

func chatIDs(chats []Chat) map[string]bool {
	out := make(map[string]bool, len(chats))
	for _, c := range chats {
		out[c.ID] = true
	}
	return out
}

func TestChatsConflictMergeKeepsBothInstancesAdditions(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()

	// Both instances read the same empty document before either writes.
	_, aVersion, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	_, bVersion, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := SaveChats(ctx, store, []Chat{{ID: "aaaaaaaa", Title: "a"}}, aVersion, nil); err != nil {
		t.Fatal(err)
	}
	result, err := SaveChats(ctx, store,
		[]Chat{{ID: "bbbbbbbb", Title: "b"}}, bVersion, nil)
	if err != nil {
		t.Fatal(err)
	}

	got, version, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	ids := chatIDs(got)
	if !ids["aaaaaaaa"] || !ids["bbbbbbbb"] || len(got) != 2 {
		t.Fatalf("both additions must survive, got %+v", got)
	}
	if version != 2 || result.Conflicts != 0 {
		t.Fatalf("version %d conflicts %d", version, result.Conflicts)
	}
}

func TestChatsConflictRemoteFieldsWinAndLocalAdditionSurvives(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	base := []Chat{{
		ID: "aaaaaaaa", Title: "base", SessionID: "s1", ProjectID: "p1", Created: 1,
	}}
	if _, err := SaveChats(ctx, store, base, 0, nil); err != nil {
		t.Fatal(err)
	}

	older, olderVersion, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	// The first instance changes every persisted field of the shared chat.
	remote := []Chat{{
		ID: "aaaaaaaa", Title: "remote", SessionID: "s2", ProjectID: "p2", Created: 1,
	}}
	if _, err := SaveChats(ctx, store, remote, olderVersion, older); err != nil {
		t.Fatal(err)
	}

	// The second instance still holds the base and adds a chat of its own.
	local := []Chat{
		{ID: "aaaaaaaa", Title: "local", SessionID: "s1", ProjectID: "p1", Created: 1},
		{ID: "bbbbbbbb", Title: "local add", SessionID: "s3", ProjectID: "p3", Created: 2},
	}
	result, err := SaveChats(ctx, store, local, olderVersion, older)
	if err != nil {
		t.Fatal(err)
	}
	if result.Conflicts != 1 {
		t.Fatalf("conflicts %d, want 1", result.Conflicts)
	}

	got, _, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Chat, len(got))
	for _, c := range got {
		byID[c.ID] = c
	}
	if !sameChat(byID["aaaaaaaa"], remote[0]) {
		t.Fatalf("remote fields must win: %+v", byID["aaaaaaaa"])
	}
	// The chat the second instance added keeps its session, project and
	// title.
	if !sameChat(byID["bbbbbbbb"], local[1]) {
		t.Fatalf("local addition lost: %+v", byID["bbbbbbbb"])
	}
}

func TestChatsDeleteDoesNotResurrect(t *testing.T) {
	ctx := context.Background()
	base := []Chat{
		{ID: "aaaaaaaa", Title: "a"},
		{ID: "bbbbbbbb", Title: "b"},
	}
	store := newMemDocStore()
	if _, err := SaveChats(ctx, store, base, 0, nil); err != nil {
		t.Fatal(err)
	}

	older, olderVersion, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	// The first instance deletes a.
	if _, err := SaveChats(ctx, store, []Chat{base[1]}, olderVersion, older); err != nil {
		t.Fatal(err)
	}

	// The second instance edits b and still lists a.
	local := []Chat{
		{ID: "aaaaaaaa", Title: "a"},
		{ID: "bbbbbbbb", Title: "b local"},
	}
	if _, err := SaveChats(ctx, store, local, olderVersion, older); err != nil {
		t.Fatal(err)
	}

	got, _, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	ids := chatIDs(got)
	if ids["aaaaaaaa"] {
		t.Fatalf("a remote deletion was resurrected: %+v", got)
	}
	if len(got) != 1 || got[0].ID != "bbbbbbbb" || got[0].Title != "b local" {
		t.Fatalf("the local edit must survive: %+v", got)
	}

	// The other direction: a local deletion applies only while the remote
	// left the entry alone.
	store = newMemDocStore()
	if _, err := SaveChats(ctx, store, base, 0, nil); err != nil {
		t.Fatal(err)
	}
	older, olderVersion, err = LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	changed := []Chat{
		{ID: "aaaaaaaa", Title: "changed a"},
		{ID: "bbbbbbbb", Title: "b"},
	}
	if _, err := SaveChats(ctx, store, changed, olderVersion, older); err != nil {
		t.Fatal(err)
	}
	// The second instance still holds the base and deletes a. The remote
	// changed it, so the remote entry wins and a stays.
	result, err := SaveChats(ctx, store, []Chat{base[1]}, olderVersion, older)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err = LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Chat, len(got))
	for _, c := range got {
		byID[c.ID] = c
	}
	if byID["aaaaaaaa"].Title != "changed a" || result.Conflicts == 0 {
		t.Fatalf("a changed remote entry must win over a local delete: %+v", got)
	}
}

func TestProjectsConflictMergeKeepsFieldsAndBothAdditions(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	base := []Project{{
		ID: "aaaaaaaa", Name: "app", Machine: "box", Path: "/srv/app", Created: 1,
	}}
	if _, err := SaveProjects(ctx, store, base, 0, nil); err != nil {
		t.Fatal(err)
	}

	older, olderVersion, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	remote := []Project{{
		ID: "aaaaaaaa", Name: "app2", Machine: "box", Path: "/srv/app", Created: 1,
	}}
	if _, err := SaveProjects(ctx, store, remote, olderVersion, older); err != nil {
		t.Fatal(err)
	}

	local := []Project{
		{ID: "aaaaaaaa", Name: "app", Machine: "box", Path: "/srv/other", Created: 1},
		{ID: "bbbbbbbb", Name: "docs", Machine: "mac", Path: "/Users/x/docs", Created: 2},
	}
	result, err := SaveProjects(ctx, store, local, olderVersion, older)
	if err != nil {
		t.Fatal(err)
	}
	if result.Conflicts != 1 {
		t.Fatalf("conflicts %d, want 1", result.Conflicts)
	}

	got, _, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Project, len(got))
	for _, p := range got {
		byID[p.ID] = p
	}
	if !sameProjectFields(byID["aaaaaaaa"], remote[0]) {
		t.Fatalf("remote project must win: %+v", byID["aaaaaaaa"])
	}
	if !sameProjectFields(byID["bbbbbbbb"], local[1]) {
		t.Fatalf("local machine/path/name must survive: %+v", byID["bbbbbbbb"])
	}
}

func TestMergeDocListDeletionRules(t *testing.T) {
	type item struct {
		ID   string
		Text string
	}
	id := func(v item) string { return v.ID }
	same := func(a, b item) bool { return a == b }
	base := []item{{ID: "a", Text: "a"}, {ID: "b", Text: "b"}}

	// Local deleted a and the remote left it alone: the deletion stands.
	merged, conflicts := core.MergeDocList(base,
		[]item{{ID: "b", Text: "b"}}, base, id, same)
	if len(merged) != 1 || merged[0].ID != "b" || conflicts != 0 {
		t.Fatalf("merged %+v conflicts %d", merged, conflicts)
	}

	// Remote deleted a while the local edited it: the remote wins and the
	// entry is not resurrected.
	merged, conflicts = core.MergeDocList(base,
		[]item{{ID: "a", Text: "a local"}, {ID: "b", Text: "b"}},
		[]item{{ID: "b", Text: "b"}}, id, same)
	if len(merged) != 1 || merged[0].ID != "b" || conflicts != 1 {
		t.Fatalf("merged %+v conflicts %d", merged, conflicts)
	}

	// Local deleted a while the remote edited it: the remote entry returns.
	merged, conflicts = core.MergeDocList(base,
		[]item{{ID: "b", Text: "b"}},
		[]item{{ID: "a", Text: "a remote"}, {ID: "b", Text: "b"}}, id, same)
	if len(merged) != 2 || merged[1].ID != "a" ||
		merged[1].Text != "a remote" || conflicts != 1 {
		t.Fatalf("merged %+v conflicts %d", merged, conflicts)
	}

	// Both sides add different entries: both stay, local order first.
	merged, conflicts = core.MergeDocList(base,
		[]item{{ID: "a", Text: "a"}, {ID: "b", Text: "b"}, {ID: "c", Text: "c"}},
		[]item{{ID: "a", Text: "a"}, {ID: "b", Text: "b"}, {ID: "d", Text: "d"}}, id, same)
	if len(merged) != 4 || merged[2].ID != "c" || merged[3].ID != "d" ||
		conflicts != 0 {
		t.Fatalf("merged %+v conflicts %d", merged, conflicts)
	}
}

// appWithDocs builds an App whose document reads land on posted funcs,
// which the test drains on the UI thread.
func appWithDocs(store DocStore) (*App, chan func()) {
	a := New("")
	a.docsOverride = store
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	return a, posted
}

func waitPost(t *testing.T, posted chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("a document read never returned")
	}
}

func TestReconcileSeesExternalChatChange(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	if _, err := SaveChats(ctx, store,
		[]Chat{{ID: "aaaaaaaa", Title: "one"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(store)
	chats, version, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats, version)

	// Another instance writes a chat while jijm is idle.
	external := append(append([]Chat(nil), chats...),
		Chat{ID: "bbbbbbbb", Title: "external", Created: 2})
	if _, err := SaveChats(ctx, store, external, version, chats); err != nil {
		t.Fatal(err)
	}

	// The 30s reconcile reads the document and finds the version moved.
	a.refreshChats()
	waitPost(t, posted)

	if !chatIDs(a.ChatMetas())["bbbbbbbb"] || len(a.chats) != 2 {
		t.Fatalf("the external chat is missing: %+v", a.ChatMetas())
	}
	if a.chatsVersion != version+1 {
		t.Fatalf("version %d, want %d", a.chatsVersion, version+1)
	}
}

func TestReconnectReloadsChatsAtTheSameVersion(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	if _, err := SaveChats(ctx, store,
		[]Chat{{ID: "aaaaaaaa", Title: "one"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(store)
	chats, version, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats, version)

	// The document changed while jijm was disconnected and the version the
	// client remembers did not move.
	store.setRaw(ChatsDoc,
		`{"chats":[{"id":"bbbbbbbb","title":"after reconnect","created":2}]}`,
		version)

	a.applySnapshot(hc.Snapshot{Seq: 2, Reconnected: true})
	// Projects and chats are both re-read after a reconnect.
	waitPost(t, posted)
	waitPost(t, posted)

	if !chatIDs(a.ChatMetas())["bbbbbbbb"] {
		t.Fatalf("the reconnect did not re-read chats: %+v", a.ChatMetas())
	}
}

func TestAppSaveChatsMergesRemoteAddition(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	if _, err := SaveChats(ctx, store,
		[]Chat{{ID: "aaaaaaaa", Title: "one"}}, 0, nil); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(store)
	chats, version, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats, version)

	// Another instance adds a chat and retitles the shared one after this
	// instance loaded.
	external := []Chat{
		{ID: "aaaaaaaa", Title: "remote title"},
		{ID: "bbbbbbbb", Title: "external", Created: 2},
	}
	if _, err := SaveChats(ctx, store, external, version, chats); err != nil {
		t.Fatal(err)
	}

	// A local chat is added and the shared one retitled, then saved with
	// the stale version.
	a.chats[0].meta.Title = "local title"
	a.chats = append(a.chats, &chatState{meta: Chat{ID: "cccccccc", Title: "local"}})
	a.saveChats()
	waitPost(t, posted)

	got, _, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	ids := chatIDs(got)
	if !ids["aaaaaaaa"] || !ids["bbbbbbbb"] || !ids["cccccccc"] || len(got) != 3 {
		t.Fatalf("the merge lost an entry: %+v", got)
	}
	if !chatIDs(a.ChatMetas())["bbbbbbbb"] {
		t.Fatalf("the remote addition was not adopted: %+v", a.ChatMetas())
	}
	if len(a.chatsBaseline) != 3 {
		t.Fatalf("baseline not updated: %+v", a.chatsBaseline)
	}
	noticed := false
	for _, n := range a.notices {
		if !n.isErr && strings.Contains(n.text, "冲突项以远端为准") {
			noticed = true
		}
	}
	if !noticed {
		t.Fatalf("a merge conflict must leave a neutral notice: %+v", a.notices)
	}
}

func TestChatActivityReconcileKeepsRenameAndLatestActivity(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	base := []Chat{{ID: "aaaaaaaa", Title: "original", Updated: 100}}
	version, err := store.DocSet(ctx, ChatsDoc, core.ChatsDocValue{Chats: base}, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(store)
	a.applyLoadedChats(base, version)
	a.active().meta.Updated = 300

	remote := []Chat{{ID: "aaaaaaaa", Title: "renamed elsewhere", Updated: 200}}
	if _, err := store.DocSet(ctx, ChatsDoc, core.ChatsDocValue{Chats: remote}, version); err != nil {
		t.Fatal(err)
	}
	a.refreshChats()
	waitPost(t, posted)
	waitPost(t, posted)

	want := Chat{ID: "aaaaaaaa", Title: "renamed elsewhere", Updated: 300}
	got, _, err := LoadChats(ctx, store)
	if err != nil || len(got) != 1 || got[0] != want || a.active().meta != want {
		t.Fatalf("stored chats = %+v, active = %+v, error = %v", got, a.active().meta, err)
	}
	for _, n := range a.notices {
		if strings.Contains(n.text, "冲突项以远端为准") {
			t.Fatalf("activity and a rename should merge quietly: %+v", a.notices)
		}
	}
}

func TestSaveChatsDoesNotRewriteNewerRemoteActivity(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	base := []Chat{{ID: "aaaaaaaa", Title: "chat", Updated: 100}}
	local := []Chat{{ID: "aaaaaaaa", Title: "chat", Updated: 200}}
	remote := []Chat{{ID: "aaaaaaaa", Title: "chat", Updated: 300}}
	remoteVersion, err := store.DocSet(ctx, ChatsDoc, core.ChatsDocValue{Chats: remote}, 0)
	if err != nil {
		t.Fatal(err)
	}

	result, err := SaveChats(ctx, store, local, 0, base)
	if err != nil {
		t.Fatal(err)
	}
	if result.Conflicts != 0 || result.Version != remoteVersion || !core.SameDocList(result.Items, remote, chatID, sameChat) {
		t.Fatalf("save result = %+v, want unchanged remote version %d and no conflicts", result, remoteVersion)
	}
}
