package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

// forbiddenFilesRPC fails the test if the Files panel reads this machine
// while a remote origin should have used the host link.
type forbiddenFilesRPC struct{ t *testing.T }

func (f *forbiddenFilesRPC) Exec(context.Context, hc.ExecSpec) (hc.ExecResult, error) {
	f.t.Error("remote file navigation ran machine.exec on this machine")
	return hc.ExecResult{}, nil
}

func (f *forbiddenFilesRPC) FileRead(context.Context, string, string) (string, error) {
	f.t.Error("remote file navigation read a file on this machine")
	return "", nil
}

// TestChatFileOriginRemoteHost pins the three origins: a paired host project
// is the remote Files source, a local project stays local, and a legacy
// hc-machine project keeps its machine.
func TestChatFileOriginRemoteHost(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	hostID := "cccccccccccccccc"
	writeTestHost(t, svc, hostID, "workspace")
	a := New("")
	a.localDocs = svc
	a.projects = []Project{
		{ID: "p1", Name: "Work", HostID: hostID, Path: "/home/u/Work"},
		{ID: "p2", Name: "Local", Path: "/srv/local"},
		{ID: "p3", Name: "Legacy", Machine: "box", Path: "/srv/box"},
	}

	remoteChat := &chatState{meta: Chat{ID: "c1", ProjectID: "p1", HostID: hostID, Host: "workspace"}}
	origin := a.chatFileOriginFor(remoteChat)
	wantKey := "remote:c1\x00p1"
	if origin.Err != "" || origin.Target.Key != wantKey ||
		origin.Target.Root != remoteFilesRoot || origin.Target.On != "workspace" {
		t.Fatalf("remote origin = %+v, want key %q root %q on workspace", origin, wantKey, remoteFilesRoot)
	}

	localChat := &chatState{meta: Chat{ID: "c2", ProjectID: "p2"}}
	origin = a.chatFileOriginFor(localChat)
	if origin.Target.Key != "chat:c2" || origin.Target.Root != "/srv/local" || origin.Target.On != "" {
		t.Fatalf("local origin = %+v", origin)
	}

	legacyChat := &chatState{meta: Chat{ID: "c3", ProjectID: "p3", HostID: hostID, Host: "workspace"}}
	origin = a.chatFileOriginFor(legacyChat)
	if origin.Target.On != "box" || origin.Target.Root != "/srv/box" {
		t.Fatalf("legacy hc-machine origin = %+v", origin)
	}
}

func TestRemoteChatFileRel(t *testing.T) {
	const root = "/home/u/Work"
	for _, tc := range []struct {
		ref, want string
		ok        bool
	}{
		{"src/main.go", "src/main.go", true},
		{"/home/u/Work/src/main.go", "src/main.go", true},
		{"/home/u/Work", ".", true},
		{"../outside.go", "", false},
		{"/etc/passwd", "", false},
		{"src/../../outside.go", "", false},
	} {
		rel, ok := remoteChatFileRel(root, tc.ref)
		if ok != tc.ok || rel != tc.want {
			t.Errorf("remoteChatFileRel(%q) = %q, %v; want %q, %v", tc.ref, rel, ok, tc.want, tc.ok)
		}
	}
	if _, ok := remoteChatFileRel("", "a.go"); ok {
		t.Fatal("a project without an absolute path resolved a remote ref")
	}
}

func TestOpenChatFileOutsideRemoteProjectIsRefused(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	hostID := "cccccccccccccccc"
	writeTestHost(t, svc, hostID, "workspace")
	a := New("")
	a.localDocs = svc
	a.projects = []Project{{ID: "p1", Name: "Work", HostID: hostID, Path: "/home/u/Work"}}
	c := &chatState{meta: Chat{ID: "c1", ProjectID: "p1", HostID: hostID, Host: "workspace"}}
	a.chats = []*chatState{c}
	a.activeChatID = "c1"
	a.chat = c.items
	a.files.rpc = &forbiddenFilesRPC{t: t}

	origin := a.chatFileOriginFor(c)
	a.openChatFile(origin, chatFileRef{Path: "/etc/passwd"}, nil)

	if !hasNotice(a, "文件在项目外，无法在 host 上打开") {
		t.Fatalf("notices = %+v, want the outside-project refusal", a.notices)
	}
	if a.files.req.file != "" || a.files.req.dir != "" || a.git.open {
		t.Fatalf("a refused remote file opened something: req=%+v git=%v", a.files.req, a.git.open)
	}
}

func TestOpenChatFileRemoteOfflineShowsInFilesPanel(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	hostID := "cccccccccccccccc"
	writeTestHost(t, svc, hostID, "workspace")
	a := New("")
	a.localDocs = svc
	a.projects = []Project{{ID: "p1", Name: "Work", HostID: hostID, Path: "/home/u/Work"}}
	c := &chatState{meta: Chat{ID: "c1", ProjectID: "p1", HostID: hostID, Host: "workspace"}}
	a.chats = []*chatState{c}
	a.activeChatID = "c1"
	a.chat = c.items
	a.files.rpc = &forbiddenFilesRPC{t: t}

	origin := a.chatFileOriginFor(c)
	a.openChatFile(origin, chatFileRef{Path: "src/main.go", Line: 4}, nil)

	if len(a.notices) != 0 {
		t.Fatalf("offline click raised a global notice: %+v", a.notices)
	}
	if !hostOfflineText(a.files.data.err) {
		t.Fatalf("files panel error = %q, want the host-offline reason in place", a.files.data.err)
	}
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatalf("offline click did not open the Files panel in place: git.open=%v tab=%v", a.git.open, a.inspector.tab)
	}
	if a.files.req.file != "" || a.files.req.dir != "" {
		t.Fatalf("offline click planted a request a reconnect could replay: %+v", a.files.req)
	}
}

// hostOfflineText accepts the offline reason in either UI language: the
// refusal uses i18n.T("Host offline", "host 离线"), and tests run under
// whichever language the harness picked.
func hostOfflineText(s string) bool {
	return strings.Contains(s, "Host offline") || strings.Contains(s, "host 离线")
}

func hasNotice(a *App, want string) bool {
	for _, n := range a.notices {
		if strings.Contains(n.text, want) {
			return true
		}
	}
	return false
}

// TestRemoteChatFileOpensOnHost is the host-bound chat's file jump: an
// absolute reference under the project path becomes project-relative, the
// read crosses the live link, the line jump survives, and no local read
// happens.
func TestRemoteChatFileOpensOnHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesRead("src/main.go", remote.FilesReadResult{
		Path: "src/main.go", Size: 20, Text: "package main\n",
	})
	f.online()

	f.ui.do(t, func() {
		f.app.projects = []Project{{
			ID: remoteGitFilesProjectID, Name: "Work",
			HostID: f.hostSvc.DeviceID(), Path: "/host/work",
		}}
		f.app.projectsLoaded = true
		f.app.files.rpc = &forbiddenFilesRPC{t: t}
	})
	var origin chatFileOrigin
	f.ui.do(t, func() { origin = f.app.chatFileOriginFor(f.app.active()) })
	if origin.Target.Key != "remote:"+remoteGitFilesChatID+"\x00"+remoteGitFilesProjectID {
		t.Fatalf("origin = %+v", origin)
	}

	f.ui.do(t, func() {
		f.app.openChatFile(origin, chatFileRef{Path: "/host/work/src/main.go", Line: 12}, nil)
	})
	f.waitFiles("the host file", func(a *App) bool {
		return a.files.data.file != "" && !a.files.loading
	})

	reads := f.backend.readRequests()
	if len(reads) != 1 || reads[0].ProjectID != remoteGitFilesProjectID ||
		reads[0].Path != "src/main.go" {
		t.Fatalf("files.read calls = %+v, want the project-relative path", reads)
	}
	var jumpPath string
	var jumpLine int
	f.ui.do(t, func() {
		jumpPath, jumpLine = f.app.files.workspace.jumpPath, f.app.files.workspace.jumpLine
	})
	if jumpLine != 12 || jumpPath != filepath.Join(remoteFilesRoot, "src/main.go") {
		t.Fatalf("jump = %q:%d", jumpPath, jumpLine)
	}
	if data := f.filesData(); data.text != "package main\n" {
		t.Fatalf("file data = %+v", data)
	}
}

// TestRemoteChatFileDirectoryFallsBackToListing proves a path without a
// trailing slash that turns out to be a directory lists it instead of
// reporting an error, like the local flow.
func TestRemoteChatFileDirectoryFallsBackToListing(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.panelMu.Lock()
	f.backend.readErr["src"] = remote.ErrFileNotRegular
	f.backend.lists["src"] = remote.FilesListResult{Path: "src", Entries: []remote.FileEntry{
		{Name: "main.go", Path: "src/main.go"},
	}}
	f.backend.panelMu.Unlock()
	f.online()
	f.ui.do(t, func() {
		f.app.projects = []Project{{
			ID: remoteGitFilesProjectID, Name: "Work",
			HostID: f.hostSvc.DeviceID(), Path: "/host/work",
		}}
		f.app.projectsLoaded = true
		f.app.files.rpc = &forbiddenFilesRPC{t: t}
	})
	var origin chatFileOrigin
	f.ui.do(t, func() { origin = f.app.chatFileOriginFor(f.app.active()) })

	f.ui.do(t, func() { f.app.openChatFile(origin, chatFileRef{Path: "src"}, nil) })
	f.waitFiles("the host directory listing", func(a *App) bool {
		return len(a.files.data.entries) == 1 && !a.files.loading
	})
	if got := f.filesData(); got.entries[0].Name != "main.go" {
		t.Fatalf("listing = %+v", got)
	}
	lists := f.backend.listRequests()
	if len(lists) != 1 || lists[0].Dir != "src" {
		t.Fatalf("files.list calls = %+v, want src", lists)
	}
}

func TestRemoteChatFileDiffFollowsTheHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() {
		f.app.projects = []Project{{
			ID: remoteGitFilesProjectID, Name: "Work",
			HostID: f.hostSvc.DeviceID(), Path: "/host/work",
		}}
		f.app.projectsLoaded = true
		f.app.files.rpc = &forbiddenFilesRPC{t: t}
	})
	var origin chatFileOrigin
	f.ui.do(t, func() { origin = f.app.chatFileOriginFor(f.app.active()) })

	var noticesBefore int
	f.ui.do(t, func() {
		noticesBefore = len(f.app.notices)
		f.app.openChatFile(origin, chatFileRef{Path: "README.md"}, &chatFileDiffRequest{
			patch: "@@ -1 +1 @@\n-a\n+b\n", added: 1, deleted: 1,
		})
	})
	if got := f.filesData(); got.diff != nil {
		t.Fatalf("an offline diff installed %+v", got.diff)
	}
	var noticesAfter int
	var panelOpen bool
	var tab inspectorTab
	f.ui.do(t, func() {
		noticesAfter = len(f.app.notices)
		panelOpen, tab = f.app.git.open, f.app.inspector.tab
	})
	if noticesAfter != noticesBefore {
		t.Fatalf("offline diff raised a global notice: before=%d after=%d", noticesBefore, noticesAfter)
	}
	if errText := f.filesData().err; !hostOfflineText(errText) {
		t.Fatalf("offline diff files error = %q, want the host-offline reason in place", errText)
	}
	if !panelOpen || tab != inspectorFiles {
		t.Fatalf("offline diff did not open the Files panel in place: git.open=%v tab=%v", panelOpen, tab)
	}

	f.online()
	f.ui.do(t, func() {
		f.app.openChatFile(origin, chatFileRef{Path: "README.md"}, &chatFileDiffRequest{
			patch: "@@ -1 +1 @@\n-a\n+b\n", added: 1, deleted: 1,
		})
	})
	f.waitFiles("the host diff page", func(a *App) bool {
		return a.files.data.diff != nil && !a.files.loading
	})
	data := f.filesData()
	if data.err != "" || data.diff == nil || !data.diff.counted {
		t.Fatalf("diff data = %+v", data)
	}
	if data.diff.added != 1 || data.diff.deleted != 1 || !strings.Contains(data.diff.patch.Work.Text, "+b") {
		t.Fatalf("diff = %+v", data.diff)
	}
	if reads := f.backend.readRequests(); len(reads) != 0 {
		t.Fatalf("files.read calls = %+v, want none for a tool patch", reads)
	}
}
