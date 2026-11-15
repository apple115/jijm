package app

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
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
		for _, want := range []string{"远端只读", "feat/remote-panels", "src/app.go", "docs/panels.md"} {
			if !tt.HasText(want) {
				t.Fatalf("the rendered remote Git panel does not show %q: %q", want, tt.Texts())
			}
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
		for _, want := range []string{"远端只读", "src", "README.md", "go.mod"} {
			if !tt.HasText(want) {
				t.Fatalf("the rendered remote Files panel does not show %q: %q", want, tt.Texts())
			}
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

	t.Run("computer", func(t *testing.T) {
		f := newRemoteComputerTestFixture(t)
		f.online()

		tt := f.inspectorTester() // this frame lists the host's windows
		waitFor(t, "the host's window list in the rendered inspector", 10*time.Second, func() bool {
			var listed bool
			f.do(func() { listed = f.app.computer.remote.listed })
			return listed
		})
		tt = f.inspectorTester()
		if !f.hasText(tt, "窗口列表来自 studio") {
			t.Fatalf("the rendered remote Computer panel does not name the host's windows: %v", f.texts(tt))
		}

		// The picker is the host's window list; choosing window 21 watches it
		// there, and the pushed frame becomes the panel's picture.
		f.click(tt, "remote computer window picker")
		if !f.hasText(tt, "Studio Host · 设计稿") || !f.hasText(tt, "Studio Host · 终端") {
			t.Fatalf("the picker does not draw the host's window names: %v", f.texts(tt))
		}
		f.click(tt, "remote computer window 21")
		waitFor(t, "computer.watch through the rendered inspector", 10*time.Second, func() bool {
			return len(f.backend.watchCalls()) >= 1
		})
		waitFor(t, "the computer watch reply", 10*time.Second, func() bool {
			var watching bool
			f.do(func() { watching = f.app.computer.remote.watching })
			return watching
		})
		f.backend.setFrames(remote.ComputerFrame{
			Seq: 7, Width: 200, Height: 120, AtMS: 1,
			MediaType: remote.ComputerMediaJPEG, Data: renderComputerJPEG(t, 200, 120),
		})
		f.server.Publish()
		f.waitPicture(7, 200, 120)

		tt = f.inspectorTester()
		mirror, ok := f.find(tt, "remote computer mirror")
		if !ok {
			t.Fatalf("the rendered remote Computer panel drew no mirror: %v", f.texts(tt))
		}
		if !f.hasText(tt, "实时") {
			t.Fatalf("the rendered remote Computer mirror has no live badge: %v", f.texts(tt))
		}
		var st remoteComputerState
		f.do(func() { st = f.app.computer.remote })
		if st.bitmap == nil || st.pictureSeq != 7 || st.frameW != 200 || st.frameH != 120 {
			t.Fatalf("the pushed host frame did not become the panel's picture: bitmap=%v seq=%d %dx%d",
				st.bitmap != nil, st.pictureSeq, st.frameW, st.frameH)
		}
		img := tt.Image()
		assertFrameNotBlank(t, img, "remote-computer")
		if regionUniform(img, mirror) {
			t.Fatalf("the mirror region %+v is a flat colour: the host picture did not render", mirror)
		}
		captureFramePNG(t, outDir, "remote-computer.png", tt)
	})

	t.Run("shell", func(t *testing.T) {
		f := newRemotePanelTestFixture(t)
		f.backend.setShell(connectedShell())
		f.backend.startShellVT(t)
		f.online()

		tt := f.shellTree()
		f.openRemoteShell(tt) // this frames the entry, opens the drawer, and waits for the host's screen
		f.backend.vtFeed("$ whoami\r\nstudio\r\n$ ")
		f.waitRemoteShellVT(tt, "the host's screen in the rendered drawer", func() bool {
			vt := f.app.shell.remote.vt
			return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), "whoami")
		})
		f.ui.do(t, tt.Frame)
		if _, ok := tt.Find("Terminal"); !ok {
			t.Fatalf("the rendered remote Shell drawer draws no terminal: %q", tt.Texts())
		}
		for _, want := range []string{"studio", "/work"} {
			if !tt.HasText(want) {
				t.Fatalf("the rendered remote Shell drawer does not show %q: %q", want, tt.Texts())
			}
		}
		captureRenderEvidence(t, outDir, "remote-shell.png", tt)
	})

	for _, tc := range []struct {
		name string
		tab  inspectorTab
		file string
	}{
		{"git offline", inspectorGit, "remote-git-offline.png"},
		{"files offline", inspectorFiles, "remote-files-offline.png"},
		{"terminal offline", inspectorTerminal, "remote-terminal-offline.png"},
		{"computer offline", inspectorComputer, "remote-computer-offline.png"},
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

// renderComputerJPEG encodes one two-axis gradient as a complete JPEG frame,
// so the mirror's pixels vary visibly and a failed draw is distinguishable
// from a drawn picture.
func renderComputerJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(20 + 200*x/max(1, w-1)),
				G: uint8(40 + 150*y/max(1, h-1)),
				B: uint8(90 + 80*(x+y)/max(1, w+h)),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode the fixture computer frame: %v", err)
	}
	return buf.Bytes()
}
