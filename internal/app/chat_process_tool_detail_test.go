package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"time"

	"jijm/internal/remote"
)

func TestProcessToolStepDetailMorph(t *testing.T) {
	a, tt := runningProcessFixture(t)
	c := a.active()

	lines := make([]string, 12)
	for i := range lines {
		lines[i] = fmt.Sprintf("out%d", i+1)
	}
	c.items[2].ToolSummary = strings.Join(lines, "\n") // Bash go test
	c.items[3].ToolDone, c.items[3].ToolOK = true, true
	c.items[3].ToolInput = json.RawMessage(`{"path":"internal/app/chat_process_view.go","edits":[{"oldText":"old line","newText":"new one\nnew two"}]}`)
	c.touchItems()
	a.mirrorActive(c)
	a.remoteChats["host-1"].snapshot.Items = nil
	a.remoteChats["host-1"].hostChats = map[string]remote.ChatSummary{c.meta.ID: {Status: "idle", TurnRunning: boolPtr(false)}}
	tt.Frame()

	if err := tt.Click("turn process 3 steps"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("go test ./internal/app") {
		t.Fatalf("inline steps missing: %q", tt.Texts())
	}
	// Header meta replaces the old badge+arg repetition: line counts for
	// bash output, +n −n for the edit diff. (The verb glyph's a11y label
	// still appears in Texts(); the screenshot test covers its rendering.)
	if !tt.HasText("12 lines") || !tt.HasText("+2 −1") {
		t.Fatalf("header meta missing counts: %q", tt.Texts())
	}

	if err := tt.Click("process step bash go test ./internal/app"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if n := countText(tt.Texts(), "go test ./internal/app"); n != 1 {
		t.Fatalf("command should appear once (in the row itself), got %d: %q", n, tt.Texts())
	}
	if tt.HasExactText("Input") || tt.HasExactText("Output") || tt.HasText("input") && tt.HasExactText("input") {
		t.Fatalf("detail still carries Input/Output labels: %q", tt.Texts())
	}
	if !tt.HasText("out1") || !tt.HasText("out8") || tt.HasText("out9") {
		t.Fatalf("output should show first 8 lines only: %q", tt.Texts())
	}
	if err := tt.Click("process output more shot-tool-2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("out12") {
		t.Fatalf("ellipsis did not expand the rest: %q", tt.Texts())
	}

	// Collapse bash first: its 12 expanded lines push the edit row out of the 800px frame.
	if err := tt.Click("process step bash go test ./internal/app"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("process step edit internal/app/chat_process_view.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("-old line") || !tt.HasExactText("+new one") || !tt.HasExactText("+new two") {
		t.Fatalf("edit should render as -/+ diff lines: %q", tt.Texts())
	}
	if tt.HasText("oldText") || tt.HasText("newText") {
		t.Fatalf("edit still dumps JSON input: %q", tt.Texts())
	}
	if os.Getenv(shotEnv) == "1" {
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
		dir := filepath.Join(shotRepoRoot(t), "build", "chat-process-shots")
		saveShot(t, filepath.Join(dir, "tool-detail.png"), tt)
	}
}

func TestStandaloneToolRowDetailMorph(t *testing.T) {
	a := New("")
	item := ChatItem{ID: "st1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./internal/app", ToolSummary: "ok jijm/internal/app 1.2s", ToolDone: true, ToolOK: true}
	tt := ui.NewTester(func() { a.toolFoldRow(item, textSize(textCode, 0)) }, float32(390), float32(300))
	tt.Frame()

	if err := tt.Click("tool row go test ./internal/app"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("ok jijm/internal/app 1.2s") {
		t.Fatalf("standalone detail missing output: %q", tt.Texts())
	}
	if tt.HasExactText("输出") || tt.HasText("未记录到参数") {
		t.Fatalf("standalone detail still uses old labels: %q", tt.Texts())
	}
	if n := countText(tt.Texts(), "go test ./internal/app"); n != 1 {
		t.Fatalf("command should appear once in the row, got %d: %q", n, tt.Texts())
	}
}
