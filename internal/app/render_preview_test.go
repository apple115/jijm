package app

import (
	"encoding/json"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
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
	a.orch = &fakeOrch{}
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

	a.appendUser("看看 auth 测试为什么挂了")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{working, blocked, done}})
	a.applySDK(json.RawMessage(`{
		"type":"assistant","uuid":"u1",
		"message":{"role":"assistant","content":[
			{"type":"text","text":"我在 box/t8 上跑了 auth 测试，结果如下。"},
			{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"hc read box/t8 --lines 40"}}
		]}
	}`))
	a.applySDK(json.RawMessage(`{
		"type":"user","message":{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"tu1","content":[{"type":"text","text":"✓ src/auth.test.ts (12)"}]}
		]}
	}`))
	a.applySDK(json.RawMessage(`{
		"type":"assistant","uuid":"u2",
		"message":{"role":"assistant","content":[
			{"type":"text","text":"测试已全部通过；fix-auth 还在跑，box/t8 正等人处理。"}
		]}
	}`))
	a.orchWorking = true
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

	// Template modal with one installed and two missing kinds.
	a.templates[localTemplateKey] = &templateCheckState{
		checked: true,
		precheck: TemplatePrecheck{On: "", Statuses: []TemplateStatus{
			{Kind: TemplateClaude},
			{Kind: TemplateCodex, Missing: true},
			{Kind: TemplatePi, Missing: true},
		}},
	}
	a.templateModalOn = localTemplateKey
	a.templateModalOpen = true
	tt.Frame()
	ft, err := os.Create("/tmp/jijm-templates.png")
	if err != nil {
		t.Fatal(err)
	}
	defer ft.Close()
	if err := png.Encode(ft, tt.Image()); err != nil {
		t.Fatal(err)
	}
	a.templateModalOpen = false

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

// TestRenderPreviewGitPanel renders the right-side Git column with a
// loaded status, diff stat and log. It is skipped unless JIJM_RENDER is
// set.
func TestRenderPreviewGitPanel(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}

	working := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	working.Cwd = "/Users/apple115/Develop/jijm"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{working}})
	a.selectRun("0123456789abcdef")

	a.git.open = true
	a.git.req = gitRequest{
		seq:   1,
		runID: "0123456789abcdef",
		cwd:   working.Cwd,
	}
	a.git.data = gitData{
		Status: git.Status{
			Branch:   "main",
			Upstream: "origin/main",
			Ahead:    1,
			Entries: []git.Entry{
				{X: " ", Y: "M", Path: "internal/app/view.go"},
				{X: "R", Y: " ", Path: "internal/app/git_panel.go", Orig: "internal/app/git_old.go"},
			},
		},
		Stat: git.Diff{Text: " internal/app/git_panel.go | 120 ++++++++++++++\n" +
			" internal/app/view.go      |  18 ++-\n" +
			" 2 files changed, 130 insertions(+), 8 deletions(-)\n"},
		Log: git.Log{Commits: []git.Commit{
			{Hash: "33455a5f00", Short: "33455a5", Subject: "feat: drive the chat with the Claude Agent SDK sidecar"},
			{Hash: "f4ac085f00", Short: "f4ac085", Subject: "fix: make the chat input usable and trim the icon set"},
		}},
	}

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	f, err := os.Create("/tmp/jijm-git.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
