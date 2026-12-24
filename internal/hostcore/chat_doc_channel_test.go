package hostcore

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
)

// newMirrorRuntime builds a runtime that was never started and never
// opened the chat, backed only by the given document service. (The name
// is historical: it first served the retired mirror tests.)
func newMirrorRuntime(t *testing.T, docs core.DocService) *ChatRuntime {
	t.Helper()
	return NewChatRuntime(SessionConfig{
		Docs:     docs,
		Context:  context.Background(),
		Post:     func(fn func()) { fn() },
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
	})
}

func TestChatDocChannelDocGetSetRoundtrip(t *testing.T) {
	svc := openRuntimeService(t)
	r := newMirrorRuntime(t, svc)

	chat := core.Chat{ID: "a1b2c3d4", Title: "roundtrip", Created: 1700000000, Updated: 1700000000000}
	raw, err := json.Marshal(core.ChatsDocValue{Chats: []core.Chat{chat}})
	if err != nil {
		t.Fatal(err)
	}
	_, baseVersion, err := r.DocGet(core.ChatsDoc)
	if err != nil {
		t.Fatalf("DocGet (base): %v", err)
	}
	version, err := r.DocSetRaw(core.ChatsDoc, raw, baseVersion)
	if err != nil {
		t.Fatalf("DocSetRaw: %v", err)
	}
	if version != baseVersion+1 {
		t.Fatalf("DocSetRaw version = %d, want %d", version, baseVersion+1)
	}

	got, gotVersion, err := r.DocGet(core.ChatsDoc)
	if err != nil {
		t.Fatalf("DocGet: %v", err)
	}
	if gotVersion != version {
		t.Fatalf("DocGet version = %d, want %d", gotVersion, version)
	}
	var decoded core.ChatsDocValue
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("decode DocGet value: %v", err)
	}
	found := false
	for _, c := range decoded.Chats {
		if c.ID == chat.ID && c.Title == chat.Title {
			found = true
		}
	}
	if !found {
		t.Fatalf("DocGet chats = %+v, want chat %s present", decoded.Chats, chat.ID)
	}

	// A stale CAS version is refused, and an unknown document name too.
	if _, err := r.DocSetRaw(core.ChatsDoc, raw, baseVersion); err == nil {
		t.Fatalf("DocSetRaw with stale version succeeded, want conflict")
	}
	if _, err := r.DocSetRaw("jijm.unknown", raw, 0); err == nil {
		t.Fatalf("DocSetRaw with unknown name succeeded, want error")
	}
}

func TestChatDocChannelAppendAndEditItems(t *testing.T) {
	svc := openRuntimeService(t)
	r := newMirrorRuntime(t, svc)
	meta := createRuntimeChat(t, svc, "b2c3d4e5")

	docID, err := r.AppendChatDocItem(meta.ID, core.ChatItem{Kind: core.ChatUser, Text: "hello docs"})
	if err != nil {
		t.Fatalf("AppendChatDocItem: %v", err)
	}
	if docID == "" {
		t.Fatalf("AppendChatDocItem returned empty doc id")
	}
	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	visible := false
	for _, item := range items {
		if item.DocID == docID && item.Text == "hello docs" {
			visible = true
		}
	}
	if !visible {
		t.Fatalf("LoadChatItems = %+v, want appended item %s visible", items, docID)
	}

	if err := r.SetChatDocItemText(meta.ID, docID, "edited"); err != nil {
		t.Fatalf("SetChatDocItemText: %v", err)
	}
	if err := r.SetChatDocItemFields(meta.ID, docID, map[string]any{"tool_summary": "edited again"}); err != nil {
		t.Fatalf("SetChatDocItemFields: %v", err)
	}
	items, err = svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems after edits: %v", err)
	}
	edited := false
	for _, item := range items {
		if item.DocID == docID && item.Text == "edited" && item.ToolSummary == "edited again" {
			edited = true
		}
	}
	if !edited {
		t.Fatalf("LoadChatItems after edits = %+v, want text %q and tool_summary %q", items, "edited", "edited again")
	}
}

func TestChatDocChannelCreateRowMetaAndDelete(t *testing.T) {
	svc := openRuntimeService(t)
	r := newMirrorRuntime(t, svc)

	now := time.Now()
	chat := core.Chat{ID: "c3d4e5f6", Title: "created row", Created: now.Unix(), Updated: now.UnixMilli()}
	if err := r.CreateChatRow(chat); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	meta, ok := r.ChatDocMeta(chat.ID)
	if !ok || meta.Title != "created row" {
		t.Fatalf("ChatDocMeta = %+v, ok=%v, want created row", meta, ok)
	}
	title, ok := r.ChatDocTitle(chat.ID)
	if !ok || title != "created row" {
		t.Fatalf("ChatDocTitle = %q, ok=%v", title, ok)
	}
	if _, ok := r.ChatDocMeta("00000000"); ok {
		t.Fatalf("ChatDocMeta for unknown chat reported ok")
	}

	if err := r.DeleteChatDoc(chat.ID); err != nil {
		t.Fatalf("DeleteChatDoc: %v", err)
	}
	if _, ok := r.ChatDocMeta(chat.ID); ok {
		t.Fatalf("ChatDocMeta after delete reported ok")
	}
	if _, ok := r.ChatDocTitle(chat.ID); ok {
		t.Fatalf("ChatDocTitle after delete reported ok")
	}
}

func TestChatDocChannelRebind(t *testing.T) {
	svc := openRuntimeService(t)
	r := newMirrorRuntime(t, svc)

	project := core.Project{ID: "p1p1p1p1", Name: "proj", Path: "/tmp/proj", Created: 1700000000}
	if err := r.UpsertProject(project); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	chat := core.Chat{ID: "d4e5f6a7", Title: "rebind me", ProjectID: project.ID, Created: 1700000000, Updated: 1700000000000}
	if err := r.CreateChatRow(chat); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}

	moved, err := r.RebindProjectHost(project.ID, "host-b")
	if err != nil {
		t.Fatalf("RebindProjectHost: %v", err)
	}
	if len(moved) != 1 || moved[0] != chat.ID {
		t.Fatalf("RebindProjectHost moved = %v, want [%s]", moved, chat.ID)
	}
	if got := r.ProjectDocHostBinding(project.ID); got != "host-b" {
		t.Fatalf("ProjectDocHostBinding = %q, want host-b", got)
	}
	meta, ok := r.ChatDocMeta(chat.ID)
	if !ok || meta.HostID != "host-b" {
		t.Fatalf("ChatDocMeta after project rebind = %+v, ok=%v", meta, ok)
	}

	if err := r.RebindChatHost(chat.ID, "host-c"); err != nil {
		t.Fatalf("RebindChatHost: %v", err)
	}
	meta, ok = r.ChatDocMeta(chat.ID)
	if !ok || meta.HostID != "host-c" {
		t.Fatalf("ChatDocMeta after chat rebind = %+v, ok=%v", meta, ok)
	}
	if _, name := r.ChatDocHostBinding(project.ID); name == "" {
		t.Logf("ChatDocHostBinding name empty for remote host (name may be unresolved)")
	}

	if r.ProjectDocDeleted(project.ID) {
		t.Fatalf("ProjectDocDeleted reported deleted for live project")
	}
	if name := r.HostDocName("host-c"); name == "" {
		t.Logf("HostDocName empty for host without a synced name row")
	}
	if chats := r.ChatDocList(); len(chats) != 1 {
		t.Fatalf("ChatDocList len = %d, want 1", len(chats))
	}
	if projects := r.ProjectDocList(); len(projects) != 1 {
		t.Fatalf("ProjectDocList len = %d, want 1", len(projects))
	}
}

func TestChatDocChannelDocsNotReady(t *testing.T) {
	r := newMirrorRuntime(t, nil)
	if _, _, err := r.DocGet(core.ChatsDoc); !errors.Is(err, model.ErrNotReady) {
		t.Fatalf("DocGet with nil Docs = %v, want ErrNotReady", err)
	}
	if _, err := r.DocSetRaw(core.ChatsDoc, []byte("{}"), 0); !errors.Is(err, model.ErrNotReady) {
		t.Fatalf("DocSetRaw with nil Docs = %v, want ErrNotReady", err)
	}
	if _, err := r.AppendChatDocItem("a1b2c3d4", core.ChatItem{}); !errors.Is(err, model.ErrNotReady) {
		t.Fatalf("AppendChatDocItem with nil Docs = %v, want ErrNotReady", err)
	}
	if _, ok := r.ChatDocMeta("a1b2c3d4"); ok {
		t.Fatalf("ChatDocMeta with nil Docs reported ok")
	}
}

func TestChatDocChannelDocumentsChangedBroadcasts(t *testing.T) {
	svc := openRuntimeService(t)
	r := newMirrorRuntime(t, svc)

	var got []string
	r.SetDocChangeBroadcaster(func(docID string) { got = append(got, docID) })

	r.DocumentsChanged("workspace")
	r.DocumentsChanged("chat-a1b2c3d4")
	// The chats-document reload signal is not a document id clients
	// fetch, so it is not broadcast.
	r.DocumentsChanged(core.ChatsDoc)

	want := []string{"workspace", "chat-a1b2c3d4"}
	if len(got) != len(want) {
		t.Fatalf("broadcasts = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("broadcasts = %v, want %v", got, want)
		}
	}
}
