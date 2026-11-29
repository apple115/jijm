package transcript

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const sampleJSONL = `{"type":"user","uuid":"u1","timestamp":"2026-11-04T08:22:56.087Z","message":{"role":"user","content":"hello"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-11-04T08:22:57Z","message":{"role":"assistant","content":[{"type":"text","text":"running it"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","uuid":"r1","timestamp":"2026-11-04T08:22:58Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"file.txt","is_error":false}]}}
{"type":"user","uuid":"r2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":"line one"},{"type":"image"},{"type":"text","text":"line two"}],"is_error":true}]}}
{"type":"system","uuid":"s1","timestamp":"2026-11-04T08:23:00Z","subtype":"local_command","content":"command output"}
{"type":"assistant","uuid":"a2","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"done"}]}}
this is not json
{"type":"mode","mode":"default"}
{"type":"user","uuid":"u2","message":{"role":"user","content":null}}
`

func TestParseCompactSummaryLine(t *testing.T) {
	line := []byte(`{"type":"user","uuid":"c1","isCompactSummary":true,"timestamp":"2026-11-26T12:38:45.619Z","message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context.\n\nSummary:\n1. Primary Request and Intent"}}` + "\n")
	items := ParseLine(line)
	if len(items) != 1 {
		t.Fatalf("items %+v", items)
	}
	if !items[0].CompactSummary || items[0].Role != "user" ||
		!strings.HasPrefix(items[0].Text, "This session is being continued") {
		t.Fatalf("compact summary item %+v", items[0])
	}

	blocks := ParseLine([]byte(`{"type":"user","uuid":"c2","isCompactSummary":true,"message":{"role":"user","content":[{"type":"text","text":"Summary:\n1. Primary Request and Intent"}]}}`))
	if len(blocks) != 1 || !blocks[0].CompactSummary || blocks[0].Text != "Summary:\n1. Primary Request and Intent" {
		t.Fatalf("block compact summary %+v", blocks)
	}

	plain := ParseLine([]byte(`{"type":"user","uuid":"c3","message":{"role":"user","content":"hello"}}`))
	if len(plain) != 1 || plain[0].CompactSummary {
		t.Fatalf("plain user item %+v", plain)
	}
}

func TestParseSample(t *testing.T) {
	items, err := Parse(strings.NewReader(sampleJSONL))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(items) != 7 {
		t.Fatalf("got %d items, want 7: %+v", len(items), items)
	}

	wantUUIDs := []string{"u1", "a1", "a1", "r1", "r2", "s1", "a2"}
	for i, want := range wantUUIDs {
		if items[i].UUID != want {
			t.Errorf("item %d UUID = %q, want %q", i, items[i].UUID, want)
		}
	}

	u1 := items[0]
	if u1.Role != "user" || u1.Text != "hello" {
		t.Errorf("user item = %+v", u1)
	}
	wantTime := time.Date(2026, 11, 4, 8, 22, 56, 87_000_000, time.UTC)
	if !u1.Time.Equal(wantTime) {
		t.Errorf("user time = %v, want %v", u1.Time, wantTime)
	}

	text, call := items[1], items[2]
	if text.Role != "assistant" || text.Text != "running it" {
		t.Errorf("assistant text = %+v", text)
	}
	if call.ToolName != "Bash" || call.ToolInput != `{"command":"ls"}` || call.ToolID != "t1" {
		t.Errorf("tool_use = %+v", call)
	}
	if !call.Time.Equal(time.Date(2026, 11, 4, 8, 22, 57, 0, time.UTC)) {
		t.Errorf("tool_use time = %v", call.Time)
	}

	if r1 := items[3]; r1.ToolResult != "file.txt" || !r1.ToolOK || r1.ToolID != "t1" {
		t.Errorf("string tool_result = %+v", r1)
	}
	if r2 := items[4]; r2.ToolResult != "line one\nline two" || r2.ToolOK || r2.ToolID != "t2" {
		t.Errorf("array tool_result = %+v", r2)
	}
	if s1 := items[5]; s1.Role != "system" || s1.Text != "command output" {
		t.Errorf("system item = %+v", s1)
	}
	if a2 := items[6]; a2.Role != "assistant" || a2.Text != "done" {
		t.Errorf("thinking-only block should be ignored, got %+v", a2)
	}
}

// TestParseLine parses one JSONL line, with or without its trailing newline,
// and returns the same items Parse would produce for it. It is the helper the
// legacy migration uses to keep per-line offsets and hashes.
func TestParseLine(t *testing.T) {
	line := []byte(`{"type":"assistant","uuid":"a1","timestamp":"2026-11-04T08:22:57Z","message":{"role":"assistant","content":[{"type":"text","text":"running it"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}` + "\n")
	items := ParseLine(line)
	if len(items) != 2 {
		t.Fatalf("ParseLine returned %d items, want 2: %+v", len(items), items)
	}
	if items[0].Text != "running it" || items[1].ToolID != "t1" || items[1].ToolName != "Bash" {
		t.Fatalf("ParseLine items = %+v", items)
	}
	if items[0].UUID != "a1" || items[1].UUID != "a1" {
		t.Fatalf("ParseLine lost the line UUID: %+v", items)
	}

	whole, err := Parse(bytes.NewReader(line))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !reflect.DeepEqual(items, whole) {
		t.Fatalf("ParseLine = %+v, Parse = %+v", items, whole)
	}

	for _, bad := range [][]byte{nil, []byte("this is not json"), []byte("   \n")} {
		if got := ParseLine(bad); len(got) != 0 {
			t.Errorf("ParseLine(%q) = %+v, want no items", bad, got)
		}
	}

	sidechain := []byte(`{"type":"assistant","uuid":"s1","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"sub"}]}}`)
	if got := ParseLine(sidechain); len(got) != 0 {
		t.Errorf("ParseLine(sidechain) = %+v, want no items", got)
	}
}

func TestParseLineItemsSurviveInputReuse(t *testing.T) {
	line := []byte(`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"ready"},{"type":"tool_use","id":"t1","name":"Read","input":{"path":"notes.txt"}},{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"one line"}]}]}}`)
	items := ParseLine(line)
	clear(line)
	want := []Item{
		{UUID: "a1", Role: "assistant", Text: "ready"},
		{UUID: "a1", Role: "assistant", ToolID: "t1", ToolName: "Read", ToolInput: `{"path":"notes.txt"}`},
		{UUID: "a1", Role: "assistant", ToolID: "t1", ToolResult: "one line", ToolOK: true},
	}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("items after input reuse = %+v, want %+v", items, want)
	}
}

func BenchmarkParseImageHistory(b *testing.B) {
	line := `{"type":"user","uuid":"u1","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` +
		strings.Repeat("A", 48<<10) + `"}},{"type":"text","text":"what is this?"}]}}` + "\n"
	const lines = 12
	input := strings.Repeat(line, lines)
	b.ReportAllocs()
	b.SetBytes(int64(len(input)))
	for b.Loop() {
		items, err := Parse(strings.NewReader(input))
		if err != nil || len(items) != 2*lines || items[0].Images != 1 || items[1].Text != "what is this?" {
			b.Fatalf("Parse: got %d items, err %v", len(items), err)
		}
	}
}

func TestParseEmpty(t *testing.T) {
	items, err := Parse(strings.NewReader(""))
	if err != nil {
		t.Fatalf("Parse empty: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

// TestParseImageBlock keeps only the fact of the picture: its base64 payload
// is megabytes and the chat renders a placeholder.
func TestParseImageBlock(t *testing.T) {
	line := `{"type":"user","uuid":"u1","message":{"role":"user","content":[` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}},` +
		`{"type":"text","text":"what is this?"}]}}`
	items, err := Parse(strings.NewReader(line))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items: %+v", len(items), items)
	}
	if items[0].Role != "user" || items[0].Images != 1 || items[0].Text != "" {
		t.Errorf("image item = %+v", items[0])
	}
	if items[1].Text != "what is this?" || items[1].Images != 0 {
		t.Errorf("text item = %+v", items[1])
	}
}

// TestParseSkipsSidechain drops subagent turns: they belong to another
// conversation and would otherwise be spliced into the main chat.
func TestParseSkipsSidechain(t *testing.T) {
	body := `{"type":"user","uuid":"u1","message":{"role":"user","content":"main"}}
{"type":"assistant","uuid":"s1","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"subagent"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","uuid":"s2","isSidechain":true,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"sub output"}]}}
{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"main reply"}]}}
`
	items, err := Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2: %+v", len(items), items)
	}
	if items[0].UUID != "u1" || items[1].UUID != "a1" {
		t.Fatalf("sidechain rows leaked into replay: %+v", items)
	}
	for _, it := range items {
		if it.ToolName != "" || it.ToolResult != "" {
			t.Errorf("sidechain tool rows leaked: %+v", it)
		}
	}
}

func TestParseOnlyBadLines(t *testing.T) {
	items, err := Parse(strings.NewReader("not json\n{\"broken\":\n"))
	if err != nil {
		t.Fatalf("bad lines should be skipped, got %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

// longLine ensures the scanner accepts lines larger than its 64 KiB default.
func TestParseLongLine(t *testing.T) {
	const size = 128 << 10
	text := strings.Repeat("x", size)
	line, err := json.Marshal(map[string]any{
		"type":    "user",
		"uuid":    "big",
		"message": map[string]any{"role": "user", "content": text},
	})
	if err != nil {
		t.Fatal(err)
	}
	items, err := Parse(bytes.NewReader(line))
	if err != nil {
		t.Fatalf("Parse long line: %v", err)
	}
	if len(items) != 1 || items[0].Text != text {
		t.Fatalf("long line was not parsed intact (got %d items, %d bytes)", len(items), len(items[0].Text))
	}
}

// overlongLine returns one valid JSON line whose content exceeds maxLineBytes.
func overlongLine() string {
	return `{"type":"user","uuid":"huge","message":{"role":"user","content":"` +
		strings.Repeat("x", maxLineBytes+1) + `"}}`
}

func TestParseSkipsOverlongLineInMiddle(t *testing.T) {
	before := `{"type":"user","uuid":"before","message":{"role":"user","content":"first"}}`
	after := `{"type":"assistant","uuid":"after","message":{"role":"assistant","content":[{"type":"text","text":"second"}]}}`
	jsonl := before + "\n" + overlongLine() + "\n" + after + "\n"

	items, err := Parse(strings.NewReader(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2: %+v", len(items), items)
	}
	if items[0].UUID != "before" || items[0].Text != "first" {
		t.Errorf("first item = %+v", items[0])
	}
	if items[1].UUID != "after" || items[1].Text != "second" {
		t.Errorf("item after overlong line = %+v", items[1])
	}
}

func TestParseSkipsOverlongLineAtEOF(t *testing.T) {
	before := `{"type":"user","uuid":"before","message":{"role":"user","content":"first"}}`
	jsonl := before + "\n" + overlongLine() // no trailing newline

	items, err := Parse(strings.NewReader(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(items) != 1 || items[0].UUID != "before" {
		t.Fatalf("got %+v, want only the first item", items)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestParseIOError(t *testing.T) {
	items, err := Parse(errReader{})
	if err == nil {
		t.Fatal("Parse should return the reader error")
	}
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

func TestFindSession(t *testing.T) {
	dir := t.TempDir()
	const id = "abc-123"
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := FindSession(dir, id)
	if err != nil {
		t.Fatalf("FindSession: %v", err)
	}
	if got != path {
		t.Fatalf("FindSession = %q, want %q", got, path)
	}

	if got, err := FindSession(dir, id+".jsonl"); err != nil || got != path {
		t.Fatalf("FindSession with suffix = %q, %v; want %q, nil", got, err, path)
	}

	if _, err := FindSession(dir, "missing"); err == nil {
		t.Fatal("FindSession should fail for a missing session")
	}
	if _, err := FindSession(dir, ""); err == nil {
		t.Fatal("FindSession should reject an empty session ID")
	}
	if _, err := FindSession(dir, "../"+id); err == nil {
		t.Fatal("FindSession should reject a path in the session ID")
	}

	dirPath := filepath.Join(dir, "dir.jsonl")
	if err := os.Mkdir(dirPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := FindSession(dir, "dir"); err == nil {
		t.Fatal("FindSession should reject a directory")
	}
}
