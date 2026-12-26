package app

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

func TestRemoteChatApplyDataPreservesHostTurnOrder(t *testing.T) {
	a := New("")
	const chatID = "chat-order-1"
	c := &chatState{meta: Chat{ID: chatID, Title: "order"}}
	c.items = []ChatItem{
		{ID: "msg:1", DocID: "1111111111111111", Kind: ChatUser, Text: "first", Time: time.Unix(1000, 0)},
		{ID: "msg:2", DocID: "2222222222222222", Kind: ChatUser, Text: "second", Time: time.Unix(2000, 0)},
	}
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	link := &remoteChatLink{
		app:    a,
		chatID: chatID,
		state:  remoteChatOnline,
	}

	link.applyChatData(chatID, 1, []remote.ChatItem{
		{ID: "1111111111111111", Kind: "user", Text: "first"},
		{ID: "aaaaaaaaaaaaaaaa", ReplyTo: "1111111111111111", Kind: "tool", ToolName: "Edit", ToolDone: true},
		{ID: "bbbbbbbbbbbbbbbb", ReplyTo: "1111111111111111", Kind: "assistant", Text: "done first"},
		{ID: "2222222222222222", Kind: "user", Text: "second"},
	}, false)

	want := []string{"1111111111111111", "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "2222222222222222"}
	if len(c.items) != len(want) {
		t.Fatalf("len(c.items) = %d, want %d: %+v", len(c.items), len(want), c.items)
	}
	for i, docID := range want {
		if c.items[i].DocID != docID {
			t.Fatalf("c.items[%d].DocID = %q, want %q", i, c.items[i].DocID, docID)
		}
	}
	if c.items[0].Time.Unix() != 1000 || c.items[3].Time.Unix() != 2000 {
		t.Fatalf("timestamps lost on merge: first=%v second=%v", c.items[0].Time, c.items[3].Time)
	}
}

func TestRemoteChatApplyDataKeepsOlderDocPrefixAndNewerLocalSuffix(t *testing.T) {
	a := New("")
	const chatID = "chat-order-2"
	c := &chatState{meta: Chat{ID: chatID, Title: "window"}}
	c.items = []ChatItem{
		{ID: docRowPrefix + "0000000000000001", DocID: "0000000000000001", Kind: ChatUser, Text: "9h ago", Time: time.Unix(100, 0)},
		{ID: remoteRowPrefix + "1111111111111111", DocID: "1111111111111111", Kind: ChatUser, Text: "1m ago", Time: time.Unix(200, 0)},
		{ID: "msg:local", Kind: ChatUser, Text: "local unsynced", Time: time.Unix(300, 0)},
	}
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	link := &remoteChatLink{
		app:    a,
		chatID: chatID,
		state:  remoteChatOnline,
	}

	link.applyChatData(chatID, 2, []remote.ChatItem{
		{ID: "1111111111111111", Kind: "user", Text: "1m ago"},
		{ID: "aaaaaaaaaaaaaaaa", ReplyTo: "1111111111111111", Kind: "assistant", Text: "reply 1m"},
		{ID: "2222222222222222", Kind: "user", Text: "now"},
	}, true)

	want := []string{"doc:0000000000000001", "remote:1111111111111111", "remote:aaaaaaaaaaaaaaaa", "remote:2222222222222222", "msg:local"}
	if len(c.items) != len(want) {
		t.Fatalf("len(c.items) = %d, want %d: %+v", len(c.items), len(want), c.items)
	}
	for i, id := range want {
		if c.items[i].ID != id {
			t.Fatalf("c.items[%d].ID = %q, want %q", i, c.items[i].ID, id)
		}
	}
}

func TestDocRefreshKeepsObservedFilesForLongToolDetail(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaa"
	observed := chatFileRef{
		Path: "internal/hostcore/agent_loops.go", Tool: true, Counted: true, Added: 3,
		Patch:          "--- a/internal/hostcore/agent_loops.go\n+++ b/internal/hostcore/agent_loops.go\n@@ -0,0 +1,3 @@\n+a\n",
		BeforeSnapshot: "missing", AfterSnapshot: "after-id", AfterText: "a\n", Confidence: "scoped",
	}
	fullDetail := "cd /repo && python3 - <<'PY'\n" + strings.Repeat("x", 400) + "\nPY"
	truncated := fullDetail[:180]
	if truncated == fullDetail {
		t.Fatal("test command must exceed the live projection detail limit")
	}
	docRows := []ChatItem{{
		ID: docRowPrefix + id, DocID: id, Kind: ChatTool, ToolName: "Bash",
		ToolDetail: fullDetail, ToolDone: true, ToolOK: true, Files: []chatFileRef{observed},
	}}
	live := []ChatItem{{
		ID: remoteRowPrefix + id, DocID: id, Kind: ChatTool, ToolName: "Bash",
		ToolDetail: truncated, ToolDone: true, ToolOK: true,
	}}
	merged := mergeDocRefreshRows(docRows, live)
	if len(merged) != 1 {
		t.Fatalf("merged rows = %+v", merged)
	}
	got := merged[0]
	if len(got.Files) != 1 || got.Files[0].Path != observed.Path || got.Files[0].BeforeSnapshot != "missing" ||
		got.Files[0].AfterSnapshot != "after-id" || got.Files[0].Patch == "" {
		t.Fatalf("long command lost observed files on doc refresh: %+v detail=%q", got.Files, got.ToolDetail)
	}
}

func TestMergeHistoryAndDocRefreshPreserveOrderAndFieldsByDocID(t *testing.T) {
	t9h := time.Unix(1000, 0)
	t1m := time.Unix(2000, 0)
	docRows := []ChatItem{
		{
			ID:     docRowPrefix + "1111111111111111",
			DocID:  "1111111111111111",
			Kind:   ChatUser,
			Text:   "with image",
			Time:   t9h,
			Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", BlobID: "blob-1", Placeholder: true}},
		},
		{
			ID:       docRowPrefix + "aaaaaaaaaaaaaaaa",
			DocID:    "aaaaaaaaaaaaaaaa",
			ReplyTo:  "1111111111111111",
			Kind:     ChatTool,
			ToolName: "Edit",
		},
		{
			ID:    docRowPrefix + "2222222222222222",
			DocID: "2222222222222222",
			Kind:  ChatUser,
			Text:  "latest",
			Time:  t1m,
		},
	}

	live := []ChatItem{
		{ID: remoteRowPrefix + "1111111111111111", DocID: "1111111111111111", Kind: ChatUser, Text: "with image", ExecState: "done"},
		{ID: remoteRowPrefix + "aaaaaaaaaaaaaaaa", DocID: "aaaaaaaaaaaaaaaa", ReplyTo: "1111111111111111", Kind: ChatTool, ToolName: "Edit", ToolDone: true},
		{ID: remoteRowPrefix + "2222222222222222", DocID: "2222222222222222", Kind: ChatUser, Text: "latest", ExecState: "running"},
	}

	merged := mergeHistoryRows(docRows, live)
	if len(merged) != 3 {
		t.Fatalf("mergeHistoryRows duplicated rows: len=%d, got=%+v", len(merged), merged)
	}
	if merged[0].Time != t9h || len(merged[0].Images) != 1 || merged[0].ExecState != "done" {
		t.Fatalf("merged[0] did not combine doc and live fields: %+v", merged[0])
	}

	liveWithUnsyncedReply := append(append([]ChatItem(nil), live...), ChatItem{
		ID:      remoteRowPrefix + "bbbbbbbbbbbbbbbb",
		DocID:   "bbbbbbbbbbbbbbbb",
		ReplyTo: "1111111111111111",
		Kind:    ChatAssistant,
		Text:    "unsynced reply to 1111",
	})
	refreshed := mergeDocRefreshRows(docRows, liveWithUnsyncedReply)
	wantDocIDs := []string{"1111111111111111", "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "2222222222222222"}
	if len(refreshed) != len(wantDocIDs) {
		t.Fatalf("len(refreshed) = %d, want %d", len(refreshed), len(wantDocIDs))
	}
	for i, docID := range wantDocIDs {
		if refreshed[i].DocID != docID {
			t.Fatalf("refreshed[%d].DocID = %q, want %q", i, refreshed[i].DocID, docID)
		}
	}
	if refreshed[0].Time != t9h || len(refreshed[0].Images) != 1 {
		t.Fatalf("refreshed[0] lost doc fields: %+v", refreshed[0])
	}
}

func TestDocRefreshKeepsObservedFileSnapshots(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaa"
	observed := chatFileRef{
		Path: "p.go", Tool: true, Counted: true, Added: 1, Deleted: 1,
		Patch:          "--- a/p.go\n+++ b/p.go\n@@ -1,1 +1,1 @@\n-a\n+b\n",
		BeforeSnapshot: "before-id", AfterSnapshot: "after-id",
		BeforeText: "a\n", AfterText: "b\n",
	}
	inputOnly := chatFileRef{Path: "/abs/p.go", Tool: true,
		Ops: []chatFileEdit{{Kind: "replace", OldText: "a\n", NewText: "b\n"}}}
	docRows := []ChatItem{{
		ID: docRowPrefix + id, DocID: id, Kind: ChatTool, ToolName: "Edit", ToolDetail: "p.go",
		Files: []chatFileRef{observed},
	}}
	live := []ChatItem{{
		ID: remoteRowPrefix + id, DocID: id, Kind: ChatTool, ToolName: "Edit", ToolDetail: "p.go",
		Files: []chatFileRef{inputOnly},
	}}
	merged := mergeDocRefreshRows(docRows, live)
	if len(merged) != 1 || len(merged[0].Files) != 1 {
		t.Fatalf("merged rows = %+v", merged)
	}
	if got := merged[0].Files[0]; got.BeforeSnapshot != "before-id" || got.AfterSnapshot != "after-id" || got.Patch == "" {
		t.Fatalf("refresh kept input-only files instead of observed: %+v", got)
	}
}

func TestRemoteChatDeltaResetPreservesTruncatedPrefixAndTimestamps(t *testing.T) {
	a := New("")
	const chatID = "chat-order-3"
	c := &chatState{meta: Chat{ID: chatID, Title: "reset-truncated"}}
	c.items = []ChatItem{
		{ID: docRowPrefix + "0000000000000001", DocID: "0000000000000001", Kind: ChatUser, Text: "older", Time: time.Unix(100, 0)},
		{ID: remoteRowPrefix + "1111111111111111", DocID: "1111111111111111", Kind: ChatUser, Text: "u1", Time: time.Unix(200, 0)},
		{ID: remoteRowPrefix + "2222222222222222", DocID: "2222222222222222", Kind: ChatUser, Text: "u2", Time: time.Unix(300, 0)},
	}
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	link := &remoteChatLink{app: a, chatID: chatID, state: remoteChatOnline, version: 1, hasVersion: true}

	link.applyChatDeltaData(chatID, 1, 2, []remote.ChatItem{
		{ID: "1111111111111111", Kind: "user", Text: "u1", CreatedMS: 200_000},
		{ID: "aaaaaaaaaaaaaaaa", ReplyTo: "1111111111111111", Kind: "assistant", Text: "reply u1", CreatedMS: 250_000},
		{ID: "2222222222222222", Kind: "user", Text: "u2", CreatedMS: 300_000},
	}, nil, true, true)

	want := []string{"0000000000000001", "1111111111111111", "aaaaaaaaaaaaaaaa", "2222222222222222"}
	if len(c.items) != len(want) {
		t.Fatalf("len(c.items) = %d, want %d: %+v", len(c.items), len(want), c.items)
	}
	for i, docID := range want {
		if c.items[i].DocID != docID {
			t.Fatalf("c.items[%d].DocID = %q, want %q", i, c.items[i].DocID, docID)
		}
	}
	if c.items[2].Time.UnixMilli() != 250_000 {
		t.Fatalf("c.items[2].Time = %v, want 250_000ms", c.items[2].Time)
	}
}

func TestApplyChatHistoryPageMergeOverLiveKeepsOlderRemotePrefixInOrder(t *testing.T) {
	a := New("")
	const chatID = "chat-merge-order"
	c := &chatState{meta: Chat{ID: chatID, SessionID: "s1", ProjectID: "p1"}}
	c.items = []ChatItem{
		{ID: remoteRowPrefix + "u0", DocID: "u0", Kind: ChatUser, Text: "prompt 0"},
		{ID: remoteRowPrefix + "t0", DocID: "t0", ReplyTo: "u0", Kind: ChatTool, ToolName: "Bash", ToolDone: true},
		{ID: remoteRowPrefix + "n0", DocID: "n0", Kind: ChatNotice, Text: "restarted"},
		{ID: remoteRowPrefix + "t1", DocID: "t1", ReplyTo: "u0", Kind: ChatTool, ToolName: "Read", ToolDone: true},
		{ID: remoteRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "prompt 1"},
		{ID: remoteRowPrefix + "a1", DocID: "a1", ReplyTo: "u1", Kind: ChatAssistant, Text: "reply 1"},
	}
	a.chats = []*chatState{c}
	a.activeChatID = chatID

	req := &historyItem{chatID: chatID, sessionID: "s1", projectID: "p1"}
	page := core.ChatItemsPage{
		Items: []ChatItem{
			{ID: docRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "prompt 1", Time: time.Unix(200, 0)},
			{ID: docRowPrefix + "a1", DocID: "a1", ReplyTo: "u1", Kind: ChatAssistant, Text: "reply 1", Time: time.Unix(210, 0)},
		},
		StartIndex:    4,
		Total:         6,
		HasMoreBefore: true,
	}
	a.applyChatHistoryPage(req, page, nil)

	want := []string{"u0", "t0", "n0", "t1", "u1", "a1"}
	if len(c.items) != len(want) {
		t.Fatalf("len(c.items) = %d, want %d: %+v", len(c.items), len(want), c.items)
	}
	for i, docID := range want {
		if c.items[i].DocID != docID {
			t.Fatalf("c.items[%d].DocID = %q, want %q (full order: %v)", i, c.items[i].DocID, docID, itemDocIDs(c.items))
		}
	}
	if c.items[4].Time.Unix() != 200 || c.items[5].Time.Unix() != 210 {
		t.Fatalf("doc timestamps lost: u1=%v a1=%v", c.items[4].Time, c.items[5].Time)
	}
	if !hasDocRows(c) {
		t.Fatal("expected canonical doc: rows after merge_over_live")
	}
	if c.items[4].ID != docRowPrefix+"u1" || c.items[5].ID != docRowPrefix+"a1" {
		t.Fatalf("expected canonical doc: IDs on merged tail, got %q %q", c.items[4].ID, c.items[5].ID)
	}
}

func TestMergeDocPageRefreshRowsRescuesInvertedOlderRemoteRows(t *testing.T) {
	// Simulates already-inverted live state [tail, older] where older remote rows
	// have earlier timestamps than docRows[0], including a zero-timestamp tool row
	// belonging to the rescued older user turn.
	live := []ChatItem{
		{ID: remoteRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "prompt 1", Time: time.Unix(200, 0)},
		{ID: remoteRowPrefix + "a1", DocID: "a1", ReplyTo: "u1", Kind: ChatAssistant, Text: "reply 1", Time: time.Unix(210, 0)},
		{ID: remoteRowPrefix + "u0", DocID: "u0", Kind: ChatUser, Text: "prompt 0", Time: time.Unix(100, 0)},
		{ID: remoteRowPrefix + "t0", DocID: "t0", ReplyTo: "u0", Kind: ChatTool, ToolName: "Read", ToolDone: true},
		{ID: remoteRowPrefix + "a0", DocID: "a0", ReplyTo: "u0", Kind: ChatAssistant, Text: "reply 0", Time: time.Unix(110, 0)},
	}
	docRows := []ChatItem{
		{ID: docRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "prompt 1", Time: time.Unix(200, 0)},
		{ID: docRowPrefix + "a1", DocID: "a1", ReplyTo: "u1", Kind: ChatAssistant, Text: "reply 1", Time: time.Unix(210, 0)},
	}
	merged, keptOlder := mergeDocPageRefreshRows(docRows, live)
	if keptOlder != 3 {
		t.Fatalf("keptOlder = %d, want 3", keptOlder)
	}
	want := []string{"u0", "t0", "a0", "u1", "a1"}
	if got := itemDocIDs(merged); len(got) != len(want) || got[0] != "u0" || got[1] != "t0" || got[2] != "a0" || got[3] != "u1" || got[4] != "a1" {
		t.Fatalf("merged order = %v, want %v", got, want)
	}
	if merged[3].ID != docRowPrefix+"u1" || merged[4].ID != docRowPrefix+"a1" {
		t.Fatalf("expected canonical doc: IDs on tail, got %q %q", merged[3].ID, merged[4].ID)
	}
}

func TestPrependOlderDocRowsUpgradesExistingRemoteRowsInPlace(t *testing.T) {
	observed := chatFileRef{Path: "a.go", Tool: true, BeforeSnapshot: "b", AfterSnapshot: "a", Patch: "--- a\n+++ b\n"}
	older := []ChatItem{
		{ID: docRowPrefix + "u0", DocID: "u0", Kind: ChatUser, Text: "prompt 0", Time: time.Unix(100, 0)},
		{ID: docRowPrefix + "t0", DocID: "t0", ReplyTo: "u0", Kind: ChatTool, ToolName: "Edit", Files: []chatFileRef{observed}, Time: time.Unix(105, 0)},
	}
	existing := []ChatItem{
		{ID: remoteRowPrefix + "t0", DocID: "t0", ReplyTo: "u0", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true},
		{ID: docRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "prompt 1", Time: time.Unix(200, 0)},
	}
	got := prependOlderDocRows(older, existing)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3: %v", len(got), itemDocIDs(got))
	}
	if got[0].ID != docRowPrefix+"u0" || got[1].ID != docRowPrefix+"t0" || got[2].ID != docRowPrefix+"u1" {
		t.Fatalf("IDs = %q %q %q", got[0].ID, got[1].ID, got[2].ID)
	}
	if !got[1].ToolDone || len(got[1].Files) != 1 || got[1].Files[0].AfterSnapshot != "a" || got[1].Time.Unix() != 105 {
		t.Fatalf("upgraded row lost live or doc fields: %+v", got[1])
	}
}

func TestMergeLiveRowPreservesCanonicalDocID(t *testing.T) {
	old := ChatItem{ID: docRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "hello", Time: time.Unix(100, 0)}
	next := ChatItem{ID: remoteRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "hello", ExecState: "done"}
	got := mergeLiveRow(old, next)
	if got.ID != docRowPrefix+"u1" || got.ExecState != "done" || got.Time.Unix() != 100 {
		t.Fatalf("mergeLiveRow flipped identity or lost fields: %+v", got)
	}
}

func TestMergeDocPageRefreshRowsKeepsOlderRemotePrefix(t *testing.T) {
	live := []ChatItem{
		{ID: remoteRowPrefix + "u0", DocID: "u0", Kind: ChatUser, Text: "prompt 0"},
		{ID: remoteRowPrefix + "a0", DocID: "a0", ReplyTo: "u0", Kind: ChatAssistant, Text: "reply 0"},
		{ID: remoteRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "prompt 1"},
		{ID: remoteRowPrefix + "a1", DocID: "a1", ReplyTo: "u1", Kind: ChatAssistant, Text: "reply 1"},
	}
	docRows := []ChatItem{
		{ID: docRowPrefix + "u1", DocID: "u1", Kind: ChatUser, Text: "prompt 1", Time: time.Unix(200, 0)},
		{ID: docRowPrefix + "a1", DocID: "a1", ReplyTo: "u1", Kind: ChatAssistant, Text: "reply 1", Time: time.Unix(210, 0)},
	}
	merged, keptOlder := mergeDocPageRefreshRows(docRows, live)
	if keptOlder != 2 {
		t.Fatalf("keptOlder = %d, want 2", keptOlder)
	}
	want := []string{"u0", "a0", "u1", "a1"}
	if len(merged) != len(want) {
		t.Fatalf("len(merged) = %d, want %d", len(merged), len(want))
	}
	for i, docID := range want {
		if merged[i].DocID != docID {
			t.Fatalf("merged[%d].DocID = %q, want %q", i, merged[i].DocID, docID)
		}
	}
}

func itemDocIDs(items []ChatItem) []string {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.DocID
	}
	return ids
}
