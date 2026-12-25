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

type chatDocChannelFakeBackend struct {
	Backend
	mu       sync.Mutex
	chats    []core.Chat
	projects []core.Project
	deleted  map[string]bool
	meta     map[string]core.Chat
	items    map[string][]core.ChatItem
	hosts    map[string]string
	docSeq   int
}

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
		deleted: map[string]bool{},
		items:   map[string][]core.ChatItem{},
		hosts:   map[string]string{},
	}
}

func (b *chatDocChannelFakeBackend) DocGet(name string) (json.RawMessage, uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id, ok := strings.CutPrefix(name, "chat-"); ok {
		return json.RawMessage(`{"schema":1,"chat_id":"` + id + `","items":{}}`), 3, nil
	}
	return nil, 0, core.ErrNotFound
}

func (b *chatDocChannelFakeBackend) UpdateChatFields(chat core.Chat) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.chats {
		if b.chats[i].ID == chat.ID {
			b.chats[i] = chat
			return nil
		}
	}
	b.chats = append(b.chats, chat)
	return nil
}

func (b *chatDocChannelFakeBackend) RemoveProject(projectID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.projects[:0]
	for _, p := range b.projects {
		if p.ID != projectID {
			out = append(out, p)
		}
	}
	b.projects = out
	b.deleted[projectID] = true
	return nil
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

func (b *chatDocChannelFakeBackend) ProjectDocDeleted(projectID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.deleted[projectID]
}

func (b *chatDocChannelFakeBackend) HostDocName(hostID string) string {
	return "name-of-" + hostID
}

func (b *chatDocChannelFakeBackend) ChatDocTitle(chatID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	chat, ok := b.meta[chatID]
	return chat.Title, ok
}

func (b *chatDocChannelFakeBackend) LoadChatDocItemsPage(chatID string, beforeIndex, limit int) (core.ChatItemsPage, error) {
	b.mu.Lock()
	items := append([]core.ChatItem(nil), b.items[chatID]...)
	b.mu.Unlock()
	total := len(items)
	if limit <= 0 {
		limit = core.DefaultChatPageSize
	}
	end := total
	if beforeIndex >= 0 && beforeIndex < end {
		end = beforeIndex
	}
	start := max(0, end-limit)
	return core.ChatItemsPage{
		Items:         items[start:end],
		StartIndex:    start,
		Total:         total,
		HasMoreBefore: start > 0,
	}, nil
}

func (b *chatDocChannelFakeBackend) SearchChatDocItems(chatID, query string, limit int) ([]core.ChatInThreadMatch, error) {
	return []core.ChatInThreadMatch{}, nil
}

func (b *chatDocChannelFakeBackend) ChatDocTurnSummaries(chatID string) ([]core.ChatTurnSummary, error) {
	return []core.ChatTurnSummary{}, nil
}

func (b *chatDocChannelFakeBackend) ChatDocFileChanges(chatID string) ([]core.ChatFileRef, error) {
	return []core.ChatFileRef{}, nil
}

func (b *chatDocChannelFakeBackend) LoadChatDocSnapshot(chatID, snapshotID string) ([]byte, bool, error) {
	return nil, false, nil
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

	list := decodeDocResult[struct {
		Chats []core.Chat `json:"chats"`
	}](t, client.request(t, "chat.doc_list", nil))
	if list.Chats == nil {
		t.Fatalf("chat.doc_list chats = null, want []")
	}

	resp := client.request(t, "chat.doc_update_chat", map[string]any{
		"chat": core.Chat{ID: "a1b2c3d4", Title: "wire chat"},
	})
	if !resp.OK {
		t.Fatalf("chat.doc_update_chat: %+v", resp.Error)
	}
	gotList := decodeDocResult[struct {
		Chats []core.Chat `json:"chats"`
	}](t, client.request(t, "chat.doc_list", nil))
	if len(gotList.Chats) != 1 || gotList.Chats[0].ID != "a1b2c3d4" || gotList.Chats[0].Title != "wire chat" {
		t.Fatalf("chat.doc_list = %+v, want updated chat", gotList.Chats)
	}
	projResp := client.request(t, "chat.doc_upsert_project", map[string]any{
		"project": core.ProjectWire{Project: core.Project{ID: "p1p1p1p1", Name: "p"}},
	})
	if !projResp.OK {
		t.Fatalf("chat.doc_upsert_project: %+v", projResp.Error)
	}
	delResp := client.request(t, "chat.doc_delete_project", map[string]any{"project_id": "p1p1p1p1"})
	if !delResp.OK {
		t.Fatalf("chat.doc_delete_project: %+v", delResp.Error)
	}
	deleted := decodeDocResult[struct {
		Deleted bool `json:"deleted"`
	}](t, client.request(t, "project.doc_deleted", map[string]any{"project_id": "p1p1p1p1"}))
	if !deleted.Deleted {
		t.Fatalf("project.doc_deleted = false, want true")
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
		{"docs.get", map[string]any{"name": core.ChatsDoc}},
		{"chat.doc_update_chat", map[string]any{}},
		{"chat.doc_update_chat", map[string]any{"chat": map[string]any{"title": "no id"}}},
		{"chat.doc_delete_project", map[string]any{}},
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
		{"docs.get", map[string]any{"name": "chat-a1b2c3d4"}},
		{"chat.doc_update_chat", map[string]any{"chat": map[string]any{"id": "a1b2c3d4"}}},
		{"chat.doc_delete_project", map[string]any{"project_id": "p1p1p1p1"}},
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

	srv.BroadcastDocsChanged(core.ChatsDoc)
	if _, err := client.readFrame(300 * time.Millisecond); err == nil {
		t.Fatalf("docs.changed broadcast for %q reached the client", core.ChatsDoc)
	}
}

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

	resp := client.request(t, "docs.get", map[string]any{"name": "chat-../etc"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("docs.get malformed chat name = %+v, want bad_request", resp.Error)
	}
}
