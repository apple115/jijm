package localstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func benchmarkChatItems(n int) []core.ChatItem {
	input := json.RawMessage(`{"command":"` + strings.Repeat("x", 512) + `"}`)
	items := make([]core.ChatItem, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("doc:i%d", i)
		docID := fmt.Sprintf("i%d", i)
		timeMS := int64(1700000000000 + i)
		switch i % 4 {
		case 0:
			items = append(items, core.ChatItem{
				ID: id, DocID: docID, Kind: core.ChatUser,
				Text: strings.Repeat("question ", 40), Time: time.UnixMilli(timeMS),
			})
		case 1:
			items = append(items, core.ChatItem{
				ID: id, DocID: docID, Kind: core.ChatAssistant,
				Text: strings.Repeat("answer ", 80), ReplyTo: fmt.Sprintf("i%d", i-1),
				Time: time.UnixMilli(timeMS), Subagent: i%16 == 1,
			})
		case 2:
			items = append(items, core.ChatItem{
				ID: id, DocID: docID, Kind: core.ChatTool,
				ToolName: "Bash", ToolDetail: "go test ./...",
				ToolSummary: strings.Repeat("out ", 64), ToolInput: input,
				ToolDone: true, ToolOK: true, Time: time.UnixMilli(timeMS),
				ToolEnd: time.UnixMilli(timeMS + 250), ReplyTo: fmt.Sprintf("i%d", i),
			})
		default:
			items = append(items, core.ChatItem{
				ID: id, DocID: docID, Kind: core.ChatNotice,
				Text: strings.Repeat("notice ", 20), IsErr: i%8 == 3,
				Time: time.UnixMilli(timeMS),
			})
		}
	}
	return items
}

func BenchmarkChatItemCacheColdRead(b *testing.B) {
	dir := b.TempDir()
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	chatID := "bench"
	items := benchmarkChatItems(400)
	vv := doc.VV{"dev": 1}
	if err := idx.StoreChatItems(chatID, items, vv); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, ok := idx.LoadChatItems(chatID, vv)
		if !ok || len(got) != len(items) {
			b.Fatalf("LoadChatItems ok=%v len=%d want %d", ok, len(got), len(items))
		}
	}
}

func TestChatItemCacheMatchesDocumentPath(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	chatID := "rich1"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "rich", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}

	userID, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser,
		Text: "first question\nwith unicode 你好 and a tab\there",
		Time: time.UnixMilli(1700000000123),
		Images: []core.ChatImage{{
			Name: "shot.png", MediaType: "image/png", Data: []byte("png-bytes"),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assistantID, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatAssistant, Text: "first answer", ReplyTo: userID,
		Time: time.UnixMilli(1700000000200), Subagent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	toolID, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatTool, ToolName: "Bash", ToolDetail: "go test ./...",
		ToolSummary: "ok jijm", ToolInput: json.RawMessage(`{"command":"go test ./...","timeout":120}`),
		ToolDone: true, ToolOK: true, Time: time.UnixMilli(1700000000300),
		ToolEnd: time.UnixMilli(1700000000450), ReplyTo: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetChatItemExec(chatID, userID, "error", "host1", 2, "sidecar exited"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatPermission, ToolName: "Bash", ToolDetail: "rm -rf build",
		PermissionID: 7, Time: time.UnixMilli(1700000000500),
	}); err != nil {
		t.Fatal(err)
	}
	questions := []core.ChatQuestion{{
		Header: "Action", Question: "Which option?", MultiSelect: true,
		Options: []core.ChatQuestionOption{
			{Label: "A", Description: "first"},
			{Label: "B"},
		},
	}}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatPermission, ToolName: "AskUserQuestion", ToolDetail: "choose",
		PermissionID: 8, PermissionState: "allowed", PermissionNote: "user allowed",
		PermissionError: "none", Questions: questions,
		QuestionAnswers: map[string]string{"Which option?": "A"},
		Time:            time.UnixMilli(1700000000600),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatNotice, Text: "build failed", IsErr: true, Action: "open-log",
		Time: time.UnixMilli(1700000000700),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "this one never left", Undelivered: true,
		Time: time.UnixMilli(1700000000800),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatTool, ToolName: "Read", ToolInput: json.RawMessage("null"),
		ToolUnknown: true, Time: time.UnixMilli(1700000000900),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetChatItemFields(chatID, assistantID, map[string]any{
		"files": ChatFilesFieldValue(nil),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetChatItemFields(chatID, toolID, map[string]any{
		"files": ChatFilesFieldValue([]core.ChatFileRef{{
			Path: "internal/app.go", Dir: false, Line: 42, Tool: true,
			Counted: true, Added: 3, Deleted: 1, Patch: "@@ -1 +1 @@", Truncated: true,
			BeforeSnapshot: "before-hash", AfterSnapshot: "after-hash",
			BeforeText: "before text", AfterText: "after text", Confidence: "scoped",
		}}),
		"tool_summary": "updated summary",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	fromDoc, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatal(err)
	}
	svc.flushChatItemCache()

	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	fromCache, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	loaded := svc.chats[chatID] != nil
	svc.mu.Unlock()
	if loaded {
		t.Fatal("the second load materialized the chat instead of using the cache")
	}
	if !svc.index.HasChatItems(chatID) {
		t.Fatal("the cache rows are missing")
	}
	foundSnapshot := false
	for _, it := range fromDoc {
		if len(it.Files) == 1 && it.Files[0].BeforeSnapshot == "before-hash" &&
			it.Files[0].AfterSnapshot == "after-hash" && it.Files[0].BeforeText == "before text" &&
			it.Files[0].AfterText == "after text" && it.Files[0].Confidence == "scoped" {
			foundSnapshot = true
		}
	}
	if !foundSnapshot {
		t.Fatal("snapshot fields did not round-trip through the document")
	}
	if !reflect.DeepEqual(fromDoc, fromCache) {
		for i := range fromDoc {
			if i >= len(fromCache) {
				t.Fatalf("cached load is shorter: doc=%d cache=%d", len(fromDoc), len(fromCache))
			}
			if !reflect.DeepEqual(fromDoc[i], fromCache[i]) {
				t.Fatalf("item %d differs:\ndoc:   %#v\ncache: %#v", i, fromDoc[i], fromCache[i])
			}
		}
		t.Fatalf("cached load differs: doc=%d cache=%d", len(fromDoc), len(fromCache))
	}
}

func TestChatItemCacheRoundTripsIndexOnlyFields(t *testing.T) {
	dir := t.TempDir()
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	vv := doc.VV{"dev": 1}
	items := []core.ChatItem{{
		ID: "doc:x1", DocID: "x1", Kind: core.ChatUser, Text: "text",
		RunID: "run-1", Time: time.UnixMilli(1700000000000),
		FileOrigin: core.ChatFileOrigin{
			ChatID: "c1", ProjectID: "p1",
			Target: core.FilesTarget{Key: "k", On: "host", Root: "/work"},
			Err:    "unresolved",
		},
	}}
	if err := idx.StoreChatItems("c1", items, vv); err != nil {
		t.Fatal(err)
	}
	got, ok := idx.LoadChatItems("c1", vv)
	if !ok || len(got) != 1 {
		t.Fatalf("LoadChatItems ok=%v len=%d", ok, len(got))
	}
	if !reflect.DeepEqual(items, got) {
		t.Fatalf("round trip:\nwant %#v\ngot  %#v", items[0], got[0])
	}
}

func TestChatItemCacheMigratesOldJSONRows(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, chatIndexDBFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE chat_items (chat_id TEXT NOT NULL, position INTEGER NOT NULL, item_json TEXT NOT NULL, PRIMARY KEY (chat_id, position))`,
		`CREATE TABLE chat_item_meta (chat_id TEXT PRIMARY KEY, vv TEXT NOT NULL)`,
		`CREATE VIRTUAL TABLE chat_fts USING fts5(chat_id UNINDEXED, item_id UNINDEXED, text, role UNINDEXED, time_ms UNINDEXED, tokenize='trigram')`,
		`INSERT INTO chat_items (chat_id, position, item_json) VALUES ('c1', 0, '{"ID":"doc:i1","Text":"old"}')`,
		`INSERT INTO chat_item_meta (chat_id, vv) VALUES ('c1', '{"dev":1}')`,
		`INSERT INTO chat_fts (chat_id, item_id, text, role, time_ms) VALUES ('c1', 'doc:i1', 'old', 'user', 0)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	if idx.HasChatItems("c1") {
		t.Fatal("the old JSON row cache survived the migration")
	}
	vv := doc.VV{"dev": 1}
	if _, ok := idx.LoadChatItems("c1", vv); ok {
		t.Fatal("the old JSON row cache was served after the migration")
	}
	if _, ok, _ := idx.SearchChatItems("old", 10); ok {
		t.Fatal("the old FTS rows survived the migration")
	}
	items := []core.ChatItem{{ID: "doc:i2", Kind: core.ChatUser, Text: "new"}}
	if err := idx.StoreChatItems("c1", items, vv); err != nil {
		t.Fatal(err)
	}
	got, ok := idx.LoadChatItems("c1", vv)
	if !ok || len(got) != 1 || got[0].Text != "new" {
		t.Fatalf("LoadChatItems after migration = %+v, ok=%v", got, ok)
	}
}
