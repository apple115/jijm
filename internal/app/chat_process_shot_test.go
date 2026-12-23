package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func runningProcessFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	now := time.Now().Add(-2 * time.Minute)
	a := New("")
	c := a.active()
	c.meta.HostID = "host-1"
	// The chip's running moment is the host's own turn: its projection says
	// the chat is working, so the last tool row is the live step.
	a.remoteChats = map[string]*remoteChatLink{"host-1": {
		app: a, state: remoteChatOnline, chatID: c.meta.ID,
		hasVersion: true, projectedChatID: c.meta.ID,
		snapshot: remote.ChatSnapshot{Items: []remote.ChatItem{{ID: "shot-u1", Kind: "user", ExecState: "running"}}},
	}}
	c.items = []ChatItem{
		{ID: "shot-user", Kind: ChatUser, Text: "把执行过程显示得清楚一点", Time: now},
		{ID: "shot-tool-1", Kind: ChatTool, ToolName: "Read", ToolDetail: "internal/app/chat_process_view.go", ToolDone: true, ToolOK: true, Time: now.Add(time.Second)},
		{ID: "shot-tool-2", Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./internal/app", ToolDone: true, ToolOK: true, Time: now.Add(2 * time.Second)},
		{ID: "shot-tool-3", Kind: ChatTool, ToolName: "Edit", ToolDetail: "internal/app/chat_process_view.go", Time: now.Add(3 * time.Second)},
	}
	c.touchItems()
	a.mirrorActive(c)
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.SetScale(shotScale)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	return a, tt
}

func TestRunningProcessPreviewAndInlineToggle(t *testing.T) {
	a, tt := runningProcessFixture(t)
	const chip = "turn process 3 steps"
	step, ok := tt.Find(chip)
	if !ok || !tt.HasText("Running · 3 steps") {
		t.Fatalf("missing running state: %q", tt.Texts())
	}
	prev := step
	for _, line := range []string{"read chat_process_view.go", "bash go test ./internal/app", "edit chat_process_view.go"} {
		row, ok := tt.Find(line)
		if !ok || row.Y <= prev.Y || countText(tt.Texts(), line) != 1 {
			t.Fatalf("expected %q below the preceding line exactly once: %q", line, tt.Texts())
		}
		prev = row
	}
	c := a.active()
	c.items[3].ToolDone, c.items[3].ToolOK = true, true
	c.items = append(c.items, toolItem("shot-tool-4", "go build .", false, false))
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	if tt.HasText("read chat_process_view.go") || !tt.HasText("bash go build .") || !tt.HasText("bash go test ./internal/app") {
		t.Fatalf("preview did not roll forward: %q", tt.Texts())
	}
	const next = "turn process 4 steps"
	if err := tt.Click(next); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("edit chat_process_view.go") || !tt.HasText("internal/app/chat_process_view.go") {
		t.Fatalf("inline steps should replace the preview: %q", tt.Texts())
	}
	c.items[4].ToolDone, c.items[4].ToolOK = true, true
	c.touchItems()
	a.remoteChats["host-1"].snapshot.Items = nil
	a.remoteChats["host-1"].hostChats = map[string]remote.ChatSummary{c.meta.ID: {Status: "idle", TurnRunning: boolPtr(false)}}
	tt.Frame()
	if !tt.HasText("4 steps executed") || !tt.HasText("bash go build .") {
		t.Fatalf("settling closed the timeline: %q", tt.Texts())
	}
	if err := tt.Click(next); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("bash go build .") {
		t.Fatalf("settled preview remained: %q", tt.Texts())
	}
}

func TestProcessPreviewBetweenCalls(t *testing.T) {
	a, tt := runningProcessFixture(t)
	c := a.active()
	c.items[3].ToolDone, c.items[3].ToolOK = true, true
	c.touchItems()
	tt.Frame()
	if !tt.HasText("Running · 3 steps") || !tt.HasText("edit chat_process_view.go") {
		t.Fatalf("preview vanished while the host was between calls: %q", tt.Texts())
	}
	c.items = append(c.items,
		ChatItem{ID: "r1", Kind: ChatTool, ToolName: "Read", ToolDetail: "a.go", ToolDone: true, ToolOK: true},
		ChatItem{ID: "r2", Kind: ChatTool, ToolName: "Read", ToolDetail: "b.go", ToolDone: true, ToolOK: true},
		ChatItem{ID: "r3", Kind: ChatTool, ToolName: "Read", ToolDetail: "c.go"})
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	if !tt.HasExactText("read × 2") || !tt.HasExactText("read c.go") {
		t.Fatalf("repeated reads obscured the current call: %q", tt.Texts())
	}
}

// An engine's own argument keys must reach the ghost line: agy writes
// CommandLine and Path where Claude writes command and file_path, and an
// unread argument leaves a step that says only its tool's name.
func TestProcessPreviewReadsEveryEngineKey(t *testing.T) {
	a, tt := runningProcessFixture(t)
	c := a.active()
	c.items = append(c.items,
		ChatItem{ID: "agy-1", Kind: ChatTool, ToolName: "run_command", ToolInput: json.RawMessage(`{"CommandLine":"git status --short"}`), ToolDone: true, ToolOK: true},
		ChatItem{ID: "agy-2", Kind: ChatTool, ToolName: "edit_file", ToolInput: json.RawMessage(`{"Path":"internal/app/chat_history.go"}`)})
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	if !tt.HasExactText("run_command git status --short") || !tt.HasExactText("edit_file chat_history.go") {
		t.Fatalf("engine argument keys did not reach the preview: %q", tt.Texts())
	}
}

// Every engine's tool name reads the same way: Claude's PascalCase becomes the
// lower case snake shape agy already sends.
func TestToolDisplayNameShape(t *testing.T) {
	for name, want := range map[string]string{
		"Read":         "read",
		"Bash":         "bash",
		"WebFetch":     "web_fetch",
		"NotebookEdit": "notebook_edit",
		"MCPFetch":     "mcp_fetch",
		"read_file":    "read_file",
		"run_command":  "run_command",
		"":             "tool",
	} {
		if got := chatToolDisplayName(name); got != want {
			t.Fatalf("chatToolDisplayName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestChatProcessShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the chat process screenshots")
	}
	a, tt := runningProcessFixture(t)
	c := a.active()
	dir := filepath.Join(shotRepoRoot(t), "build", "chat-process-shots")
	saveShot(t, filepath.Join(dir, "live.png"), tt)
	for _, name := range []string{"expanded.png", "collapsed.png"} {
		if err := tt.Click("turn process 3 steps"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(320 * time.Millisecond)
		saveShot(t, filepath.Join(dir, name), tt)
	}

	c.items[3].ToolDone, c.items[3].ToolOK = true, true
	c.items[3].ToolEnd = time.Now()
	c.touchItems()
	a.remoteChats["host-1"].snapshot.Items = nil
	a.remoteChats["host-1"].hostChats = map[string]remote.ChatSummary{c.meta.ID: {Status: "idle", TurnRunning: boolPtr(false)}}
	tt.Frame()
	if !tt.HasText("3 steps executed") || tt.HasText("edit chat_process_view.go") {
		t.Fatalf("the settled frame did not drop its step line: %q", tt.Texts())
	}
	saveShot(t, filepath.Join(dir, "settled.png"), tt)
}

// A host restart or crash kills the engine between tool start and tool end.
// The transcript must name that dead step as interrupted instead of settling
// into the same quiet "已执行 N 个步骤" as a finished turn.
func TestProcessWindowNamesAnInterruptedStep(t *testing.T) {
	a, tt := runningProcessFixture(t)
	c := a.active()
	a.remoteChats["host-1"].snapshot.Items = nil
	a.remoteChats["host-1"].hostChats = map[string]remote.ChatSummary{c.meta.ID: {Status: "idle", TurnRunning: boolPtr(false)}}
	tt.Frame()
	if !tt.HasText("Interrupted · 1 step unfinished") {
		t.Fatalf("interrupted step not named: %q", tt.Texts())
	}
	if tt.HasText("Running · 3 steps") {
		t.Fatalf("dead turn still reads as running: %q", tt.Texts())
	}
}
