package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestChatProcessShots draws the running process line and its settled state
// from the real view, for a visual read of the chip's two moments. It writes
// into the repository, so it runs only when JIJM_SHOTS=1.
func TestChatProcessShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the chat process screenshots")
	}
	now := time.Now().Add(-2 * time.Minute)
	a := New("")
	a.chat = []ChatItem{
		{ID: "shot-user", Kind: ChatUser, Text: "把执行过程显示得清楚一点", Time: now},
		{ID: "shot-tool-1", Kind: ChatTool, ToolName: "Read", ToolDetail: "internal/app/chat_process_view.go", ToolDone: true, ToolOK: true, Time: now.Add(time.Second)},
		{ID: "shot-tool-2", Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./internal/app", ToolDone: true, ToolOK: true, Time: now.Add(2 * time.Second)},
		{ID: "shot-tool-3", Kind: ChatTool, ToolName: "Edit", ToolDetail: "internal/app/chat_process_view.go", Time: now.Add(3 * time.Second)},
	}
	a.orchWorking = true
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.SetScale(shotScale)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("执行中 · 3 步") || !tt.HasText("Edit · chat_process_view.go") {
		t.Fatalf("the running frame is missing its chip or step line: %q", tt.Texts())
	}
	dir := filepath.Join(shotRepoRoot(t), "build", "chat-process-shots")
	saveShot(t, filepath.Join(dir, "live.png"), tt)

	a.chat[3].ToolDone, a.chat[3].ToolOK = true, true
	a.chat[3].ToolEnd = time.Now()
	a.orchWorking = false
	tt.Frame()
	if !tt.HasText("已执行 3 个步骤") || tt.HasText("Edit · chat_process_view.go") {
		t.Fatalf("the settled frame did not drop its step line: %q", tt.Texts())
	}
	saveShot(t, filepath.Join(dir, "settled.png"), tt)
}
