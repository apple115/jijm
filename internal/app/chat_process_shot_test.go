package app

import (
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
	const chip = "turn process 执行过程 3 步"
	step, ok := tt.Find(chip)
	if !ok || !tt.HasText("执行中 · 3 步") {
		t.Fatalf("missing running state: %q", tt.Texts())
	}
	for _, line := range []string{"Edit · chat_process_view.go", "go test ./internal/app", "Read · chat_process_view.go"} {
		prev, ok := tt.Find(line)
		if !ok || prev.Y >= step.Y || countText(tt.Texts(), line) != 1 {
			t.Fatalf("expected %q above the following line exactly once: %q", line, tt.Texts())
		}
		step = prev
	}
	c := a.active()
	c.items[3].ToolDone, c.items[3].ToolOK = true, true
	c.items = append(c.items, toolItem("shot-tool-4", "go build .", false, false))
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	if tt.HasText("Read · chat_process_view.go") || !tt.HasText("go build .") || !tt.HasText("go test ./internal/app") {
		t.Fatalf("preview did not roll forward: %q", tt.Texts())
	}
	const next = "turn process 执行过程 4 步"
	if err := tt.Click(next); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Edit · chat_process_view.go") || !tt.HasText("internal/app/chat_process_view.go") {
		t.Fatalf("inline steps should replace the preview: %q", tt.Texts())
	}
	c.items[4].ToolDone, c.items[4].ToolOK = true, true
	c.touchItems()
	a.remoteChats["host-1"].snapshot.Items = nil
	a.remoteChats["host-1"].hostChats = map[string]remote.ChatSummary{c.meta.ID: {Status: "idle", TurnRunning: boolPtr(false)}}
	tt.Frame()
	if !tt.HasText("已执行 4 个步骤") || !tt.HasText("go build .") {
		t.Fatalf("settling closed the timeline: %q", tt.Texts())
	}
	if err := tt.Click(next); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("go build .") {
		t.Fatalf("settled preview remained: %q", tt.Texts())
	}
}

func TestProcessPreviewBetweenCalls(t *testing.T) {
	a, tt := runningProcessFixture(t)
	c := a.active()
	c.items[3].ToolDone, c.items[3].ToolOK = true, true
	c.touchItems()
	tt.Frame()
	if !tt.HasText("执行中 · 3 步") || !tt.HasText("Edit · chat_process_view.go") {
		t.Fatalf("preview vanished while the host was between calls: %q", tt.Texts())
	}
	c.items = append(c.items,
		ChatItem{ID: "r1", Kind: ChatTool, ToolName: "Read", ToolDetail: "a.go", ToolDone: true, ToolOK: true},
		ChatItem{ID: "r2", Kind: ChatTool, ToolName: "Read", ToolDetail: "b.go", ToolDone: true, ToolOK: true},
		ChatItem{ID: "r3", Kind: ChatTool, ToolName: "Read", ToolDetail: "c.go"})
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	if !tt.HasExactText("Read × 2") || !tt.HasExactText("Read · c.go") {
		t.Fatalf("repeated reads obscured the current call: %q", tt.Texts())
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
		if err := tt.Click("turn process 执行过程 3 步"); err != nil {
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
	if !tt.HasText("已执行 3 个步骤") || tt.HasText("Edit · chat_process_view.go") {
		t.Fatalf("the settled frame did not drop its step line: %q", tt.Texts())
	}
	saveShot(t, filepath.Join(dir, "settled.png"), tt)
}
