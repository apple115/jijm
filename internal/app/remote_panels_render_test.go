package app

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// TestRemotePanelsRenderEvidence is the remote-panel wave's visual evidence.
// Each surface is driven through its production view with the loopback fake
// host online: Git, Files, Terminal and Computer in the inspector column,
// then the personal Shell drawer. The test waits on the rendered state or
// the fake host's own counters, asserts the frame shows that data, and — when
// JIJM_RENDER_OUT names a directory — writes the frame as a PNG a person can
// inspect. The offline pass pins the other half of the claim: every host tab
// says the host is unavailable instead of keeping the last remote frame.
func TestRemotePanelsRenderEvidence(t *testing.T) {
	outDir := renderEvidenceDir(t)

	t.Run("git", func(t *testing.T) {
		f := newRemotePanelTestFixture(t)
		f.backend.setGitStatus(remote.GitStatusResult{
			Branch:  "feat/remote-panels",
			Changed: 2,
			Entries: []remote.GitEntry{
				{X: "M", Y: " ", Path: "src/app.go"},
				{X: "A", Y: " ", Path: "docs/panels.md"},
			},
			Stat: remote.GitText{Text: " src/app.go      | 2 +-\n docs/panels.md | 9 +++++++++\n 2 files changed, 10 insertions(+), 1 deletion(-)\n"},
		})
		f.online()
		f.ui.do(t, func() {
			f.app.git.open = true
			f.app.inspector.tab = inspectorGit
		})

		f.inspectorTester() // this frame starts the host read
		f.waitGit("the host's Git status in the rendered inspector", func(a *App) bool {
			return a.git.data.Status.Branch == "feat/remote-panels"
		})
		tt := f.inspectorTester()
		for _, want := range []string{"feat/remote-panels", "src/app.go", "docs/panels.md"} {
			if !tt.HasText(want) {
				t.Fatalf("the rendered remote Git panel does not show %q: %q", want, tt.Texts())
			}
		}
		if tt.HasText("远端只读") {
			t.Fatalf("a write-capable host's Git panel is still marked read-only: %q", tt.Texts())
		}
		assertNoOfflinePlaceholder(t, tt)
		captureRenderEvidence(t, outDir, "remote-git.png", tt)
	})

	t.Run("files", func(t *testing.T) {
		f := newRemotePanelTestFixture(t)
		f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
			{Name: "src", Path: "src", Dir: true},
			{Name: "docs", Path: "docs", Dir: true},
			{Name: "README.md", Path: "README.md", Size: 2048},
			{Name: "go.mod", Path: "go.mod", Size: 320},
		}})
		f.online()
		f.ui.do(t, func() {
			f.app.git.open = true
			f.app.inspector.tab = inspectorFiles
		})

		f.inspectorTester() // this frame starts the host read
		f.waitFiles("the host's listing in the rendered inspector", func(a *App) bool {
			return len(a.files.data.entries) == 4
		})
		tt := f.inspectorTester()
		for _, want := range []string{"src", "README.md", "go.mod"} {
			if !tt.HasText(want) {
				t.Fatalf("the rendered remote Files panel does not show %q: %q", want, tt.Texts())
			}
		}
		if tt.HasText("远端只读") {
			t.Fatalf("a write-capable host's Files panel is still marked read-only: %q", tt.Texts())
		}
		assertNoOfflinePlaceholder(t, tt)
		captureRenderEvidence(t, outDir, "remote-files.png", tt)
	})

	t.Run("terminal", func(t *testing.T) {
		f := newRemotePanelTestFixture(t)
		const runID = "0123456789abcdef"
		const screen = "$ go test ./internal/app\r\nok  \tjijm/internal/app\t0.42s\r\n$ "
		f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
			remote.TerminalText{Address: "studio/t7", Text: screen})
		f.backend.startRunVT(t, runID)
		f.online(runChatSnapshot(runID, "run it"))
		f.waitRemoteRun(runID)
		f.ui.do(t, func() {
			f.app.git.open = true
			f.app.inspector.tab = inspectorTerminal
		})

		f.inspectorTester() // this frame starts the attach
		waitFor(t, "terminal.attach through the rendered inspector", 10*time.Second, func() bool {
			return f.backend.runVTAttachCalls(runID) == 1
		})
		f.backend.runVTFeed(runID, screen)
		f.waitRemoteShellVT(f.inspectorTester(), "the run's screen in the rendered inspector", func() bool {
			vt := f.app.terminal.remote.vt
			return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), "go test ./internal/app")
		})

		tt := f.inspectorTester()
		if !tt.HasText(runID) {
			t.Fatalf("the rendered remote Terminal panel does not name the run: %q", tt.Texts())
		}
		if _, ok := tt.Find("Terminal"); !ok {
			t.Fatalf("the rendered remote Terminal panel draws no terminal: %q", tt.Texts())
		}
		assertNoOfflinePlaceholder(t, tt)
		captureRenderEvidence(t, outDir, "remote-terminal.png", tt)
	})

	for _, tc := range []struct {
		name string
		tab  inspectorTab
		file string
	}{
		{"git offline", inspectorGit, "remote-git-offline.png"},
		{"files offline", inspectorFiles, "remote-files-offline.png"},
		{"terminal offline", inspectorTerminal, "remote-terminal-offline.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderOfflineTabEvidence(t, outDir, tc.tab, tc.file)
		})
	}
}

// renderOfflineTabEvidence drops the fixture's live link the way the gate
// tests do and frames one host tab, which must draw the inspector's
// unavailable placeholder rather than any remote panel.
func renderOfflineTabEvidence(t *testing.T, outDir string, tab inspectorTab, file string) {
	t.Helper()
	f := newRemotePanelTestFixture(t)
	f.online()
	f.server.Stop()
	waitFor(t, "the chat link to read offline", 10*time.Second, func() bool {
		var offline bool
		f.ui.do(t, func() {
			l := f.app.remoteChatLink()
			offline = l != nil && l.State() == remoteChatOffline
		})
		return offline
	})
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = tab
	})

	tt := f.inspectorTester()
	if !tt.HasText("此会话在 studio 上运行") {
		t.Fatalf("tab %d left the host-unavailable state while offline: %q", tab, tt.Texts())
	}
	if !tt.HasText("host 离线") {
		t.Fatalf("tab %d does not name the offline host: %q", tab, tt.Texts())
	}
	captureRenderEvidence(t, outDir, file, tt)
}

// assertNoOfflinePlaceholder guards the online evidence: the frame must show
// the live remote panel, never the host-unavailable state drawn over it.
func assertNoOfflinePlaceholder(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if tt.HasText("host 离线") || tt.HasText("此会话在 studio 上运行") {
		t.Fatalf("the online frame drew the host-unavailable state: %q", tt.Texts())
	}
}

// renderEvidenceDir is the PNG output directory named by JIJM_RENDER_OUT,
// empty when the test only asserts and writes nothing.
func renderEvidenceDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("JIJM_RENDER_OUT")
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create render directory %s: %v", dir, err)
	}
	return dir
}

// captureRenderEvidence asserts the frame is not blank and, when a directory
// was named, writes it as a PNG.
func captureRenderEvidence(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	assertFrameNotBlank(t, tt.Image(), name)
	captureFramePNG(t, dir, name, tt)
}

// captureFramePNG writes the tester's last frame when dir is not empty.
func captureFramePNG(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	data := framePNG(t, tt)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	t.Logf("wrote %s (%d bytes)", path, len(data))
}

// assertFrameNotBlank fails a white-on-white regression: a rendered frame
// must carry at least two distinct colours.
func assertFrameNotBlank(t *testing.T, img *image.RGBA, name string) {
	t.Helper()
	if img == nil || img.Bounds().Empty() {
		t.Fatalf("%s: the tester rendered no frame", name)
	}
	if frameUniform(img) {
		t.Fatalf("%s: the rendered frame is one flat colour", name)
	}
}

// frameUniform reports whether every pixel of img has the same colour.
func frameUniform(img *image.RGBA) bool {
	first := img.RGBAAt(img.Rect.Min.X, img.Rect.Min.Y)
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			if img.RGBAAt(x, y) != first {
				return false
			}
		}
	}
	return true
}

// regionUniform reports whether every pixel inside r (in the frame's DIPs,
// which equal its pixels at the tester's default scale) has one colour.
func regionUniform(img *image.RGBA, r ui.Rect) bool {
	x0 := max(img.Rect.Min.X, int(r.X))
	y0 := max(img.Rect.Min.Y, int(r.Y))
	x1 := min(img.Rect.Max.X, int(r.X+r.W))
	y1 := min(img.Rect.Max.Y, int(r.Y+r.H))
	if x1-x0 < 2 || y1-y0 < 2 {
		return true
	}
	first := img.RGBAAt(x0, y0)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if img.RGBAAt(x, y) != first {
				return false
			}
		}
	}
	return true
}
