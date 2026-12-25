package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/diag"
)

func TestRotatingLogWriterRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat-pagination.log.jsonl")
	w := &rotatingLogWriter{path: path, maxSize: 32}

	if _, err := w.Write([]byte("12345678901234567890\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("abcdefghijklmnopqrst\n")); err != nil {
		t.Fatal(err)
	}
	bak, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatalf("expected backup log after rotate: %v", err)
	}
	if string(bak) != "12345678901234567890\n" {
		t.Fatalf("backup = %q", string(bak))
	}
	cur, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(cur) != "abcdefghijklmnopqrst\n" {
		t.Fatalf("current = %q", string(cur))
	}
}

func TestChatDiagLogsShrinkAndMismatch(t *testing.T) {
	var buf bytes.Buffer
	chatDiagMu.Lock()
	prevLogger, prevPath := chatDiagLogger, chatDiagPath
	chatDiagLogger = diag.NewLogger(&buf)
	chatDiagPath = ""
	chatDiagMu.Unlock()
	t.Cleanup(func() {
		chatDiagMu.Lock()
		chatDiagLogger, chatDiagPath = prevLogger, prevPath
		chatDiagMu.Unlock()
	})

	a := &App{
		activeChatID: "c1",
	}
	c := &chatState{
		meta:             Chat{ID: "c1"},
		items:            make([]ChatItem, 64),
		docTotal:         144,
		docLoadedStart:   0,
		docHasMoreBefore: false,
	}
	c.items[0] = ChatItem{ID: "doc:a", DocID: "a"}
	c.items[63] = ChatItem{ID: "doc:b", DocID: "b"}
	if !chatDiagDocMismatch(c) {
		t.Fatal("expected mismatch when !hasMore and len(items) < docTotal")
	}

	a.chats = []*chatState{c}
	a.evictChatItems(c)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 log line, got %d: %s", len(lines), buf.String())
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["msg"] != "chat.evict_active" || rec["level"] != "warn" || rec["chat_id"] != "c1" {
		t.Fatalf("unexpected log record: %#v", rec)
	}
}
