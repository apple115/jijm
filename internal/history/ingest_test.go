package history

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// testTime is a fixed clock so the tests never depend on wall time and never
// need to sleep.
var testTime = time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)

func testClock(minutes int) string {
	return testTime.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339)
}

// newIndex opens a fresh index under t.TempDir and closes it at test end.
func newIndex(t *testing.T) *Index {
	t.Helper()
	ix, err := Open(filepath.Join(t.TempDir(), "memory", "projects", "p1", "history", "index.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := ix.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return ix
}

// writeFile writes lines as a JSONL file and returns its path.
func writeFile(t *testing.T, name string, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	body := ""
	if len(lines) > 0 {
		body = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// marshal encodes a fixture line, failing the test on impossible values.
func marshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return string(b)
}

type fixtureMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type fixtureLine struct {
	Type      string          `json:"type"`
	UUID      string          `json:"uuid"`
	Timestamp string          `json:"timestamp"`
	Message   *fixtureMessage `json:"message"`
}

type fixtureBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Name      string `json:"name,omitempty"`
	Input     any    `json:"input,omitempty"`
	ID        string `json:"id,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   any    `json:"content,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

// userText is a plain user message line.
func userText(t *testing.T, uuid, at, text string) string {
	t.Helper()
	return marshal(t, fixtureLine{
		Type:      "user",
		UUID:      uuid,
		Timestamp: at,
		Message:   &fixtureMessage{Role: "user", Content: text},
	})
}

// assistantText is an assistant message line with one text block.
func assistantText(t *testing.T, uuid, at, text string) string {
	t.Helper()
	return assistantLine(t, uuid, at, fixtureBlock{Type: "text", Text: text})
}

// assistantLine is an assistant message line with the given blocks.
func assistantLine(t *testing.T, uuid, at string, blocks ...fixtureBlock) string {
	t.Helper()
	return marshal(t, fixtureLine{
		Type:      "assistant",
		UUID:      uuid,
		Timestamp: at,
		Message:   &fixtureMessage{Role: "assistant", Content: blocks},
	})
}

// toolResult is a user line carrying one tool_result block.
func toolResult(t *testing.T, uuid, at, toolUseID, output string) string {
	t.Helper()
	return marshal(t, fixtureLine{
		Type:      "user",
		UUID:      uuid,
		Timestamp: at,
		Message: &fixtureMessage{Role: "user", Content: []fixtureBlock{{
			Type:      "tool_result",
			ToolUseID: toolUseID,
			Content:   output,
		}}},
	})
}

// search runs a query and fails the test on error.
func search(t *testing.T, ix *Index, q Query) []Hit {
	t.Helper()
	hits, err := ix.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("Search(%q): %v", q.Terms, err)
	}
	return hits
}

// countEntries returns the number of rows in both index tables, so a test can
// catch orphaned FTS rows as well as missing entries.
func countEntries(t *testing.T, ix *Index) (entries, indexed int) {
	t.Helper()
	if err := ix.db.QueryRow(`SELECT count(*) FROM entries`).Scan(&entries); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if err := ix.db.QueryRow(`SELECT count(*) FROM entries_fts`).Scan(&indexed); err != nil {
		t.Fatalf("count fts: %v", err)
	}
	return entries, indexed
}

func TestOpenCreatesPrivateIndex(t *testing.T) {
	ix := newIndex(t)
	info, err := os.Stat(ix.Path())
	if err != nil {
		t.Fatalf("stat index: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("index mode = %o, want 600", mode)
	}
	if !filepath.IsAbs(ix.Path()) {
		t.Fatalf("index path %q is not absolute", ix.Path())
	}
}

func TestOpenTightensExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history", "index.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("create wide index file: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod wide: %v", err)
	}
	ix, err := Open(path)
	if err != nil {
		t.Fatalf("Open existing file: %v", err)
	}
	defer ix.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("existing index mode = %o, want 600", mode)
	}
}

func TestIngestIdempotent(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	path := writeFile(t, "chat-a.jsonl",
		userText(t, "u1", testClock(0), "let us plan the release"),
		assistantText(t, "a1", testClock(1), "the release needs a checklist"),
		assistantLine(t, "a2", testClock(2), fixtureBlock{
			Type: "text", Text: "running the tests",
		}, fixtureBlock{
			Type: "tool_use", ID: "tool-1", Name: "Bash",
			Input: map[string]any{"command": "go test ./..."},
		}),
	)

	first, err := ix.IngestChat(ctx, "chat-a", path)
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if first.Entries != 3 || first.Added != 3 || first.Updated != 0 || first.Removed != 0 {
		t.Fatalf("first ingest = %+v, want 3 added", first)
	}
	transcriptBefore, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	entries, indexed := countEntries(t, ix)
	if entries != 3 || indexed != 3 {
		t.Fatalf("after first ingest entries=%d indexed=%d, want 3/3", entries, indexed)
	}

	for i := 0; i < 2; i++ {
		again, err := ix.IngestChat(ctx, "chat-a", path)
		if err != nil {
			t.Fatalf("re-ingest %d: %v", i, err)
		}
		if again.Added != 0 || again.Updated != 0 || again.Removed != 0 || again.Unchanged != 3 {
			t.Fatalf("re-ingest %d = %+v, want 3 unchanged", i, again)
		}
		entries, indexed = countEntries(t, ix)
		if entries != 3 || indexed != 3 {
			t.Fatalf("after re-ingest %d entries=%d indexed=%d, want 3/3", i, entries, indexed)
		}
	}

	if hits := search(t, ix, Query{Terms: "checklist"}); len(hits) != 1 {
		t.Fatalf("checklist hits = %d, want 1", len(hits))
	}

	// The transcript is truth and must never be rewritten by indexing.
	transcriptAfter, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read transcript after ingest: %v", err)
	}
	if string(transcriptAfter) != string(transcriptBefore) {
		t.Fatal("ingest modified the transcript")
	}
}

func TestIncrementalIngestAppendsAndRemoves(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	first := userText(t, "u1", testClock(0), "the first decision")
	path := writeFile(t, "chat-inc.jsonl", first)

	if _, err := ix.IngestChat(ctx, "chat-inc", path); err != nil {
		t.Fatalf("ingest one line: %v", err)
	}
	// Append a later message, as Claude Code does while a chat runs.
	appendLine(t, path, assistantText(t, "a1", testClock(1), "the second answer"))
	stats, err := ix.IngestChat(ctx, "chat-inc", path)
	if err != nil {
		t.Fatalf("incremental ingest: %v", err)
	}
	if stats.Added != 1 || stats.Unchanged != 1 || stats.Removed != 0 {
		t.Fatalf("incremental stats = %+v, want 1 added and 1 unchanged", stats)
	}
	if hits := search(t, ix, Query{Terms: "answer"}); len(hits) != 1 {
		t.Fatalf("answer hits = %d, want 1", len(hits))
	}

	// Rewriting the transcript shorter must drop what is no longer there.
	if err := os.WriteFile(path, []byte(first+"\n"), 0o600); err != nil {
		t.Fatalf("rewrite transcript: %v", err)
	}
	stats, err = ix.IngestChat(ctx, "chat-inc", path)
	if err != nil {
		t.Fatalf("shrinking ingest: %v", err)
	}
	if stats.Removed != 1 || stats.Unchanged != 1 {
		t.Fatalf("shrinking stats = %+v, want 1 removed and 1 unchanged", stats)
	}
	entries, indexed := countEntries(t, ix)
	if entries != 1 || indexed != 1 {
		t.Fatalf("after shrink entries=%d indexed=%d, want 1/1", entries, indexed)
	}
	if hits := search(t, ix, Query{Terms: "answer"}); len(hits) != 0 {
		t.Fatalf("answer hits after shrink = %d, want 0", len(hits))
	}
}

// appendLine adds one line to an existing fixture file.
func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open transcript for append: %v", err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		f.Close()
		t.Fatalf("append transcript: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close transcript: %v", err)
	}
}

func TestToolProjectionAndTruncation(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	head := "headmark"
	tail := "tailmark"
	output := head + " " + strings.Repeat("y", 5000) + " " + tail
	path := writeFile(t, "chat-tools.jsonl",
		assistantLine(t, "a1", testClock(0),
			fixtureBlock{Type: "text", Text: "deploying now"},
			fixtureBlock{Type: "tool_use", ID: "t1", Name: "Bash",
				Input: map[string]any{"command": "deploy --prod"}},
		),
		toolResult(t, "r1", testClock(1), "t1", output),
	)
	if _, err := ix.IngestChat(ctx, "chat-tools", path); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	// Tool call name and input are indexed.
	if hits := search(t, ix, Query{Terms: "deploy"}); len(hits) != 1 {
		t.Fatalf("deploy hits = %d, want 1", len(hits))
	}
	if hits := search(t, ix, Query{Terms: "bash"}); len(hits) != 1 {
		t.Fatalf("bash hits = %d, want 1", len(hits))
	}
	// The beginning of the tool output is indexed, its tail is not.
	if hits := search(t, ix, Query{Terms: head}); len(hits) != 1 {
		t.Fatalf("head hits = %d, want 1", len(hits))
	}
	if hits := search(t, ix, Query{Terms: tail}); len(hits) != 0 {
		t.Fatalf("tail hits = %d, want 0 (output is truncated)", len(hits))
	}

	var stored string
	if err := ix.db.QueryRow(`SELECT output FROM entries WHERE entry_id = 'r1'`).Scan(&stored); err != nil {
		t.Fatalf("read stored output: %v", err)
	}
	if !strings.HasPrefix(stored, head) {
		t.Fatalf("stored output does not start with %q", head)
	}
	if strings.Contains(stored, tail) {
		t.Fatalf("stored output kept the tail beyond the 2 KiB limit")
	}
	if len(stored) > maxToolOutputBytes+len("…") {
		t.Fatalf("stored output is %d bytes, want at most %d", len(stored), maxToolOutputBytes+len("…"))
	}
	if !strings.HasSuffix(stored, "…") {
		t.Fatalf("truncated output does not end with an ellipsis: %q", stored[len(stored)-10:])
	}
}

func TestBrokenAndTruncatedInput(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	// One good line, garbage, a line cut in half, then another good line. The
	// parser skips what it cannot read and keeps the rest.
	body := strings.Join([]string{
		userText(t, "u1", testClock(0), "survives the garbage"),
		"this is not json",
		`{"type":"user","uuid":"u2","timestamp":"` + testClock(1) + `","message":{"role":"user","content":"cut off here`,
		assistantText(t, "a2", testClock(2), "also survives"),
	}, "\n") + "\n"
	path := filepath.Join(t.TempDir(), "broken.jsonl")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write broken transcript: %v", err)
	}
	stats, err := ix.IngestChat(ctx, "chat-broken", path)
	if err != nil {
		t.Fatalf("ingest broken transcript: %v", err)
	}
	if stats.Added != 2 {
		t.Fatalf("broken transcript added %d entries, want 2", stats.Added)
	}
	if hits := search(t, ix, Query{Terms: "survives"}); len(hits) != 2 {
		t.Fatalf("survives hits = %d, want 2", len(hits))
	}

	// A file truncated in the middle of its last line keeps the complete
	// lines before it.
	truncated := writeFile(t, "truncated.jsonl",
		userText(t, "u3", testClock(3), "last complete line"),
	)
	f, err := os.OpenFile(truncated, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open truncated: %v", err)
	}
	if _, err := f.WriteString(`{"type":"user","uuid":"u4","message":{"role":"user","content":"half`); err != nil {
		t.Fatalf("append partial line: %v", err)
	}
	f.Close()
	stats, err = ix.IngestChat(ctx, "chat-truncated", truncated)
	if err != nil {
		t.Fatalf("ingest truncated transcript: %v", err)
	}
	if stats.Added != 1 {
		t.Fatalf("truncated transcript added %d entries, want 1", stats.Added)
	}

	// An empty transcript is valid and indexes nothing.
	empty := writeFile(t, "empty.jsonl")
	stats, err = ix.IngestChat(ctx, "chat-empty", empty)
	if err != nil {
		t.Fatalf("ingest empty transcript: %v", err)
	}
	if stats.Added != 0 || stats.Entries != 0 {
		t.Fatalf("empty transcript stats = %+v, want nothing", stats)
	}

	// A missing transcript is reported, and a rebuild skips it instead of
	// failing the whole project.
	missing := filepath.Join(t.TempDir(), "nope.jsonl")
	if _, err := ix.IngestChat(ctx, "chat-missing", missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing transcript error = %v, want os.ErrNotExist", err)
	}
	rebuild, err := ix.Rebuild(ctx, []Source{
		{ChatID: "chat-broken", Path: path},
		{ChatID: "chat-missing", Path: missing},
	})
	if err != nil {
		t.Fatalf("rebuild with missing source: %v", err)
	}
	if rebuild.Missing != 1 || rebuild.Failed != 0 || rebuild.Added != 2 {
		t.Fatalf("rebuild stats = %+v, want 1 missing and 2 added", rebuild)
	}
}

func TestRebuildEquality(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	sources := []Source{
		{ChatID: "chat-a", Path: writeFile(t, "a.jsonl",
			userText(t, "u1", testClock(0), "shared topic alpha"),
			assistantText(t, "a1", testClock(1), "shared topic beta"),
		)},
		{ChatID: "chat-b", Path: writeFile(t, "b.jsonl",
			userText(t, "u2", testClock(2), "shared topic gamma"),
			toolResult(t, "r2", testClock(3), "t2", "shared topic delta"),
		)},
	}
	for _, src := range sources {
		if _, err := ix.IngestChat(ctx, src.ChatID, src.Path); err != nil {
			t.Fatalf("ingest %s: %v", src.ChatID, err)
		}
	}
	q := Query{Terms: "shared topic"}
	before := search(t, ix, q)
	if len(before) != 4 {
		t.Fatalf("before rebuild hits = %d, want 4", len(before))
	}
	beforeEntries, beforeIndexed := countEntries(t, ix)

	// The index is derived: deleting the database and rebuilding from the
	// transcripts must give exactly the same hits.
	path := ix.Path()
	if err := ix.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove index: %v", err)
	}
	fresh, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { fresh.Close() })

	stats, err := fresh.Rebuild(ctx, sources)
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if stats.Chats != 2 || stats.Failed != 0 || stats.Missing != 0 || stats.Added != 4 {
		t.Fatalf("rebuild stats = %+v, want 2 chats and 4 added", stats)
	}
	after := search(t, fresh, q)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("rebuild changed hits:\nbefore: %+v\nafter:  %+v", before, after)
	}
	afterEntries, afterIndexed := countEntries(t, fresh)
	if beforeEntries != afterEntries || beforeIndexed != afterIndexed {
		t.Fatalf("rebuild counts = %d/%d, want %d/%d", afterEntries, afterIndexed, beforeEntries, beforeIndexed)
	}
}

func TestIngestReaderAndEmptyChatID(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	stream := strings.Join([]string{
		userText(t, "u1", testClock(0), "streamed message"),
	}, "\n") + "\n"
	stats, err := ix.Ingest(ctx, "chat-stream", strings.NewReader(stream))
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if stats.Added != 1 {
		t.Fatalf("streamed ingest = %+v, want 1 added", stats)
	}
	if _, err := ix.Ingest(ctx, "", strings.NewReader(stream)); !errors.Is(err, ErrEmptyChatID) {
		t.Fatalf("empty chat id error = %v, want ErrEmptyChatID", err)
	}

	if err := ix.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := ix.Search(ctx, Query{Terms: "streamed"}); err == nil {
		t.Fatal("Search after Close did not fail")
	}
}
