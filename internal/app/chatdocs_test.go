package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"jijm/internal/doc"
)

// newChatDocsHarness builds an App whose active chat is backed by a real
// local document service on a temporary directory.
func newChatDocsHarness(t *testing.T) (*App, *localDocsService, *chatState, string) {
	t.Helper()
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	c := &chatState{meta: Chat{
		ID:        "9f8e7d6c",
		Title:     "doc chat",
		SessionID: "session-1",
		Created:   1762764000,
		Updated:   1762764000000,
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	return a, svc, c, dir
}

func loadChatDocItems(t *testing.T, svc *localDocsService, chatID string) []ChatItem {
	t.Helper()
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s): %v", chatID, err)
	}
	return items
}

func readChatOpsFile(t *testing.T, dir, chatID string) []doc.Op {
	t.Helper()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	ops, err := store.ReadChatOps(chatID)
	if err != nil {
		t.Fatalf("ReadChatOps: %v", err)
	}
	return ops
}

func chatDocItemForTest(t *testing.T, svc *localDocsService, chatID, itemID string) *doc.Item {
	t.Helper()
	chat, err := svc.ChatDoc(chatID)
	if err != nil {
		t.Fatalf("chat document %s is not loaded: %v", chatID, err)
	}
	item := chat.Items[itemID]
	if item == nil {
		t.Fatalf("item %s is not in chat document %s", itemID, chatID)
	}
	return item
}

func waitChatDocPost(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the document replay never posted its result")
	}
}

// TestSyncAppliedChatOpsRefreshOpenProjection covers the visible half of host
// execution: a host's assistant reply and item.exec state arrive as document
// ops, but an open conversation was built once from that document and sync
// never re-read it. The row stayed on 待同步 until the app restarted.
func TestSyncAppliedChatOpsRefreshOpenProjection(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	chatID := c.meta.ID
	writeLocalChats(t, svc, []Chat{{
		ID: chatID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})

	const phone = "aaaaaaaaaaaaaaaa"
	const itemID = "1234567890abcdef"
	now := time.Now().UnixMilli()
	apply := func(ops []doc.Op) {
		t.Helper()
		if err := svc.SyncApply("chat-"+chatID, ops); err != nil {
			t.Fatalf("apply chat ops: %v", err)
		}
	}
	apply([]doc.Op{
		mustChatOp(t, chatID, phone, 1, now, "item.add", map[string]any{
			"id": itemID, "kind": "user", "author": phone, "created_ms": now,
		}),
		mustChatOp(t, chatID, phone, 2, now+1, "item.text", map[string]any{
			"id": itemID, "device": phone, "seq": uint64(1), "text": "from the phone",
		}),
	})

	// The selection path installs the document rows into the projection.
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	c.items = items
	c.touchItems()
	a.chat = c.items

	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	svc.SetDocumentChangeHook(a.onLocalDocumentChanged)

	// The host finishes the turn: a new assistant row plus the item's exec
	// state. These are exactly the ops a sync push delivers.
	apply([]doc.Op{
		mustChatOp(t, chatID, phone, 3, now+2, "item.add", map[string]any{
			"id": "abcdef1234567890", "kind": "assistant", "author": svc.DeviceID(), "created_ms": now + 2,
		}),
		mustChatOp(t, chatID, phone, 4, now+3, "item.text", map[string]any{
			"id": "abcdef1234567890", "device": phone, "seq": uint64(1), "text": "reply from host",
		}),
		mustChatOp(t, chatID, svc.DeviceID(), 1, now+4, "item.exec", map[string]any{
			"item_id": itemID, "state": "done", "host_id": svc.DeviceID(), "attempt": 1,
		}),
	})

	deadline := time.Now().Add(2 * time.Second)
	for {
		var (
			assistant bool
			execState string
		)
		ui.do(t, func() {
			c := a.chatByID(chatID)
			if c == nil {
				return
			}
			for _, it := range c.items {
				if it.DocID == "abcdef1234567890" && it.Kind == ChatAssistant && it.Text == "reply from host" {
					assistant = true
				}
				if it.DocID == itemID {
					execState = it.ExecState
				}
			}
			// The refresh must not disturb the selection or replace the
			// mirrored slice with a copy the list no longer draws.
			if a.activeChatID != chatID {
				t.Errorf("active chat = %q, want %q", a.activeChatID, chatID)
			}
			if !sameChatItems(a.chat, c.items) {
				t.Error("the active mirror was not refreshed")
			}
		})
		if assistant && execState == "done" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("projection did not refresh: assistant=%v exec=%q", assistant, execState)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func mustChatOp(t *testing.T, chatID, device string, seq uint64, ms int64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, typ, payload)
	if err != nil {
		t.Fatal(err)
	}
	return op
}

// TestChatDocRoundTrip is the task's failing test: every conversation row
// written through the app is rebuilt from the chat document after a close
// and reopen, with stable ids and the same order.
func TestChatDocRoundTrip(t *testing.T) {
	a, svc, c, dir := newChatDocsHarness(t)

	a.appendUserFor(c, "hello", nil)
	a.appendAssistantFor(c, "as:u1:0", "working")
	a.appendAssistantFor(c, "as:u1:0", "working on it")
	a.appendToolFor(c, "toolu_1", "Edit", json.RawMessage(`{"file_path":"/tmp/x.go","old_string":"a","new_string":"b"}`))
	a.finishToolFor(c, "toolu_1", json.RawMessage(`"ok"`), false)
	a.appendNoticeFor(c, "warning", true)
	a.appendUserFor(c, "look", []ChatImage{{
		Name: "shot.png", MediaType: "image/png", Data: []byte("png-bytes"),
	}})

	live := append([]ChatItem(nil), c.items...)
	if len(live) != 5 {
		t.Fatalf("live rows = %d, want 5", len(live))
	}
	for i, item := range live {
		if item.DocID == "" {
			t.Fatalf("live row %d (%s) has no DocID", i, item.ID)
		}
		if !isLowerHex(item.DocID, 16) {
			t.Fatalf("live row %d DocID = %q, want 16 lowercase hex", i, item.DocID)
		}
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	loaded := loadChatDocItems(t, reopened, c.meta.ID)
	if len(loaded) != len(live) {
		t.Fatalf("loaded rows = %d, want %d: %+v", len(loaded), len(live), loaded)
	}

	wantKinds := []ChatKind{ChatUser, ChatAssistant, ChatTool, ChatNotice, ChatUser}
	wantTexts := []string{"hello", "working on it", "", "warning", "look"}
	for i := range loaded {
		if loaded[i].Kind != wantKinds[i] {
			t.Errorf("row %d kind = %q, want %q", i, loaded[i].Kind, wantKinds[i])
		}
		if loaded[i].Text != wantTexts[i] {
			t.Errorf("row %d text = %q, want %q", i, loaded[i].Text, wantTexts[i])
		}
		if loaded[i].DocID != live[i].DocID {
			t.Errorf("row %d DocID = %q, want %q", i, loaded[i].DocID, live[i].DocID)
		}
		if loaded[i].ID != docRowPrefix+live[i].DocID {
			t.Errorf("row %d ID = %q, want %q", i, loaded[i].ID, docRowPrefix+live[i].DocID)
		}
		if got, want := loaded[i].Time.UnixMilli(), live[i].Time.UnixMilli(); got != want {
			t.Errorf("row %d time = %d, want %d", i, got, want)
		}
	}

	tool := loaded[2]
	if tool.ToolName != "Edit" || !tool.ToolDone || !tool.ToolOK || tool.ToolUnknown {
		t.Fatalf("tool row = %+v", tool)
	}
	if tool.ToolSummary != "ok" {
		t.Fatalf("tool summary = %q, want ok", tool.ToolSummary)
	}
	if tool.ToolDetail == "" {
		t.Fatal("tool detail was not restored")
	}
	if len(tool.ToolInput) == 0 {
		t.Fatal("tool input was not restored")
	}
	var input map[string]string
	if err := json.Unmarshal(tool.ToolInput, &input); err != nil || input["file_path"] != "/tmp/x.go" {
		t.Fatalf("tool input = %s (%v)", tool.ToolInput, err)
	}
	if len(tool.Files) != 1 || tool.Files[0].Path != "/tmp/x.go" || !tool.Files[0].Tool {
		t.Fatalf("tool files = %+v", tool.Files)
	}

	notice := loaded[3]
	if !notice.IsErr {
		t.Fatalf("notice error flag lost: %+v", notice)
	}

	image := loaded[4]
	if len(image.Images) != 1 {
		t.Fatalf("image refs = %+v", image.Images)
	}
	if !image.Images[0].Placeholder {
		t.Fatalf("loaded image is not a placeholder: %+v", image.Images[0])
	}
	if image.Images[0].Name != "shot.png" || image.Images[0].MediaType != "image/png" {
		t.Fatalf("image ref = %+v", image.Images[0])
	}
	if len(image.Images[0].Data) != 0 {
		t.Fatal("image bytes must not be stored in M2")
	}
}

func TestChatDocTextSuffixAndRewrite(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)

	a.appendAssistantFor(c, "as:u1:0", "Hello")
	a.appendAssistantFor(c, "as:u1:0", "Hello world")
	docID := c.items[0].DocID
	item := chatDocItemForTest(t, svc, c.meta.ID, docID)
	if len(item.Text) != 2 {
		t.Fatalf("chunks after suffix = %d, want 2: %+v", len(item.Text), item.Text)
	}
	if got := item.MaterializedText(); got != "Hello world" {
		t.Fatalf("materialized text = %q", got)
	}

	a.appendAssistantFor(c, "as:u1:0", "Completely different")
	item = chatDocItemForTest(t, svc, c.meta.ID, docID)
	if len(item.Text) != 2 {
		t.Fatalf("rewrite added chunks: %+v", item.Text)
	}
	if field, ok := item.Fields["text_override"]; !ok {
		t.Fatal("rewrite did not write text_override")
	} else if got := field.Value; got != "Completely different" {
		t.Fatalf("text_override = %v", got)
	}

	loaded := loadChatDocItems(t, svc, c.meta.ID)
	if len(loaded) != 1 {
		t.Fatalf("loaded rows = %d", len(loaded))
	}
	if loaded[0].Text != "Completely different" {
		t.Fatalf("loaded text = %q", loaded[0].Text)
	}
	if strings.Count(loaded[0].Text, "Completely different") != 1 {
		t.Fatalf("rewritten text duplicated: %q", loaded[0].Text)
	}
}

func TestChatDocPendingPermissionExpires(t *testing.T) {
	a, svc, c, dir := newChatDocsHarness(t)

	a.appendChatItem(c, ChatItem{
		ID: permissionCardID(c.generation, 7), Kind: ChatPermission,
		ToolName: "Bash", ToolDetail: "rm -rf /tmp/x",
		PermissionID: 7, PermissionState: permissionPending, PermissionNote: "needs approval",
	})
	a.appendChatItem(c, ChatItem{
		ID: permissionCardID(c.generation, 8), Kind: ChatPermission,
		ToolName: "Bash", ToolDetail: "ls",
		PermissionID: 8, PermissionState: permissionAllowed,
	})

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	loaded := loadChatDocItems(t, reopened, c.meta.ID)
	if len(loaded) != 2 {
		t.Fatalf("loaded rows = %d, want 2", len(loaded))
	}
	if loaded[0].PermissionState != permissionExpired {
		t.Fatalf("pending card after restart = %q, want %q", loaded[0].PermissionState, permissionExpired)
	}
	if loaded[0].PermissionID != 7 || loaded[0].PermissionNote != "needs approval" {
		t.Fatalf("pending card fields = %+v", loaded[0])
	}
	if loaded[1].PermissionState != permissionAllowed {
		t.Fatalf("settled card after restart = %q, want %q", loaded[1].PermissionState, permissionAllowed)
	}
}

func TestChatDocRunCardsNotPersisted(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)

	a.appendChatItem(c, ChatItem{ID: "run:abc", Kind: ChatRun, RunID: "abc"})
	if c.items[0].DocID != "" {
		t.Fatalf("run card gained a DocID: %q", c.items[0].DocID)
	}
	loaded := loadChatDocItems(t, svc, c.meta.ID)
	if len(loaded) != 0 {
		t.Fatalf("run card reached the chat document: %+v", loaded)
	}
}

func TestChatDocQuestionsAndFilesRoundTrip(t *testing.T) {
	a, svc, c, dir := newChatDocsHarness(t)

	questions := []ChatQuestion{{
		Header: "Pick", Question: "Which one?", MultiSelect: false,
		Options: []ChatQuestionOption{
			{Label: "A", Description: "first"},
			{Label: "B", Description: "second"},
		},
	}}
	cardID := permissionCardID(c.generation, 9)
	a.appendChatItem(c, ChatItem{
		ID: cardID, Kind: ChatPermission, ToolName: "AskUserQuestion",
		PermissionID: 9, PermissionState: permissionPending, Questions: questions,
	})
	a.setQuestionCardStateByID(c, cardID, permissionAllowed,
		map[string]string{"Which one?": "A"}, "")

	a.appendToolFor(c, "toolu_2", "Edit", json.RawMessage(`{"file_path":"/tmp/y.go"}`))
	a.finishToolFor(c, "toolu_2", json.RawMessage(`"ok"`), false)

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	loaded := loadChatDocItems(t, reopened, c.meta.ID)
	if len(loaded) != 2 {
		t.Fatalf("loaded rows = %d, want 2", len(loaded))
	}

	card := loaded[0]
	if !reflect.DeepEqual(card.Questions, questions) {
		t.Fatalf("questions = %+v, want %+v", card.Questions, questions)
	}
	if !reflect.DeepEqual(card.QuestionAnswers, map[string]string{"Which one?": "A"}) {
		t.Fatalf("answers = %+v", card.QuestionAnswers)
	}
	if card.PermissionState != permissionAllowed {
		t.Fatalf("card state = %q", card.PermissionState)
	}

	tool := loaded[1]
	if len(tool.Files) != 1 || tool.Files[0].Path != "/tmp/y.go" {
		t.Fatalf("tool files = %+v", tool.Files)
	}
}

func TestChatDocUndeliveredRoundTrip(t *testing.T) {
	a, svc, c, dir := newChatDocsHarness(t)

	id := a.appendUserFor(c, "send me", nil)
	a.markUndeliveredFor(c, id)

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	loaded := loadChatDocItems(t, reopened, c.meta.ID)
	if len(loaded) != 1 || !loaded[0].Undelivered {
		t.Fatalf("loaded undelivered row = %+v", loaded)
	}

	// Clearing the mark writes the same field back as false.
	next := New("")
	next.localDocs = reopened
	c2 := &chatState{meta: c.meta}
	c2.items = loaded
	next.chats = []*chatState{c2}
	next.activeChatID = c2.meta.ID
	next.markDeliveredFor(c2, loaded[0].ID)
	cleared := loadChatDocItems(t, reopened, c.meta.ID)
	if len(cleared) != 1 || cleared[0].Undelivered {
		t.Fatalf("loaded row after delivery = %+v", cleared)
	}
}

func TestChatDocReplayUsesDocument(t *testing.T) {
	a, _, c, _ := newChatDocsHarness(t)
	a.appendUserFor(c, "from doc", nil)
	a.appendAssistantFor(c, "as:u1:0", "doc reply")

	// A row that appeared after the document read started; the replay must
	// merge in front of it instead of replacing it.
	c.items = []ChatItem{{ID: "msg:live", Kind: ChatUser, Text: "live"}}

	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }

	a.replayChatDocHistory(c)
	waitChatDocPost(t, posted)
	if len(c.items) != 3 {
		t.Fatalf("replayed rows = %d, want 3: %+v", len(c.items), c.items)
	}
	if c.items[0].Text != "from doc" || c.items[1].Text != "doc reply" || c.items[2].Text != "live" {
		t.Fatalf("replayed order = %+v", c.items)
	}
	if !strings.HasPrefix(c.items[0].ID, docRowPrefix) {
		t.Fatalf("replayed row id = %q", c.items[0].ID)
	}

	// A second selection must not duplicate the document rows.
	a.replayChatDocHistory(c)
	waitChatDocPost(t, posted)
	if len(c.items) != 3 {
		t.Fatalf("second replay duplicated rows: %+v", c.items)
	}
}
