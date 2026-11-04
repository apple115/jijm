package app

import (
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// TestRenderPreview renders the icon UI to /tmp/jijm-ui.png for a visual
// check. It is skipped unless JIJM_RENDER is set.
func TestRenderPreview(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.machineInfo = []hc.MachineView{
		{Name: "box", Host: "box.local", Version: "0.1.17", State: "connected"},
		{Name: "gpu", Host: "gpu.local", Version: "0.1.17", State: "unreachable"},
	}

	working := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	working.Status = &hc.Status{State: "working", Msg: "", Progress: u8(64)}
	blocked := workingTerminal("box/t8", "review", "codex", "fedcba9876543210")
	blocked.Status = &hc.Status{State: "blocked", Kind: "permission", Msg: "Allow Bash(npm test)?"}
	blocked.Cwd = "/srv/app"
	done := workingTerminal("t9", "docs", "pi", "1111111111111111")
	done.Status = &hc.Status{State: "done"}
	done.Cwd = "/Users/apple115/Develop/jijm"

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{working, blocked, done}})
	a.appendUser("看看 auth 测试为什么挂了")
	a.outputs["box/t8"] = &TerminalOutput{
		Text:     "$ npm test\n\n> app@1.0.0 test\n> vitest run\n\n ✓ src/auth.test.ts (12)\n\nTest Files  1 passed (1)\n     Tests  12 passed (12)\n",
		Complete: true,
		How:      "history",
	}
	*a.openCards["fedcba9876543210"] = true
	a.selectRun("fedcba9876543210")

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	f, err := os.Create("/tmp/jijm-ui.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}

	a.openNewWorker()
	a.newWorker.Task = "fix the failing auth test"
	tt.Frame()
	f2, err := os.Create("/tmp/jijm-new-worker.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	if err := png.Encode(f2, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
