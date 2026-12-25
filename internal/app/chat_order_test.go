package app

import (
	"strings"
	"testing"
	"time"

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
