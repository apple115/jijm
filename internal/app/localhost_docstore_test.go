package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

// fakeDocCaller records every RPC and answers from canned payloads, so
// the proxy contract is tested without a host process.
type fakeDocCall struct {
	Method string
	Params map[string]any
}

type fakeDocCaller struct {
	mu           sync.Mutex
	calls        []fakeDocCall
	errByMethod  map[string]error
	blobData     []byte
	mirrorTotal  int
	mirrorItems  []remote.ChatItem
	docGetValue  json.RawMessage
	docGetName   string
	retryAttempt int
	moved        []string
	appendDocID  string
}

func (f *fakeDocCaller) Call(_ context.Context, method string, params, result any) error {
	decoded := decodeDocParams(params)
	f.mu.Lock()
	f.calls = append(f.calls, fakeDocCall{Method: method, Params: decoded})
	if err := f.errByMethod[method]; err != nil {
		f.mu.Unlock()
		return err
	}
	f.mu.Unlock()
	return f.respond(method, decoded, result)
}

func decodeDocParams(params any) map[string]any {
	if params == nil {
		return map[string]any{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return map[string]any{"_unmarshal_error": err.Error()}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func docRespond(result any, payload any) error {
	if result == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func (f *fakeDocCaller) callsFor(method string) []fakeDocCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeDocCall
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeDocCaller) count(method string) int { return len(f.callsFor(method)) }

func testLocalEndpoint() remote.LocalEndpoint {
	return remote.LocalEndpoint{
		Version: remote.LocalEndpointVersion, Socket: "/tmp/jijm-test.sock",
		WorkspaceID: "fedcba9876543210", HostID: "0123456789abcdef", HostKind: "macos",
	}
}

func (f *fakeDocCaller) respond(method string, params map[string]any, result any) error {
	switch method {
	case "docs.get":
		value := f.docGetValue
		if value == nil {
			value = json.RawMessage(`{"chats":[]}`)
		}
		return docRespond(result, map[string]any{"value": value, "version": 7})
	case "docs.set":
		return docRespond(result, map[string]any{"version": 8})
	case "chat.mirror":
		chatID, _ := params["chat_id"].(string)
		if chatID == "missing" {
			return &remote.ProtocolError{Code: "unknown_chat", Message: "no such chat"}
		}
		offset := int(docNumber(params["offset"]))
		limit := int(docNumber(params["limit"]))
		if limit <= 0 {
			limit = 50
		}
		end := offset + limit
		if end > len(f.mirrorItems) {
			end = len(f.mirrorItems)
		}
		if offset > len(f.mirrorItems) {
			offset = len(f.mirrorItems)
		}
		page := append([]remote.ChatItem(nil), f.mirrorItems[offset:end]...)
		return docRespond(result, map[string]any{"items": page, "total": f.mirrorTotal, "offset": offset})
	case "chat.doc_list":
		return docRespond(result, map[string]any{"chats": []core.Chat{{ID: "91dd6eaf", Title: "Listed"}}})
	case "project.doc_list":
		return docRespond(result, map[string]any{"projects": []core.ProjectWire{{Project: core.Project{ID: "1a2b3c4d", Name: "Work"}, HostID: "0123456789abcdef"}}})
	case "chat.doc_meta":
		return docRespond(result, map[string]any{"chat": core.Chat{ID: "91dd6eaf", Title: "Meta"}, "ok": true})
	case "chat.doc_title":
		return docRespond(result, map[string]any{"title": "Meta", "ok": true})
	case "chat.doc_host_binding":
		return docRespond(result, map[string]any{"host_id": "0123456789abcdef", "name": ""})
	case "project.doc_host_binding":
		return docRespond(result, map[string]any{"host_id": "0123456789abcdef"})
	case "project.doc_deleted":
		return docRespond(result, map[string]any{"deleted": params["project_id"] == "deadbeef"})
	case "host.doc_name":
		return docRespond(result, map[string]any{"name": "Studio"})
	case "chat.doc_append":
		id := f.appendDocID
		if id == "" {
			id = "aaaaaaaaaaaaaaaa"
		}
		return docRespond(result, map[string]any{"doc_id": id})
	case "chat.doc_retry":
		attempt := f.retryAttempt
		if attempt == 0 {
			attempt = 3
		}
		return docRespond(result, map[string]any{"attempt": attempt})
	case "chat.doc_rebind_project":
		moved := f.moved
		if moved == nil {
			moved = []string{"91dd6eaf"}
		}
		return docRespond(result, map[string]any{"moved": moved})
	case "blob.get":
		offset := docNumber(params["offset"])
		max := docNumber(params["max"])
		if offset >= int64(len(f.blobData)) {
			return docRespond(result, remote.BlobGetResult{Data: []byte{}, Next: int64(len(f.blobData)), EOF: true})
		}
		end := offset + max
		if end > int64(len(f.blobData)) || max <= 0 {
			end = int64(len(f.blobData))
		}
		data := append([]byte(nil), f.blobData[offset:end]...)
		return docRespond(result, remote.BlobGetResult{Data: data, Next: end, EOF: end >= int64(len(f.blobData))})
	default:
		return docRespond(result, map[string]any{})
	}
}

func docNumber(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return 0
	}
}

func oneCall(t *testing.T, f *fakeDocCaller, method string) fakeDocCall {
	t.Helper()
	calls := f.callsFor(method)
	if len(calls) != 1 {
		t.Fatalf("%s calls = %d, want 1 (%+v)", method, len(calls), calls)
	}
	return calls[0]
}

func nestedMap(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("params[%q] = %T (%v), want object", key, m[key], m[key])
	}
	return v
}

// TestLocalHostDocStoreWriteRPCs asserts every write method's RPC name
// and parameter shape against the recording fake.
func TestLocalHostDocStoreWriteRPCs(t *testing.T) {
	fake := &fakeDocCaller{moved: []string{"91dd6eaf", "abcdef01"}}
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")
	ctx := context.Background()

	// AppendChatItem -> chat.doc_append, doc_id returned.
	docID, err := store.AppendChatItem("chat1", core.ChatItem{
		ID: "msg:1", Kind: core.ChatUser, Text: "hello",
		Time:   time.UnixMilli(1234),
		Images: []core.ChatImage{{Name: "a.png", MediaType: "image/png", Data: []byte{1, 2, 3}}},
	})
	if err != nil || docID != "aaaaaaaaaaaaaaaa" {
		t.Fatalf("AppendChatItem = %q, %v", docID, err)
	}
	call := oneCall(t, fake, "chat.doc_append")
	if call.Params["chat_id"] != "chat1" {
		t.Fatalf("append chat_id = %v", call.Params)
	}
	// The host decodes the item as a core.ChatItem, so it travels with
	// Go field names and inline blob bytes (base64 "AQID" for {1,2,3}).
	item := nestedMap(t, call.Params, "item")
	if item["Kind"] != "user" || item["Text"] != "hello" {
		t.Fatalf("append item = %+v", item)
	}
	images, _ := item["Images"].([]any)
	if len(images) != 1 {
		t.Fatalf("append images = %+v", item["Images"])
	}
	if img, _ := images[0].(map[string]any); img["Name"] != "a.png" || img["MediaType"] != "image/png" || img["Data"] != "AQID" {
		t.Fatalf("append image = %+v", images[0])
	}

	// CreateChatRow -> chat.doc_create_row.
	if err := store.CreateChatRow(core.Chat{ID: "91dd6eaf", Title: "T", HostID: "0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	call = oneCall(t, fake, "chat.doc_create_row")
	if chat := nestedMap(t, call.Params, "chat"); chat["id"] != "91dd6eaf" || chat["host_id"] != "0123456789abcdef" {
		t.Fatalf("create_row chat = %+v", chat)
	}

	// SetChatItemText / Fields.
	if err := store.SetChatItemText("chat1", "aaaaaaaaaaaaaaaa", "edited"); err != nil {
		t.Fatal(err)
	}
	call = oneCall(t, fake, "chat.doc_set_text")
	if call.Params["chat_id"] != "chat1" || call.Params["item_id"] != "aaaaaaaaaaaaaaaa" || call.Params["text"] != "edited" {
		t.Fatalf("set_text params = %+v", call.Params)
	}
	if err := store.SetChatItemFields("chat1", "aaaaaaaaaaaaaaaa", map[string]any{"undelivered": true}); err != nil {
		t.Fatal(err)
	}
	call = oneCall(t, fake, "chat.doc_set_fields")
	if fields := nestedMap(t, call.Params, "fields"); fields["undelivered"] != true {
		t.Fatalf("set_fields params = %+v", call.Params)
	}

	// RetryChatItem -> chat.doc_retry, attempt returned.
	attempt, err := store.RetryChatItem("chat1", "aaaaaaaaaaaaaaaa")
	if err != nil || attempt != 3 {
		t.Fatalf("RetryChatItem = %d, %v", attempt, err)
	}
	call = oneCall(t, fake, "chat.doc_retry")
	if call.Params["item_id"] != "aaaaaaaaaaaaaaaa" {
		t.Fatalf("retry params = %+v", call.Params)
	}

	// UpsertProject carries host_id on the wire shape.
	if err := store.UpsertProject(core.Project{ID: "1a2b3c4d", Name: "Work", HostID: "fedcba9876543210"}); err != nil {
		t.Fatal(err)
	}
	call = oneCall(t, fake, "chat.doc_upsert_project")
	if project := nestedMap(t, call.Params, "project"); project["id"] != "1a2b3c4d" || project["host_id"] != "fedcba9876543210" {
		t.Fatalf("upsert_project project = %+v", project)
	}

	// Rebinds.
	if err := store.RebindChatHost("chat1", "host2"); err != nil {
		t.Fatal(err)
	}
	call = oneCall(t, fake, "chat.doc_rebind_chat")
	if call.Params["chat_id"] != "chat1" || call.Params["host_id"] != "host2" {
		t.Fatalf("rebind_chat params = %+v", call.Params)
	}
	moved, err := store.RebindProjectHost("1a2b3c4d", "host3")
	if err != nil || len(moved) != 2 || moved[0] != "91dd6eaf" {
		t.Fatalf("RebindProjectHost = %v, %v", moved, err)
	}
	call = oneCall(t, fake, "chat.doc_rebind_project")
	if call.Params["project_id"] != "1a2b3c4d" || call.Params["host_id"] != "host3" {
		t.Fatalf("rebind_project params = %+v", call.Params)
	}

	// DocSet -> docs.set with the typed value marshaled; version returned.
	version, err := store.DocSet(ctx, core.ChatsDoc, core.ChatsDocValue{Chats: []core.Chat{{ID: "91dd6eaf"}}}, 7)
	if err != nil || version != 8 {
		t.Fatalf("DocSet = %d, %v", version, err)
	}
	call = oneCall(t, fake, "docs.set")
	if call.Params["name"] != core.ChatsDoc || docNumber(call.Params["version"]) != 7 {
		t.Fatalf("docs.set params = %+v", call.Params)
	}
	rawValue, _ := call.Params["value"].(map[string]any)
	if rawValue == nil || rawValue["chats"] == nil {
		t.Fatalf("docs.set value = %+v", call.Params["value"])
	}
}

// TestLocalHostDocStoreDocGetSetPassthrough covers docs.get value
// passthrough and version-conflict errors reaching the caller intact
// enough for core.IsVersionConflict (the SaveChats merge predicate).
func TestLocalHostDocStoreDocGetSetPassthrough(t *testing.T) {
	fake := &fakeDocCaller{}
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")
	ctx := context.Background()

	raw, version, err := store.DocGet(ctx, core.ChatsDoc)
	if err != nil || version != 7 || string(raw) != `{"chats":[]}` {
		t.Fatalf("DocGet = %s, %d, %v", raw, version, err)
	}
	oneCall(t, fake, "docs.get")

	// Sentinel conflict: returned so errors.Is still finds it.
	conflict := fmt.Errorf("%w: jijm.chats is at 9, write carried 7", core.ErrVersionConflict)
	fake.errByMethod = map[string]error{"docs.set": conflict}
	if _, err := store.DocSet(ctx, core.ChatsDoc, core.ChatsDocValue{}, 7); !errors.Is(err, core.ErrVersionConflict) || !core.IsVersionConflict(err) {
		t.Fatalf("DocSet sentinel conflict = %v", err)
	}
	// Protocol-error conflict: the wire code carries the predicate.
	fake.errByMethod = map[string]error{"docs.set": &remote.ProtocolError{Code: "version_conflict", Message: "stale write"}}
	if _, err := store.DocSet(ctx, core.ChatsDoc, core.ChatsDocValue{}, 7); !core.IsVersionConflict(err) {
		t.Fatalf("DocSet protocol conflict = %v, want IsVersionConflict", err)
	}
	// Any other error also passes through, never swallowed.
	boom := errors.New("link down")
	fake.errByMethod = map[string]error{"docs.set": boom}
	if _, err := store.DocSet(ctx, core.ChatsDoc, core.ChatsDocValue{}, 7); !errors.Is(err, boom) {
		t.Fatalf("DocSet boom = %v", err)
	}
}

// TestLocalHostDocStoreReads covers the list/meta/title/binding RPCs.
func TestLocalHostDocStoreReads(t *testing.T) {
	fake := &fakeDocCaller{}
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")

	chats := store.ChatList()
	if len(chats) != 1 || chats[0].Title != "Listed" {
		t.Fatalf("ChatList = %+v", chats)
	}
	oneCall(t, fake, "chat.doc_list")

	projects := store.ProjectList()
	if len(projects) != 1 || projects[0].HostID != "0123456789abcdef" {
		t.Fatalf("ProjectList = %+v", projects)
	}
	oneCall(t, fake, "project.doc_list")

	meta, ok := store.ChatMeta("91dd6eaf")
	if !ok || meta.Title != "Meta" {
		t.Fatalf("ChatMeta = %+v, %v", meta, ok)
	}
	oneCall(t, fake, "chat.doc_meta")

	if title, ok := store.ChatTitle("91dd6eaf"); !ok || title != "Meta" {
		t.Fatalf("ChatTitle = %q, %v", title, ok)
	}
	oneCall(t, fake, "chat.doc_title")

	if hostID, _ := store.ChatHostBinding("1a2b3c4d"); hostID != "0123456789abcdef" {
		t.Fatalf("ChatHostBinding host = %q", hostID)
	}
	oneCall(t, fake, "chat.doc_host_binding")
	if got := store.ProjectHostBinding("1a2b3c4d"); got != "0123456789abcdef" {
		t.Fatalf("ProjectHostBinding = %q", got)
	}
	oneCall(t, fake, "project.doc_host_binding")
	if !store.ProjectDeleted("deadbeef") || store.ProjectDeleted("1a2b3c4d") {
		t.Fatal("ProjectDeleted mismatch")
	}
	if got := store.HostName("fedcba9876543210"); got != "Studio" {
		t.Fatalf("HostName = %q", got)
	}
	oneCall(t, fake, "host.doc_name")
	// The local host's own name stays empty without an RPC.
	before := fake.count("host.doc_name")
	if got := store.HostName(testLocalEndpoint().HostID); got != "" {
		t.Fatalf("local HostName = %q, want empty", got)
	}
	if fake.count("host.doc_name") != before {
		t.Fatal("local HostName issued an RPC")
	}
	if store.DeviceID() != testLocalEndpoint().HostID || store.WorkspaceID() != testLocalEndpoint().WorkspaceID || store.Dir() != "/tmp/gui-cache" {
		t.Fatalf("identity = %q/%q/%q", store.DeviceID(), store.WorkspaceID(), store.Dir())
	}
}

// TestLocalHostDocStoreLoadChatItemsPaging pages 55 mirror items and
// checks DocID carry-through; an unknown chat is empty, not an error.
func TestLocalHostDocStoreLoadChatItemsPaging(t *testing.T) {
	fake := &fakeDocCaller{mirrorTotal: 55}
	for i := 0; i < 55; i++ {
		kind := "assistant"
		if i%2 == 0 {
			kind = "user"
		}
		fake.mirrorItems = append(fake.mirrorItems, remote.ChatItem{
			ID: fmt.Sprintf("%016x", i+1), Kind: kind, Text: fmt.Sprintf("msg %d", i),
		})
	}
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")
	items, err := store.LoadChatItems("91dd6eaf")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 55 {
		t.Fatalf("LoadChatItems len = %d", len(items))
	}
	for i, item := range items {
		wantID := fmt.Sprintf("%016x", i+1)
		if item.DocID != wantID || item.ID != wantID {
			t.Fatalf("item %d ID/DocID = %q/%q, want %q", i, item.ID, item.DocID, wantID)
		}
	}
	if calls := fake.callsFor("chat.mirror"); len(calls) != 2 || docNumber(calls[1].Params["offset"]) != 50 {
		t.Fatalf("mirror calls = %+v, want pages at 0 and 50", calls)
	}

	items, err = store.LoadChatItems("missing")
	if err != nil || len(items) != 0 {
		t.Fatalf("unknown LoadChatItems = %+v, %v; want empty, nil", items, err)
	}
}

// TestLocalHostDocStoreBlobRange pages blob.get to the requested length.
func TestLocalHostDocStoreBlobRange(t *testing.T) {
	data := []byte(strings.Repeat("ab", remote.MaxBlobGetBytes/2+50)) // one page + 100 bytes
	fake := &fakeDocCaller{blobData: data}
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")
	const blobID = "0123456789abcdef0123456789abcdef"

	got, next, eof, err := store.BlobRange(blobID, 0, int64(len(data)))
	if err != nil || string(got) != string(data) || next != int64(len(data)) || !eof {
		t.Fatalf("full BlobRange = len %d next %d eof %v err %v", len(got), next, eof, err)
	}
	if calls := fake.count("blob.get"); calls != 2 {
		t.Fatalf("blob.get calls = %d, want 2 pages", calls)
	}

	got, next, eof, err = store.BlobRange(blobID, 10, 5)
	if err != nil || string(got) != string(data[10:15]) || next != 15 || eof {
		t.Fatalf("window BlobRange = %q next %d eof %v err %v", got, next, eof, err)
	}

	got, next, eof, err = store.BlobRange(blobID, int64(len(data))+5, 4)
	if err != nil || len(got) != 0 || next != int64(len(data)) || !eof {
		t.Fatalf("past-end BlobRange = %q next %d eof %v err %v", got, next, eof, err)
	}

	if _, _, _, err := store.BlobRange(blobID, -1, 1); err == nil {
		t.Fatal("negative offset accepted")
	}
}

// TestGUIOpenerProxyWithAndWithoutEndpoint covers both opener branches:
// endpoint known -> proxy service over a non-nil projection; no
// endpoint anywhere -> the old projection-only behaviour.
func TestGUIOpenerProxyWithAndWithoutEndpoint(t *testing.T) {
	t.Run("endpoint known", func(t *testing.T) {
		ep := writeLocalEndpointForTest(t, "fedcba9876543210")
		cacheDir := t.TempDir()
		t.Setenv("JIJM_GUI_CACHE", cacheDir)
		a := New("")
		opened := a.guiDocumentsOpener()()
		defer opened.close()
		if opened.err != nil {
			t.Fatal(opened.err)
		}
		store, ok := opened.service.(*localHostDocStore)
		if !ok {
			t.Fatalf("service = %T, want *localHostDocStore", opened.service)
		}
		if opened.projection == nil {
			t.Fatal("projection is nil")
		}
		if store.DeviceID() != ep.HostID || store.WorkspaceID() != ep.WorkspaceID {
			t.Fatalf("proxy identity = %q/%q", store.DeviceID(), store.WorkspaceID())
		}
	})

	t.Run("no endpoint", func(t *testing.T) {
		cacheDir := t.TempDir()
		t.Setenv("JIJM_GUI_CACHE", cacheDir)
		t.Setenv("JIJM_LOCAL_ENDPOINT", cacheDir+"/absent-host.local.json")
		a := New("")
		opened := a.guiDocumentsOpener()()
		defer opened.close()
		if opened.err != nil {
			t.Fatal(opened.err)
		}
		cache, ok := opened.service.(*projectionStore)
		if !ok {
			t.Fatalf("service = %T, want *projectionStore fallback", opened.service)
		}
		if opened.projection != cache {
			t.Fatal("fallback service and projection differ")
		}
	})
}

// TestDocsChangedEventRefreshesChatDoc drives a docs.changed event
// through handleEvent and asserts the proxy's mirror read happens and
// the open chat's rows refresh.
func TestDocsChangedEventRefreshesChatDoc(t *testing.T) {
	fake := &fakeDocCaller{mirrorTotal: 2, mirrorItems: []remote.ChatItem{
		{ID: "0000000000000001", Kind: "user", Text: "one"},
		{ID: "0000000000000002", Kind: "assistant", Text: "two"},
	}}
	a := New("")
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")
	ui.do(t, func() {
		a.localDocs = store
		a.chats = []*chatState{{meta: core.Chat{ID: "91dd6eaf", ProjectID: "1a2b3c4d"}}}
	})
	link := &remoteChatLink{app: a}
	ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "docs.changed",
			Data: json.RawMessage(`{"doc_id":"chat-91dd6eaf"}`),
		})
	})
	waitFor(t, "chat.mirror after docs.changed", 5*time.Second, func() bool {
		return fake.count("chat.mirror") >= 1
	})
	// Give the apply step on the UI loop a moment, then read on it.
	time.Sleep(100 * time.Millisecond)
	ui.do(t, func() {
		c := a.chatByID("91dd6eaf")
		if c == nil || len(c.items) != 2 {
			t.Fatalf("chat items after docs.changed = %+v", c)
		}
		if c.items[0].DocID != "0000000000000001" || c.items[1].Text != "two" {
			t.Fatalf("refreshed items = %+v", c.items)
		}
	})
}

// TestLoadLocalHostDocsOnOpenTrigger covers the postOpen hook: a proxy
// store for this host re-reads both lists (docs.get for chats and for
// projects); a different host, or a non-proxy store, triggers nothing.
func TestLoadLocalHostDocsOnOpenTrigger(t *testing.T) {
	fake := &fakeDocCaller{}
	a := New("")
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")
	ui.do(t, func() { a.localDocs = store })

	// A different host coming online must not trigger local reads.
	ui.do(t, func() { a.loadLocalHostDocsOnOpen("fedcba9876543210") })
	time.Sleep(50 * time.Millisecond)
	if fake.count("docs.get") != 0 {
		t.Fatalf("foreign host triggered %d docs.get", fake.count("docs.get"))
	}

	ui.do(t, func() { a.loadLocalHostDocsOnOpen(testLocalEndpoint().HostID) })
	waitFor(t, "docs.get for chats+projects after open", 5*time.Second, func() bool {
		return fake.count("docs.get") >= 2
	})
	names := map[string]bool{}
	for _, c := range fake.callsFor("docs.get") {
		if n, _ := c.Params["name"].(string); n != "" {
			names[n] = true
		}
	}
	if !names[core.ChatsDoc] || !names[core.ProjectsDoc] {
		t.Fatalf("docs.get names = %v, want chats+projects", names)
	}
}

// TestLocalHostDocStoreLazyCallerOffline: with no link resolved, every
// RPC surfaces errRemoteChatOffline instead of a fabricated result.
func TestLocalHostDocStoreLazyCallerOffline(t *testing.T) {
	a := New("")
	store := newLocalHostDocStore(lazyLocalHostDocCaller{app: a, hostID: testLocalEndpoint().HostID}, testLocalEndpoint(), "/tmp/gui-cache")
	if _, err := store.AppendChatItem("chat1", core.ChatItem{Kind: core.ChatUser, Text: "hi"}); !errors.Is(err, errRemoteChatOffline) {
		t.Fatalf("AppendChatItem offline err = %v", err)
	}
	if _, _, err := store.DocGet(context.Background(), core.ChatsDoc); !errors.Is(err, errRemoteChatOffline) {
		t.Fatalf("DocGet offline err = %v", err)
	}
	if items, err := store.LoadChatItems("91dd6eaf"); !errors.Is(err, errRemoteChatOffline) || items != nil {
		t.Fatalf("LoadChatItems offline = %+v, %v", items, err)
	}
}

// TestPostOpenReloadsListsThroughLocalHostProxy drives the real
// postOpen hook: when the local host link for the proxy's endpoint
// comes online, both lists are re-read through docs.get.
func TestPostOpenReloadsListsThroughLocalHostProxy(t *testing.T) {
	fake := &fakeDocCaller{}
	a := New("")
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	store := newLocalHostDocStore(fake, testLocalEndpoint(), "/tmp/gui-cache")
	ui.do(t, func() { a.localDocs = store })
	link := &remoteChatLink{app: a, record: remoteHostRecord{HostID: testLocalEndpoint().HostID}}
	ui.do(t, func() { link.postOpen(nil, 1) })
	waitFor(t, "docs.get after postOpen", 5*time.Second, func() bool {
		return fake.count("docs.get") >= 2
	})
}
