package app

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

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
	a.newWorkerOpen = false

	// The click-to-enlarge preview over the chat.
	data, err := os.ReadFile(writeTestPNG(t, t.TempDir(), "preview.png", 480, 300))
	if err != nil {
		t.Fatal(err)
	}
	src, err := decodePicture(data)
	if err != nil {
		t.Fatal(err)
	}
	a.openImagePreview(src, "image preview preview.png")
	renderPreview(t, tt, "/tmp/jijm-image-preview.png")
	a.imagePreview.open = false
}

// previewChatImage makes a small gradient PNG in memory and decodes it the
// way a picked file would be, so the preview never reads the disk or a
// window.
func previewChatImage(t *testing.T, name string, base color.RGBA) ChatImage {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: base.R + uint8(x*2),
				G: base.G + uint8(y*2),
				B: base.B,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	src, err := ui.DecodeImage(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return ChatImage{
		Name:      name,
		MediaType: "image/png",
		Data:      buf.Bytes(),
		Source:    src,
	}
}

// TestRenderPreviewFoldAndImages renders the folded tool group collapsed
// and open, then the composer chips and an image-bearing user message. It
// is skipped unless JIJM_RENDER is set.
func TestRenderPreviewFoldAndImages(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.orch = &fakeOrch{}

	first := previewChatImage(t, "shot-main.png", color.RGBA{R: 60, G: 110, B: 220, A: 255})
	second := previewChatImage(t, "shot-diff.png", color.RGBA{R: 230, G: 150, B: 60, A: 255})
	a.appendUserFor(a.active(), "这两张截图对一下：左边是现在的界面，右边是改完的。",
		[]ChatImage{first, second})
	a.appendAssistant("preview:assistant",
		"先看截图，再跑一遍 app 包的单测确认没有回归。")

	tools := []ChatItem{
		{ID: "preview:tool:1", Kind: ChatTool, ToolName: "Bash",
			ToolDetail: "go build ./...", ToolDone: true, ToolOK: true,
			ToolSummary: "ok"},
		{ID: "preview:tool:2", Kind: ChatTool, ToolName: "Bash",
			ToolDetail: "go test ./internal/app", ToolDone: true, ToolOK: true,
			ToolSummary: "ok"},
		{ID: "preview:tool:3", Kind: ChatTool, ToolName: "Bash",
			ToolDetail: "git status --short", ToolDone: true, ToolOK: true,
			ToolSummary: "clean"},
		{ID: "preview:tool:4", Kind: ChatTool, ToolName: "Bash",
			ToolDetail: "go test -run TestRenderPreview -v", ToolDone: false},
	}
	for _, item := range tools {
		a.appendChatItem(a.active(), item)
	}

	tt := ui.NewTester(a.View, 1200, 800)
	renderPreview(t, tt, "/tmp/jijm-folded.png")

	// The group key is its first call, as a.chatRows and toolGroup use it.
	// The disclosure animates open, and the tester's clock is still until
	// Advance moves it, so the panel only exists after the 200ms motion.
	a.toolGroups[tools[0].ID] = true
	tt.Advance(250 * time.Millisecond)
	renderPreview(t, tt, "/tmp/jijm-folded-open.png")

	a.toolGroups[tools[0].ID] = false
	tt.Advance(250 * time.Millisecond)
	a.draftImages = []ChatImage{first, second}
	if c := a.active(); c != nil {
		c.images = a.draftImages
	}
	renderPreview(t, tt, "/tmp/jijm-image.png")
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

// TestRenderPreviewGitFull renders the Git panel with three status rows
// (one untracked), the whole-tree row, three log commits, and one commit's
// parsed patch selected. It is skipped unless JIJM_RENDER is set.
func TestRenderPreviewGitFull(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}

	working := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	working.Cwd = "/Users/apple115/Develop/jijm"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{working}})
	a.selectRun("0123456789abcdef")

	now := time.Now().Unix()
	commits := []git.Commit{
		{Hash: "d6e331f0aa", Short: "d6e331f", Author: "apple115",
			Time: now - 45*60, Subject: "feat: add a Shell tab for the person's own terminal"},
		{Hash: "40f67d7c11", Short: "40f67d7", Author: "apple115",
			Time: now - 3*60*60, Subject: "feat: paste a clipboard image into the composer"},
		{Hash: "c1e460e922", Short: "c1e460e", Author: "apple115",
			Time: now - 26*60*60, Subject: "Merge branch 'wt/paste'"},
	}
	patch := `diff --git a/internal/app/shell.go b/internal/app/shell.go
index 4f2a1c0..9b3d2e1 100644
--- a/internal/app/shell.go
+++ b/internal/app/shell.go
@@ -40,5 +40,6 @@ type shellPanelState struct {
 	on      string
 	cwd     string
 	phase   shellPhase
+	name    string
 	err     string
 	exitErr error
@@ -120,7 +121,7 @@ func (a *App) startShell() {
 	s := &a.shell
 	s.gen++
 	gen := s.gen
-	s.name = "jijm-shell"
+	s.name = "jijm-shell-" + newRunID()[:4]
 	s.phase = shellStarting
 	s.err, s.exitErr = "", nil

`
	patches, err := editor.ParsePatch(patch)
	if err != nil {
		t.Fatal(err)
	}
	merged := editor.FilePatch{}
	for _, p := range patches {
		merged.Hunks = append(merged.Hunks, p.Hunks...)
	}
	state := newGitDiffState()
	state.SetPatch(merged)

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
				{X: "M", Y: " ", Path: "internal/app/shell.go"},
				{Path: "docs/shell-tab.md", X: "?", Y: "?"},
				{X: " ", Y: "M", Path: "internal/app/git_panel.go"},
			},
		},
		Stat: git.Diff{Text: " docs/shell-tab.md            |  24 +++++\n" +
			" internal/app/git_panel.go    |  12 ++-\n" +
			" internal/app/shell.go        | 130 ++++++++++++++++\n" +
			" 3 files changed, 160 insertions(+), 6 deletions(-)\n"},
		Log: git.Log{Commits: commits},
	}
	a.git.selectedCommit = commits[1]
	a.git.commitDiff = git.Diff{Text: patch}
	a.git.sections = []gitDiffSection{{state: state}}

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	renderPreview(t, tt, "/tmp/jijm-git-full.png")
}

// renderPreview writes one tester frame to path and reports its size.
func renderPreview(t *testing.T, tt *ui.Tester, path string) {
	t.Helper()
	tt.Frame()
	img := tt.Image()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	t.Logf("%s: %dx%d", path, b.Dx(), b.Dy())
}

// TestRenderPreviewInspectorTerminal renders the Terminal tab around a
// real mygo terminal fed by a fake attach stream. Nothing touches hc or a
// window.
func TestRenderPreviewInspectorTerminal(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	a.git.open = true
	a.inspector.tab = inspectorTerminal

	conn := newFakeTermConn("t7", 100, 30)
	conn.feed("\x1b[1m$ npm test\x1b[0m\r\n\r\n" +
		"\x1b[32m✓\x1b[0m src/auth.test.ts \x1b[2m(12)\x1b[0m\r\n" +
		"\x1b[32m✓\x1b[0m src/session.test.ts \x1b[2m(8)\x1b[0m\r\n\r\n" +
		"\x1b[1m Test Files\x1b[0m  \x1b[32m2 passed\x1b[0m (2)\r\n" +
		"\x1b[1m      Tests\x1b[0m  \x1b[32m20 passed\x1b[0m (20)\r\n")
	a.terminal.attach = func(context.Context, string, hc.AttachOptions) (terminalConn, error) {
		return conn, nil
	}
	// Literally terminal.New(terminal.Options{Conn: fakeConn}): the
	// production default, kept explicit for this screenshot.
	a.terminal.newTerm = func(c io.ReadWriteCloser, observe bool) (terminalScreen, error) {
		term, err := terminal.New(terminal.Options{Conn: c})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
	posted := make(chan func(), 8)
	a.terminal.post = func(fn func()) { posted <- fn }
	defer a.stopTerminal()

	a.syncTerminalPanel()
	waitPosted(t, posted, func() bool { return a.terminal.phase == terminalLive })
	waitTerminalText(t, a, "npm test")

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	tt.Frame()
	renderPreview(t, tt, "/tmp/jijm-terminal.png")
}

// TestRenderPreviewShell renders the Shell tab around a real mygo
// terminal fed by a fake hc shell and attach stream. Nothing touches hc or
// a window.
func TestRenderPreviewShell(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.cwd = "/Users/apple115/Develop/jijm"
	a.git.open = true
	a.inspector.tab = inspectorShell

	conn := newFakeTermConn("t41", 100, 30)
	conn.feed("\x1b[32mapple115@mac\x1b[0m \x1b[36m~/Develop/jijm\x1b[0m $ echo ready\r\n" +
		"ready\r\n" +
		"\x1b[32mapple115@mac\x1b[0m \x1b[36m~/Develop/jijm\x1b[0m $ go test ./app\r\n" +
		"ok  \tjijm/internal/app\t0.42s\r\n")
	a.shell.rpc = &fakeShellRPC{}
	a.shell.attach = func(context.Context, string, hc.AttachOptions) (terminalConn, error) {
		return conn, nil
	}
	// Literally terminal.New(terminal.Options{Conn: fakeConn}): the
	// production default, kept explicit for this screenshot.
	a.shell.newTerm = func(c io.ReadWriteCloser, _ bool) (terminalScreen, error) {
		term, err := terminal.New(terminal.Options{Conn: c})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
	posted := make(chan func(), 8)
	a.shell.post = func(fn func()) { posted <- fn }
	defer a.clearShell()

	a.startShell()
	waitPosted(t, posted, func() bool { return a.shell.phase == shellLive })
	waitShellText(t, a, "go test ./app")

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	tt.Frame()
	renderPreview(t, tt, "/tmp/jijm-shell.png")
}

// waitShellText waits for the Shell tab's emulator to consume the fake
// stream.
func waitShellText(t *testing.T, a *App, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if screen, ok := a.shell.screen.(termScreen); ok {
			if strings.Contains(string(screen.History()), want) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell never showed %q", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRenderPreviewInspectorFiles renders the Files tab from a fake hc:
// one fixed listing and one file.read answer.
func TestRenderPreviewInspectorFiles(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	run := workingTerminal("t7", "jijm", "claude", "0123456789abcdef")
	run.Cwd = "/Users/apple115/Develop/jijm"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{run}})
	a.selectRun("0123456789abcdef")
	a.git.open = true
	a.inspector.tab = inspectorFiles

	target, ok := a.filesTarget()
	if !ok {
		t.Fatal("the fake run has no files target")
	}
	fake := &fakeFilesRPC{
		execRes: okExec(".github/\n.git/\ndocs/\ninternal/\n.gitignore\n" +
			"README.md\ngo.mod\ngo.sum\nmain.go\n"),
		readText: "# jijm\n\nA native shell for hc workers.\n",
	}
	listReq := filesRequest{target: target, dir: target.root}
	list := fetchFiles(context.Background(), fake, listReq)
	if list.err != "" || len(list.entries) == 0 {
		t.Fatalf("fake listing = %+v", list)
	}
	fileReq := filesRequest{target: target, file: target.root + "/README.md"}
	file := fetchFiles(context.Background(), fake, fileReq)
	if file.err != "" || !strings.Contains(file.text, "# jijm") {
		t.Fatalf("fake file = %+v", file)
	}
	t.Logf("fake README.md: %d bytes", file.size)

	a.files.seq = 1
	a.files.req = filesRequest{seq: 1, target: target, dir: target.root}
	a.files.loading = true
	a.applyFilesResult(1, list)

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	renderPreview(t, tt, "/tmp/jijm-files.png")
}

// TestRenderPreviewInspectorBrowser renders the Browser tab without a
// WebView, with only the address bar filled in.
func TestRenderPreviewInspectorBrowser(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	a.git.open = true
	a.inspector.tab = inspectorBrowser
	a.browser.address = "https://example.com"

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	renderPreview(t, tt, "/tmp/jijm-browser.png")
}

// TestRenderPreviewPathPicker renders the new-worker cwd picker from a
// fake machine.exec listing.
func TestRenderPreviewPathPicker(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.newWorker.Cwd = "/Users/apple115/Develop/jijm"
	a.openPathPicker(pathPickerNewWorkerCwd, "")

	exec := &pathPickerExec{fn: func(hc.ExecSpec) (hc.ExecResult, error) {
		return okExec(".git/\n.github/\ndocs/\ninternal/\n" +
			".gitignore\nREADME.md\ngo.mod\ngo.sum\nmain.go\n"), nil
	}}
	entries, err := listPathDir(context.Background(), exec, a.pathPicker.on, a.pathPicker.path)
	if err != nil {
		t.Fatal(err)
	}
	a.applyPathListing(a.pathPicker.seq, a.pathPicker.path, entries, nil)

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	renderPreview(t, tt, "/tmp/jijm-picker.png")
}

// waitPosted runs posted UI results until cond holds.
func waitPosted(t *testing.T, posted <-chan func(), cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the terminal to attach")
		}
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// waitTerminalText waits for the emulator to consume the fake stream.
func waitTerminalText(t *testing.T, a *App, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if screen, ok := a.terminal.screen.(termScreen); ok {
			if strings.Contains(string(screen.History()), want) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal never showed %q", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
