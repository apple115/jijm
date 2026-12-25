package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/hc"
)

type memDocStore struct {
	mu       sync.Mutex
	chats    []Chat
	projects []Project
	deleted  map[string]bool
}

func newMemDocStore() *memDocStore {
	return &memDocStore{deleted: make(map[string]bool)}
}

func (m *memDocStore) LoadChats(_ context.Context) ([]Chat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneChats(m.chats), nil
}

func (m *memDocStore) UpdateChatFields(chat Chat) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.chats {
		if m.chats[i].ID == chat.ID {
			m.chats[i] = chat
			return nil
		}
	}
	m.chats = append(m.chats, chat)
	return nil
}

func (m *memDocStore) RemoveChat(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.chats[:0]
	for _, c := range m.chats {
		if c.ID != id {
			out = append(out, c)
		}
	}
	m.chats = out
	return nil
}

func (m *memDocStore) LoadProjects(_ context.Context) ([]Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneProjects(m.projects), nil
}

func (m *memDocStore) UpsertProject(project Project) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deleted[project.ID] {
		return nil
	}
	for i := range m.projects {
		if m.projects[i].ID == project.ID {
			m.projects[i] = project
			return nil
		}
	}
	m.projects = append(m.projects, project)
	return nil
}

func (m *memDocStore) RemoveProject(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.projects[:0]
	for _, p := range m.projects {
		if p.ID != id {
			out = append(out, p)
		}
	}
	m.projects = out
	m.deleted[id] = true
	return nil
}

func (m *memDocStore) seedChats(chats []Chat) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chats = cloneChats(chats)
}

func (m *memDocStore) seedProjects(projects []Project) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.projects = cloneProjects(projects)
	m.deleted = make(map[string]bool)
}

type gatedDocStore struct {
	DocStore
	getGate chan struct{}
	setGate chan struct{}
	mu      sync.Mutex
	gets    int
	sets    int
}

func (g *gatedDocStore) LoadChats(ctx context.Context) ([]Chat, error) {
	if g.getGate != nil {
		<-g.getGate
	}
	g.mu.Lock()
	g.gets++
	g.mu.Unlock()
	return g.DocStore.LoadChats(ctx)
}

func (g *gatedDocStore) LoadProjects(ctx context.Context) ([]Project, error) {
	if g.getGate != nil {
		<-g.getGate
	}
	g.mu.Lock()
	g.gets++
	g.mu.Unlock()
	return g.DocStore.LoadProjects(ctx)
}

func (g *gatedDocStore) UpdateChatFields(chat Chat) error {
	if g.setGate != nil {
		<-g.setGate
	}
	g.mu.Lock()
	g.sets++
	g.mu.Unlock()
	return g.DocStore.UpdateChatFields(chat)
}

func (g *gatedDocStore) RemoveChat(id string) error {
	if g.setGate != nil {
		<-g.setGate
	}
	g.mu.Lock()
	g.sets++
	g.mu.Unlock()
	return g.DocStore.RemoveChat(id)
}

func (g *gatedDocStore) UpsertProject(project Project) error {
	if g.setGate != nil {
		<-g.setGate
	}
	g.mu.Lock()
	g.sets++
	g.mu.Unlock()
	return g.DocStore.UpsertProject(project)
}

func (g *gatedDocStore) RemoveProject(id string) error {
	if g.setGate != nil {
		<-g.setGate
	}
	g.mu.Lock()
	g.sets++
	g.mu.Unlock()
	return g.DocStore.RemoveProject(id)
}

func (g *gatedDocStore) getCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gets
}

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
	if err := store.UpdateChatFields(Chat{ID: "aaaaaaaa", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(store)
	chats, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats)

	if err := store.UpdateChatFields(Chat{ID: "bbbbbbbb", Title: "external", Created: 2}); err != nil {
		t.Fatal(err)
	}

	a.refreshChats()
	waitPost(t, posted)

	if !chatIDs(a.ChatMetas())["bbbbbbbb"] || len(a.chats) != 2 {
		t.Fatalf("the external chat is missing: %+v", a.ChatMetas())
	}
}

func TestReconnectReloadsChats(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	if err := store.UpdateChatFields(Chat{ID: "aaaaaaaa", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(store)
	chats, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats)

	store.seedChats([]Chat{{ID: "bbbbbbbb", Title: "after reconnect", Created: 2}})

	a.applySnapshot(hc.Snapshot{Seq: 2, Reconnected: true})
	waitPost(t, posted)
	waitPost(t, posted)

	if !chatIDs(a.ChatMetas())["bbbbbbbb"] {
		t.Fatalf("the reconnect did not re-read chats: %+v", a.ChatMetas())
	}
}

func TestAppSaveChatsPreservesRemoteAddition(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	if err := store.UpdateChatFields(Chat{ID: "aaaaaaaa", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	a, posted := appWithDocs(store)
	chats, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats)

	if err := store.UpdateChatFields(Chat{ID: "bbbbbbbb", Title: "external", Created: 2}); err != nil {
		t.Fatal(err)
	}

	a.chats[0].meta.Title = "local title"
	a.chats = append(a.chats, &chatState{meta: Chat{ID: "cccccccc", Title: "local"}})
	a.saveChats()
	waitPost(t, posted)

	got, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	ids := chatIDs(got)
	if !ids["aaaaaaaa"] || !ids["bbbbbbbb"] || !ids["cccccccc"] || len(got) != 3 {
		t.Fatalf("atomic CRDT saves lost an entry: %+v", got)
	}
	if a.lastSavedChats["cccccccc"].Title != "local" {
		t.Fatalf("lastSavedChats not updated: %+v", a.lastSavedChats)
	}
}

func TestAppSaveChatsSkipsUnchanged(t *testing.T) {
	ctx := context.Background()
	store := &gatedDocStore{DocStore: newMemDocStore()}
	if err := store.UpdateChatFields(Chat{ID: "aaaaaaaa", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	store.sets = 0
	a, _ := appWithDocs(store)
	chats, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats)

	a.saveChats()
	if store.sets != 0 {
		t.Fatalf("unchanged saveChats performed %d writes", store.sets)
	}
}

func TestDeleteChatCallsStoreRemoveChat(t *testing.T) {
	ctx := context.Background()
	store := newMemDocStore()
	if err := store.UpdateChatFields(Chat{ID: "aaaaaaaa", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateChatFields(Chat{ID: "bbbbbbbb", Title: "two"}); err != nil {
		t.Fatal(err)
	}
	a, _ := appWithDocs(store)
	chats, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats)
	a.deleteChat("bbbbbbbb")

	got, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "aaaaaaaa" {
		t.Fatalf("chats after delete = %+v", got)
	}
	if _, ok := a.lastSavedChats["bbbbbbbb"]; ok {
		t.Fatalf("deleted chat remained in lastSavedChats: %+v", a.lastSavedChats)
	}
	_ = core.ChatsDoc
}
