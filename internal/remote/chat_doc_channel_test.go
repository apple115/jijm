package remote

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
)

// chatDocChannelFakeBackend is an in-memory core.ChatDocBackend on top
// of the shared fake Backend. It deliberately starts with nil slices so
// the dispatch layer's non-nil list normalization is exercised.
type chatDocChannelFakeBackend struct {
	Backend
	mu       sync.Mutex
	version  uint64
	chats    []core.Chat
	projects []core.Project
	meta     map[string]core.Chat
	items    map[string][]core.ChatItem
	hosts    map[string]string
	docSeq   int
}

// newDocChannelServer starts a test host whose post (the UI-thread hop
// callUI uses) discards its work: the document channel runs on the
// connection goroutine and never calls callUI, so its requests must
// still answer here.
func newDocChannelServer(t *testing.T, backend Backend) (*Server, Device, []byte) {
	t.Helper()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(func()) {})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv, device, certPEM
}

func newChatDocChannelFakeBackend() *chatDocChannelFakeBackend {
	return &chatDocChannelFakeBackend{
		Backend: newFakeBackend(),
		meta:    map[string]core.Chat{},
		items:   map[string][]core.ChatItem{},
		hosts:   map[string]string{},
	}
}

func (b *chatDocChannelFakeBackend) DocGet(name string) (json.RawMessage, uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch name {
	case core.ChatsDoc:
		raw, err := json.Marshal(core.ChatsDocValue{Chats: b.chats})
		return raw, b.version, err
	case core.ProjectsDoc:
		raw, err := json.Marshal(core.ProjectsDocValue{Projects: b.projects})
		return raw, b.version, err
	default:
		if id, ok := strings.CutPrefix(name, "chat-"); ok {
			return json.RawMessage(`{"schema":1,"chat_id":"` + id + `","items":{}}`), 3, nil
		}
		return nil, 0, core.ErrNotFound
	}
}

func (b *chatDocChannelFakeBackend) DocSetRaw(name string, value json.RawMessage, version uint64) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if version != b.version {
		return 0, fmt.Errorf("version conflict: %s is at %d, write carried %d", name, b.version, version)
	}
	switch name {
	case core.ChatsDoc:
		var doc core.ChatsDocValue
		if err := json.Unmarshal(value, &doc); err != nil {
			return 0, err
		}
		b.chats = doc.Chats
	case core.ProjectsDoc:
		var doc core.ProjectsDocValue
		if err := json.Unmarshal(value, &doc); err != nil {
			return 0, err
		}
		b.projects = doc.Projects
	default:
		return 0, core.ErrNotFound
	}
	b.version++
	return b.version, nil
}

func (b *chatDocChannelFakeBackend) AppendChatDocItem(chatID string, item core.ChatItem) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.docSeq++
	item.DocID = fmt.Sprintf("doc-%d", b.docSeq)
	b.items[chatID] = append(b.items[chatID], item)
	return item.DocID, nil
}

func (b *chatDocChannelFakeBackend) SetChatDocItemText(chatID, itemID, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.items[chatID] {
		if b.items[chatID][i].DocID == itemID {
			b.items[chatID][i].Text = text
		}
	}
	return nil
}

func (b *chatDocChannelFakeBackend) SetChatDocItemFields(chatID, itemID string, fields map[string]any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.items[chatID] {
		if b.items[chatID][i].DocID == itemID {
			if text, ok := fields["text"].(string); ok {
				b.items[chatID][i].Text = text
			}
		}
	}
	return nil
}

func (b *chatDocChannelFakeBackend) RetryChatDocItem(chatID, itemID string) (int, error) {
	return 2, nil
}

func (b *chatDocChannelFakeBackend) CreateChatRow(chat core.Chat) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.meta[chat.ID] = chat
	b.chats = append(b.chats, chat)
	return nil
}

func (b *chatDocChannelFakeBackend) UpsertProject(project core.Project) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.projects {
		if b.projects[i].ID == project.ID {
			b.projects[i] = project
			return nil
		}
	}
	b.projects = append(b.projects, project)
	return nil
}

func (b *chatDocChannelFakeBackend) RebindChatHost(chatID, hostID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if chat, ok := b.meta[chatID]; ok {
		chat.HostID = hostID
		b.meta[chatID] = chat
	}
	return nil
}

func (b *chatDocChannelFakeBackend) RebindProjectHost(projectID, hostID string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hosts[projectID] = hostID
	var moved []string
	for id, chat := range b.meta {
		if chat.ProjectID == projectID {
			chat.HostID = hostID
			b.meta[id] = chat
			moved = append(moved, id)
		}
	}
	return moved, nil
}

func (b *chatDocChannelFakeBackend) ChatDocMeta(chatID string) (core.Chat, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	chat, ok := b.meta[chatID]
	return chat, ok
}

func (b *chatDocChannelFakeBackend) ChatDocList() []core.Chat {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chats
}

func (b *chatDocChannelFakeBackend) ProjectDocList() []core.Project {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.projects
}

func (b *chatDocChannelFakeBackend) ChatDocHostBinding(projectID string) (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if hostID, ok := b.hosts[projectID]; ok {
		return hostID, "bound host"
	}
	return "local-host", ""
}

func (b *chatDocChannelFakeBackend) ProjectDocHostBinding(projectID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hosts[projectID]
}

func (b *chatDocChannelFakeBackend) ProjectDocDeleted(projectID string) bool { return false }

func (b *chatDocChannelFakeBackend) HostDocName(hostID string) string {
	return "name-of-" + hostID
}

func (b *chatDocChannelFakeBackend) ChatDocTitle(chatID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	chat, ok := b.meta[chatID]
	return chat.Title, ok
}

func (b *chatDocChannelFakeBackend) appendedItems(chatID string) []core.ChatItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]core.ChatItem(nil), b.items[chatID]...)
}

func decodeDocResult[T any](t *testing.T, resp serverMessage) T {
	t.Helper()
	if !resp.OK {
		t.Fatalf("request failed: %+v", resp.Error)
	}
	var result T
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode result %s: %v", resp.Result, err)
	}
	return result
}

func TestServerChatDocChannelDocsRoundtrip(t *testing.T) {
	backend := newChatDocChannelFakeBackend()
	srv, device, certPEM := newDocChannelServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// Empty lists normalize to [] rather than null.
	list := decodeDocResult[struct {
		Chats []core.Chat `json:"chats"`
	}](t, client.request(t, "chat.doc_list", nil))
	if list.Chats == nil {
		t.Fatalf("chat.doc_list chats = null, want []")
	}

	get := decodeDocResult[struct {
		Value   json.RawMessage `json:"value"`
		Version uint64          `json:"version"`
	}](t, client.request(t, "docs.get", map[string]any{"name": core.ChatsDoc}))

	value := core.ChatsDocValue{Chats: []core.Chat{{ID: "a1b2c3d4", Title: "wire chat"}}}
	setResp := client.request(t, "docs.set", map[string]any{
		"name":    core.ChatsDoc,
		"value":   value,
		"version": get.Version,
	})
	set := decodeDocResult[struct {
		Version uint64 `json:"version"`
	}](t, setResp)
	if set.Version != get.Version+1 {
		t.Fatalf("docs.set version = %d, want %d", set.Version, get.Version+1)
	}

	// A stale version is refused.
	resp := client.request(t, "docs.set", map[string]any{
		"name": core.ChatsDoc, "value": value, "version": get.Version,
	})
	if resp.OK {
		t.Fatalf("docs.set with stale version succeeded: %s", resp.Result)
	}

	got := decodeDocResult[struct {
		Value   json.RawMessage `json:"value"`
		Version uint64          `json:"version"`
	}](t, client.request(t, "docs.get", map[string]any{"name": core.ChatsDoc}))
	if got.Version != set.Version {
		t.Fatalf("docs.get version = %d, want %d", got.Version, set.Version)
	}
	var decoded core.ChatsDocValue
	if err := json.Unmarshal(got.Value, &decoded); err != nil {
		t.Fatalf("decode docs.get value: %v", err)
	}
	if len(decoded.Chats) != 1 || decoded.Chats[0].ID != "a1b2c3d4" {
		t.Fatalf("docs.get chats = %+v, want the set chat", decoded.Chats)
	}
}

func TestServerChatDocChannelAppendMetaAndLists(t *testing.T) {
	backend := newChatDocChannelFakeBackend()
	srv, device, certPEM := newDocChannelServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.doc_create_row", map[string]any{
		"chat": core.Chat{ID: "a1b2c3d4", Title: "wire chat", ProjectID: "p1p1p1p1"},
	})
	if !resp.OK {
		t.Fatalf("chat.doc_create_row failed: %+v", resp.Error)
	}

	meta := decodeDocResult[struct {
		Chat core.Chat `json:"chat"`
		OK   bool      `json:"ok"`
	}](t, client.request(t, "chat.doc_meta", map[string]any{"chat_id": "a1b2c3d4"}))
	if !meta.OK || meta.Chat.Title != "wire chat" {
		t.Fatalf("chat.doc_meta = %+v, want ok wire chat", meta)
	}

	// Unknown (or deleted) chats answer ok=false, not an error.
	missing := decodeDocResult[struct {
		Chat core.Chat `json:"chat"`
		OK   bool      `json:"ok"`
	}](t, client.request(t, "chat.doc_meta", map[string]any{"chat_id": "00000000"}))
	if missing.OK {
		t.Fatalf("chat.doc_meta unknown = %+v, want ok=false", missing)
	}
	title := decodeDocResult[struct {
		Title string `json:"title"`
		OK    bool   `json:"ok"`
	}](t, client.request(t, "chat.doc_title", map[string]any{"chat_id": "00000000"}))
	if title.OK {
		t.Fatalf("chat.doc_title unknown = %+v, want ok=false", title)
	}

	appended := decodeDocResult[struct {
		DocID string `json:"doc_id"`
	}](t, client.request(t, "chat.doc_append", map[string]any{
		"chat_id": "a1b2c3d4",
		"item":    core.ChatItem{Kind: core.ChatUser, Text: "via wire"},
	}))
	if appended.DocID == "" {
		t.Fatalf("chat.doc_append doc_id empty")
	}
	items := backend.appendedItems("a1b2c3d4")
	if len(items) != 1 || items[0].Text != "via wire" || items[0].DocID != appended.DocID {
		t.Fatalf("backend items = %+v, want one wire item with doc id %s", items, appended.DocID)
	}

	if resp := client.request(t, "chat.doc_set_text", map[string]any{
		"chat_id": "a1b2c3d4", "item_id": appended.DocID, "text": "edited",
	}); !resp.OK {
		t.Fatalf("chat.doc_set_text failed: %+v", resp.Error)
	}
	if resp := client.request(t, "chat.doc_set_fields", map[string]any{
		"chat_id": "a1b2c3d4", "item_id": appended.DocID, "fields": map[string]any{"text": "fielded"},
	}); !resp.OK {
		t.Fatalf("chat.doc_set_fields failed: %+v", resp.Error)
	}
	attempt := decodeDocResult[struct {
		Attempt int `json:"attempt"`
	}](t, client.request(t, "chat.doc_retry", map[string]any{
		"chat_id": "a1b2c3d4", "item_id": appended.DocID,
	}))
	if attempt.Attempt != 2 {
		t.Fatalf("chat.doc_retry attempt = %d, want 2", attempt.Attempt)
	}
	if got := backend.appendedItems("a1b2c3d4")[0].Text; got != "fielded" {
		t.Fatalf("item text after set_text/set_fields = %q, want fielded", got)
	}

	rebound := decodeDocResult[struct {
		Moved []string `json:"moved"`
	}](t, client.request(t, "chat.doc_rebind_project", map[string]any{
		"project_id": "p1p1p1p1", "host_id": "host-b",
	}))
	if len(rebound.Moved) != 1 {
		t.Fatalf("chat.doc_rebind_project moved = %v, want one chat", rebound.Moved)
	}
	// A project with no chats still answers a non-nil moved array.
	empty := client.request(t, "chat.doc_rebind_project", map[string]any{
		"project_id": "nope", "host_id": "host-b",
	})
	if !empty.OK || !strings.Contains(string(empty.Result), `"moved":[]`) {
		t.Fatalf("chat.doc_rebind_project empty = %s, want moved []", empty.Result)
	}

	binding := decodeDocResult[struct {
		HostID string `json:"host_id"`
		Name   string `json:"name"`
	}](t, client.request(t, "chat.doc_host_binding", map[string]any{"project_id": "p1p1p1p1"}))
	if binding.HostID != "host-b" {
		t.Fatalf("chat.doc_host_binding = %+v, want host-b", binding)
	}
	pb := decodeDocResult[struct {
		HostID string `json:"host_id"`
	}](t, client.request(t, "project.doc_host_binding", map[string]any{"project_id": "p1p1p1p1"}))
	if pb.HostID != "host-b" {
		t.Fatalf("project.doc_host_binding = %+v, want host-b", pb)
	}
	deleted := decodeDocResult[struct {
		Deleted bool `json:"deleted"`
	}](t, client.request(t, "project.doc_deleted", map[string]any{"project_id": "p1p1p1p1"}))
	if deleted.Deleted {
		t.Fatalf("project.doc_deleted = %+v, want false", deleted)
	}
	name := decodeDocResult[struct {
		Name string `json:"name"`
	}](t, client.request(t, "host.doc_name", map[string]any{"host_id": "host-b"}))
	if name.Name != "name-of-host-b" {
		t.Fatalf("host.doc_name = %+v", name)
	}

	projects := decodeDocResult[struct {
		Projects []core.Project `json:"projects"`
	}](t, client.request(t, "project.doc_list", nil))
	if projects.Projects == nil {
		t.Fatalf("project.doc_list projects = null, want []")
	}
}

func TestServerChatDocChannelBadRequest(t *testing.T) {
	backend := newChatDocChannelFakeBackend()
	srv, device, certPEM := newDocChannelServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	cases := []struct {
		method string
		params any
	}{
		{"docs.get", map[string]any{}},
		{"docs.get", map[string]any{"name": "jijm.unknown"}},
		{"docs.get", nil},
		{"docs.set", map[string]any{"name": core.ChatsDoc, "version": 0}},
		{"docs.set", map[string]any{"name": core.ChatsDoc, "value": map[string]any{}}},
		{"docs.set", map[string]any{"name": "jijm.unknown", "value": map[string]any{}, "version": 0}},
		{"chat.doc_append", map[string]any{"chat_id": "a1b2c3d4"}},
		{"chat.doc_append", map[string]any{"item": map[string]any{}}},
		{"chat.doc_set_text", map[string]any{"chat_id": "a1b2c3d4", "item_id": "i1"}},
		{"chat.doc_set_fields", map[string]any{"chat_id": "a1b2c3d4", "item_id": "i1"}},
		{"chat.doc_retry", map[string]any{"chat_id": "a1b2c3d4"}},
		{"chat.doc_create_row", map[string]any{}},
		{"chat.doc_create_row", map[string]any{"chat": map[string]any{"title": "no id"}}},
		{"chat.doc_upsert_project", map[string]any{}},
		{"chat.doc_rebind_chat", map[string]any{"host_id": "h"}},
		{"chat.doc_rebind_project", map[string]any{"host_id": "h"}},
		{"chat.doc_meta", map[string]any{}},
		{"chat.doc_host_binding", map[string]any{}},
		{"project.doc_deleted", map[string]any{}},
		{"host.doc_name", map[string]any{}},
		{"chat.doc_title", map[string]any{}},
	}
	for _, tc := range cases {
		resp := client.request(t, tc.method, tc.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("%s params=%v = %+v, want bad_request", tc.method, tc.params, resp.Error)
		}
	}
}

func TestServerChatDocChannelUnsupported(t *testing.T) {
	srv, device, certPEM := newDocChannelServer(t, newFakeBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, tc := range []struct {
		method string
		params any
	}{
		{"docs.get", map[string]any{"name": core.ChatsDoc}},
		{"docs.set", map[string]any{"name": core.ChatsDoc, "value": map[string]any{}, "version": 0}},
		{"chat.doc_append", map[string]any{"chat_id": "a1b2c3d4", "item": map[string]any{}}},
		{"chat.doc_meta", map[string]any{"chat_id": "a1b2c3d4"}},
		{"chat.doc_list", nil},
		{"project.doc_list", nil},
	} {
		resp := client.request(t, tc.method, tc.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
			t.Fatalf("%s = %+v, want unsupported", tc.method, resp.Error)
		}
	}

	// Parameter validation still wins over the capability check.
	resp := client.request(t, "docs.get", map[string]any{"name": "jijm.unknown"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("docs.get bad name = %+v, want bad_request", resp.Error)
	}
}

func TestServerBroadcastDocsChangedReachesClient(t *testing.T) {
	backend := newChatDocChannelFakeBackend()
	srv, device, certPEM := newDocChannelServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	srv.BroadcastDocsChanged("workspace")
	var event docsChangedEvent
	if err := json.Unmarshal(client.readEvent(t, "docs.changed", 2*time.Second), &event); err != nil {
		t.Fatalf("decode docs.changed: %v", err)
	}
	if event.DocID != "workspace" {
		t.Fatalf("docs.changed doc_id = %q, want workspace", event.DocID)
	}

	srv.BroadcastDocsChanged("chat-a1b2c3d4")
	if err := json.Unmarshal(client.readEvent(t, "docs.changed", 2*time.Second), &event); err != nil {
		t.Fatalf("decode docs.changed: %v", err)
	}
	if event.DocID != "chat-a1b2c3d4" {
		t.Fatalf("docs.changed doc_id = %q, want chat-a1b2c3d4", event.DocID)
	}

	// Ids outside the localstore vocabulary are not broadcast.
	srv.BroadcastDocsChanged(core.ChatsDoc)
	if _, err := client.readFrame(300 * time.Millisecond); err == nil {
		t.Fatalf("docs.changed broadcast for %q reached the client", core.ChatsDoc)
	}
}

// TestServerDocsGetChatDocument covers the docs.get chat-document gate
// the desktop proxy's LoadChatItems rides since chat.mirror retired:
// a well-formed "chat-"+id name reaches the backend, docs.set on a
// chat document stays refused, and malformed names are bad_request.
func TestServerDocsGetChatDocument(t *testing.T) {
	backend := newChatDocChannelFakeBackend()
	srv, device, certPEM := newDocChannelServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	get := decodeDocResult[struct {
		Value   json.RawMessage `json:"value"`
		Version uint64          `json:"version"`
	}](t, client.request(t, "docs.get", map[string]any{"name": "chat-a1b2c3d4"}))
	if !strings.Contains(string(get.Value), `"a1b2c3d4"`) {
		t.Fatalf("docs.get chat value = %s, want the chat document", get.Value)
	}

	resp := client.request(t, "docs.set", map[string]any{
		"name": "chat-a1b2c3d4", "value": json.RawMessage(`{}`), "version": 0,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("docs.set chat doc = %+v, want bad_request", resp.Error)
	}

	resp = client.request(t, "docs.get", map[string]any{"name": "chat-../etc"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("docs.get malformed chat name = %+v, want bad_request", resp.Error)
	}
}
