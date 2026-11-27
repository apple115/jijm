package app

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/remote"
)

// A paragraph containing only a link has the same plain text label as its
// inline link. Click its text at the leading edge, not the full paragraph's
// center (Tester.Find returns the paragraph first).
func clickImageLink(tt *ui.Tester) error {
	r, ok := tt.Find("查看")
	if !ok {
		return errors.New("image link text absent")
	}
	tt.ClickAt(r.X+10, r.Y+r.H/2)
	return nil
}

func imageLinkTester(t *testing.T, dir, text string) (*App, *ui.Tester, chan func()) {
	t.Helper()
	a := New("")
	a.projects = []Project{{ID: "p1", Path: dir}}
	a.chats[0].meta.ProjectID = "p1"
	a.chat = []ChatItem{{ID: "as:link", Kind: ChatAssistant, Text: text}}
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	return a, tt, posted
}

func TestMarkdownOrdinaryImageLinkClick(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot with space.png", 800, 600)
	cases := []struct{ name, dest string }{
		{"absolute", "<" + path + ">"},
		{"relative", "<shot with space.png>"},
		{"encoded", "shot%20with%20space.png"},
		{"title", "<shot with space.png> \"picture title\""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, posted := imageLinkTester(t, dir, "[查看]("+tc.dest+")")
			if err := clickImageLink(tt); err != nil {
				t.Fatal(err)
			}
			if !a.imagePreview.open || !a.imagePreview.loading {
				r, _ := tt.Find("查看")
				t.Fatalf("click did not show loading overlay: preview=%+v rect=%+v texts=%q", a.imagePreview, r, tt.Texts())
			}
			nextPost(t, posted)
			tt.Frame()
			if !a.imagePreview.open || a.imagePreview.src == nil || a.imagePreview.loading {
				t.Fatalf("preview = %+v", a.imagePreview)
			}
			if _, ok := tt.Find("image preview " + path); !ok {
				t.Fatal("decoded preview not rendered")
			}
			if len(tt.OpenedURLs()) != 0 {
				t.Fatalf("image sent to system: %v", tt.OpenedURLs())
			}
			if a.chatImageCache[path].src != a.imagePreview.src {
				t.Fatal("link did not populate shared image cache")
			}
		})
	}
}

func TestMarkdownImageLinkOpensLargePNG(t *testing.T) {
	root := t.TempDir()
	path := writeTestPNG(t, root, "large.png", 1200, 800)
	a, tt, posted := imageLinkTester(t, root, "[查看]("+path+")")
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)
	tt.Frame()
	if !a.imagePreview.open || a.imagePreview.src == nil {
		t.Fatal("large PNG did not open")
	}
}

func TestMarkdownNonImageLinksKeepDefaultBehavior(t *testing.T) {
	_, tt, _ := imageLinkTester(t, t.TempDir(), "[网页](https://example.com/a.png) [邮件](mailto:test@example.com) [文件](notes.txt) [脚本](javascript:alert) [远程文件](file://other/a.png)")
	for _, label := range []string{"网页", "邮件", "文件", "脚本", "远程文件"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	got := tt.OpenedURLs()
	if len(got) != 2 || got[0] != "https://example.com/a.png" || got[1] != "mailto:test@example.com" {
		t.Fatalf("opened URLs = %v", got)
	}
}

func TestMarkdownImageFileURLAndHomeOpenPreview(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "pic.png", 32, 24)
	for _, tc := range []struct {
		name, dest string
	}{
		{"file_triple", "file://" + path},
		{"file_localhost", "file://localhost" + path},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, posted := imageLinkTester(t, t.TempDir(), "[查看](<"+tc.dest+">)")
			if err := clickImageLink(tt); err != nil {
				t.Fatal(err)
			}
			nextPost(t, posted)
			tt.Frame()
			if !a.imagePreview.open || a.imagePreview.src == nil || a.imagePreview.loading {
				t.Fatalf("file url preview failed: %+v", a.imagePreview)
			}
			if _, ok := tt.Find("image preview " + path); !ok {
				t.Fatalf("preview label missing: %q", tt.Texts())
			}
		})
	}
	for _, bad := range []string{"file://other/a.png", "~user/a.png"} {
		if got, ok := imageLinkPath(bad); ok {
			t.Fatalf("imageLinkPath accepted %q -> %q", bad, got)
		}
	}
}

func TestMarkdownHeadingLinkStillScrolls(t *testing.T) {
	text := "前往 [跳到目标](#target)\n\n" + strings.Repeat("paragraph\n\n", 15) + "## Target\n\nend"
	a := New("")
	tt := ui.NewTester(func(c *ui.Context) { ui.Scroll(c).Fill().Children(func() { a.chatMarkdown(c, text) }) }, 500, 220)
	tt.Frame()
	before, _ := tt.Find("Target")
	if err := tt.Click("跳到目标"); err != nil {
		t.Fatal(err)
	}
	after, ok := tt.Find("Target")
	if !ok || after.Y >= before.Y || after.Y < 0 || after.Y > 220 {
		t.Fatalf("heading did not scroll: before=%+v after=%+v", before, after)
	}
}

func TestImageLinkDecodeRunsInBackgroundAndUsesCache(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 30, 20)
	a, tt, posted := imageLinkTester(t, dir, "[查看](shot.png)")
	uiID := currentGoroutineID()
	old := decodePicture
	var calls atomic.Int32
	var onUI atomic.Bool
	decodePicture = func(data []byte) (ui.ImageSource, error) {
		calls.Add(1)
		if currentGoroutineID() == uiID {
			onUI.Store(true)
		}
		return old(data)
	}
	defer func() { decodePicture = old }()
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)
	tt.Frame()
	if onUI.Load() || calls.Load() != 1 {
		t.Fatalf("calls=%d onUI=%v", calls.Load(), onUI.Load())
	}
	first := a.imagePreview.src
	tt.Key(0, ui.KeyEscape)
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)
	tt.Frame()
	if calls.Load() != 1 || a.imagePreview.src != first || a.chatImageCache[path].src != first {
		t.Fatal("unchanged picture decoded again")
	}
}

func TestImageLinkFailureFeedback(t *testing.T) {
	for _, kind := range []string{"missing", "corrupt", "bytes", "pixels"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "shot.png")
			want := "图片不存在"
			switch kind {
			case "corrupt":
				os.WriteFile(path, []byte("broken PNG"), 0o600)
				want = "无法解码图片"
			case "bytes":
				os.WriteFile(path, nil, 0o600)
				os.Truncate(path, maxImageBytes+1)
				want = errImageLarge.Error()
			case "pixels":
				os.WriteFile(path, hugePNGHeader(t, 20000, 20000), 0o600)
				want = errImagePixels.Error()
			}
			a, tt, posted := imageLinkTester(t, dir, "[查看](shot.png)")
			if err := clickImageLink(tt); err != nil {
				t.Fatal(err)
			}
			nextPost(t, posted)
			tt.Frame()
			if a.imagePreview.open || !strings.Contains(strings.Join(tt.Texts(), " "), want) {
				t.Fatalf("failure %s: open=%v texts=%q", want, a.imagePreview.open, tt.Texts())
			}
		})
	}
}

func TestImageLinkLateLoadDoesNotReopenOrReplace(t *testing.T) {
	for _, action := range []string{"close", "picture", "chat", "project"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			writeTestPNG(t, dir, "shot.png", 30, 20)
			a, tt, posted := imageLinkTester(t, dir, "[查看](shot.png)")
			if err := clickImageLink(tt); err != nil {
				t.Fatal(err)
			}
			var other ui.ImageSource
			switch action {
			case "close":
				tt.Key(0, ui.KeyEscape)
			case "picture":
				other = decodeTestSource(t)
				a.openImagePreview(other, "other")
			case "chat":
				otherChat := newChatState("other", "")
				a.chats = append(a.chats, otherChat)
				a.loadActiveMirror(otherChat)
			case "project":
				a.projects[0].Path = t.TempDir()
			}
			nextPost(t, posted)
			tt.Frame()
			if action == "picture" {
				if a.imagePreview.src != other {
					t.Fatal("late load replaced newer picture")
				}
			} else if a.imagePreview.open {
				t.Fatal("late load reopened preview")
			}
		})
	}
}

func TestImageLinkRemoteSuccessUsesMachineAndRelativeDirectory(t *testing.T) {
	a, tt, posted := imageLinkTester(t, "/srv/project with space", "[查看](<shot with space.png>)")
	a.projects[0].Machine = "box"
	fake := &fakeFilesRPC{execRes: okExec(base64.StdEncoding.EncodeToString(pngBytes(t)))}
	a.files.rpc = fake
	tt.Frame()
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)
	tt.Frame()
	if !a.imagePreview.open || a.imagePreview.src == nil {
		t.Fatalf("remote preview absent: %+v", a.imagePreview)
	}
	if len(fake.execSpecs) != 1 {
		t.Fatalf("remote calls = %+v", fake.execSpecs)
	}
	spec := fake.execSpecs[0]
	if spec.On != "box" || spec.Line != "" || len(spec.Argv) != 2 || spec.Argv[0] != "base64" || spec.Argv[1] != "/srv/project with space/shot with space.png" {
		t.Fatalf("wrong remote request: %+v", spec)
	}
	if _, ok := a.chatImageCache[imageLinkCacheKey("box", spec.Argv[1])]; !ok {
		t.Fatal("remote cache lacks machine identity")
	}
}

func TestImageLinkUnknownProjectDoesNotReadLocal(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 10, 10)
	a, tt, _ := imageLinkTester(t, dir, "[查看]("+path+")")
	a.projects = nil
	tt.Frame()
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
	if a.imagePreview.open || !strings.Contains(strings.Join(tt.Texts(), " "), "无法确定图片所在机器") {
		t.Fatalf("unresolved project fell back locally: %+v %q", a.imagePreview, tt.Texts())
	}
}

func TestImageLinkRemoteNeverReadsLocalNamesake(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 30, 20)
	a, tt, posted := imageLinkTester(t, dir, "[查看]("+path+")")
	a.projects[0].Machine = "box"
	// Even a populated local cache cannot answer a remote request.
	a.putChatImageCache(path, chatImageEntry{src: decodeTestSource(t), at: time.Now()})
	fake := &fakeFilesRPC{execErr: errors.New("offline test machine")}
	a.files.rpc = fake
	tt.Frame()
	if err := clickImageLink(tt); err != nil {
		t.Fatal(err)
	}
	nextPost(t, posted)
	tt.Frame()
	if a.imagePreview.open || len(fake.execSpecs) != 1 || fake.execSpecs[0].On != "box" {
		t.Fatalf("remote origin ignored: preview=%+v requests=%+v", a.imagePreview, fake.execSpecs)
	}
	if !strings.Contains(strings.Join(tt.Texts(), " "), "offline test machine") {
		t.Fatalf("missing remote error: %q", tt.Texts())
	}
}

type chatFileImageTestBackend struct {
	*remoteGitFilesTestBackend
	mu    sync.Mutex
	calls []string
	res   remote.ChatFileResult
	err   error
}

func (b *chatFileImageTestBackend) ChatFile(_, refPath string) (remote.ChatFileResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, refPath)
	return b.res, b.err
}

func TestImageLinkPairedRemoteChatFileAndFallback(t *testing.T) {
	// 1. Host implementing chat.file answers direct chat.file RPC (including outside-project/file:// paths).
	t.Run("chat_file_rpc", func(t *testing.T) {
		hostSvc := mustOpenLocalDocs(t, t.TempDir())
		device, err := remote.NewDevice("Mac client")
		if err != nil {
			t.Fatalf("NewDevice: %v", err)
		}
		base := newRemoteGitFilesTestBackend(hostSvc)
		backend := &chatFileImageTestBackend{
			remoteGitFilesTestBackend: base,
			res: remote.ChatFileResult{
				Path:           "/outside/shot.png",
				Binary:         true,
				ImageMediaType: "image/png",
				ImageData:      pngBytes(t),
			},
		}
		srv, certPEM := startRemoteGitFilesTestServer(t, hostSvc, backend, device, "127.0.0.1:0", 0)
		uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

		clientSvc := mustOpenLocalDocs(t, t.TempDir())
		adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

		mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
			ReconcileEvery: time.Hour,
			DialTimeout:    250 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		if err := mgr.start(ctx); err != nil {
			cancel()
			t.Fatalf("manager start: %v", err)
		}
		if _, err := mgr.addHost(uri); err != nil {
			cancel()
			mgr.stop()
			t.Fatalf("addHost: %v", err)
		}
		a := New("")
		loop := newTestUILoop(a)
		a.runCtx = ctx
		a.localDocs = clientSvc
		a.remoteHosts = mgr
		c := &chatState{meta: Chat{
			ID: remoteGitFilesChatID, Title: "remote", ProjectID: remoteGitFilesProjectID,
			HostID: hostSvc.DeviceID(), Host: "host",
		}}
		a.chats = []*chatState{c}
		a.activeChatID = remoteGitFilesChatID
		a.projects = []Project{{ID: remoteGitFilesProjectID, Name: "Work", HostID: hostSvc.DeviceID(), Path: "/host/work"}}
		a.projectsLoaded = true
		a.files.rpc = &forbiddenFilesRPC{t: t}
		t.Cleanup(func() {
			loop.do(t, func() { a.stopRemoteChatLinks() })
			cancel()
			mgr.stop()
			loop.stop()
		})

		loop.do(t, func() { a.syncRemoteChatLink() })
		waitFor(t, "remote chat link online", 10*time.Second, func() bool {
			var online bool
			loop.do(t, func() {
				l := a.remoteChatLink()
				online = l != nil && l.State() == remoteChatOnline
			})
			return online
		})

		var origin chatFileOrigin
		loop.do(t, func() {
			origin = a.chatFileOriginFor(a.active())
			a.openChatImageLinkFrom("/outside/shot.png", origin)
		})
		waitFor(t, "chat.file image preview ready", 10*time.Second, func() bool {
			var done bool
			loop.do(t, func() {
				done = a.imagePreview.open && !a.imagePreview.loading && a.imagePreview.src != nil
			})
			return done
		})
		backend.mu.Lock()
		calls := append([]string(nil), backend.calls...)
		backend.mu.Unlock()
		if len(calls) != 1 || calls[0] != "/outside/shot.png" {
			t.Fatalf("chat.file calls = %+v, want [/outside/shot.png]", calls)
		}
		if reads := base.readRequests(); len(reads) != 0 {
			t.Fatalf("unexpected files.read fallback calls = %+v", reads)
		}
	})

	// 2. Legacy host without ChatFileBackend returns unsupported, so image link falls back to files.read.
	t.Run("unsupported_fallback_files_read", func(t *testing.T) {
		f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
		f.backend.setFilesRead("shot.png", remote.FilesReadResult{
			Path:           "shot.png",
			Binary:         true,
			ImageMediaType: "image/png",
			ImageData:      pngBytes(t),
		})
		f.online()
		f.ui.do(t, func() {
			f.app.projects = []Project{{
				ID: remoteGitFilesProjectID, Name: "Work",
				HostID: f.hostSvc.DeviceID(), Path: "/host/work",
			}}
			f.app.projectsLoaded = true
			f.app.files.rpc = &forbiddenFilesRPC{t: t}
			origin := f.app.chatFileOriginFor(f.app.active())
			f.app.openChatImageLinkFrom("shot.png", origin)
		})
		waitFor(t, "files.read image preview ready", 10*time.Second, func() bool {
			var done bool
			f.ui.do(t, func() {
				done = f.app.imagePreview.open && !f.app.imagePreview.loading && f.app.imagePreview.src != nil
			})
			return done
		})
		reads := f.backend.readRequests()
		if len(reads) != 1 || reads[0].Path != "shot.png" {
			t.Fatalf("files.read calls = %+v, want shot.png", reads)
		}
	})
}
