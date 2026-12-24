package app

import (
	"context"
	"strings"
	"sync"
	"testing"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/remote"
)

func TestRemoteGitPanelWaitsForOnlineAndReloadsOnce(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "host-main"})

	f.ui.do(t, func() {
		f.app.syncRemoteChatLink()
		f.app.git.open = true
		f.app.loadGit()
	})
	if calls := f.backend.statusRequests(); len(calls) != 0 {
		t.Fatalf("git.status while connecting = %+v, want none", calls)
	}
	var loading bool
	var branch string
	var loaded bool
	f.ui.do(t, func() {
		loading, branch = f.app.git.loading, f.app.git.data.Status.Branch
		loaded = f.app.git.remote.loaded
	})
	if loading || branch != "" || loaded {
		t.Fatalf("connecting panel shows loading=%v branch=%q loaded=%v, want empty", loading, branch, loaded)
	}

	f.waitOnline()
	f.ui.do(t, func() { f.app.syncRemotePanels() })
	f.waitGit("the host's status after the link came online", func(a *App) bool {
		return a.git.data.Status.Branch == "host-main"
	})
	if calls := f.backend.statusRequests(); len(calls) != 1 {
		t.Fatalf("git.status after connecting = %d calls, want one", len(calls))
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncRemotePanels()
		loading, branch = f.app.git.loading, f.app.git.data.Status.Branch
	})
	if loading || branch != "" {
		t.Fatalf("offline panel shows loading=%v branch=%q, want empty", loading, branch)
	}
	if calls := f.backend.statusRequests(); len(calls) != 1 {
		t.Fatalf("git.status while offline = %d calls, want the earlier one only", len(calls))
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncRemotePanels()
		f.app.syncRemotePanels()
	})
	f.waitGit("the host's status after the link returned", func(a *App) bool {
		return a.git.data.Status.Branch == "host-main"
	})
	if calls := f.backend.statusRequests(); len(calls) != 2 {
		t.Fatalf("git.status after reconnecting = %d calls, want exactly one reload", len(calls))
	}
}

func TestRemoteFilesPanelWaitsForOnlineAndReloadsOnce(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "main.go", Path: "main.go"},
	}})

	f.ui.do(t, func() {
		f.app.syncRemoteChatLink()
		f.app.git.open = true
		f.app.loadFiles()
	})
	if calls := f.backend.listRequests(); len(calls) != 0 {
		t.Fatalf("files.list while connecting = %+v, want none", calls)
	}
	var loading bool
	var entries int
	var loaded bool
	f.ui.do(t, func() {
		loading, entries = f.app.files.loading, len(f.app.files.data.entries)
		loaded = f.app.files.remote.loaded
	})
	if loading || entries != 0 || loaded {
		t.Fatalf("connecting files panel shows loading=%v entries=%d loaded=%v, want empty", loading, entries, loaded)
	}

	f.waitOnline()
	f.ui.do(t, func() { f.app.syncRemotePanels() })
	f.waitFiles("the host's root after the link came online", func(a *App) bool {
		return len(a.files.data.entries) == 1
	})
	if calls := f.backend.listRequests(); len(calls) != 1 {
		t.Fatalf("files.list after connecting = %d calls, want one", len(calls))
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncRemotePanels()
		loading, entries = f.app.files.loading, len(f.app.files.data.entries)
	})
	if loading || entries != 0 {
		t.Fatalf("offline files panel shows loading=%v entries=%d, want empty", loading, entries)
	}
	if calls := f.backend.listRequests(); len(calls) != 1 {
		t.Fatalf("files.list while offline = %d calls, want the earlier one only", len(calls))
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncRemotePanels()
		f.app.syncRemotePanels()
	})
	f.waitFiles("the host's root after the link returned", func(a *App) bool {
		return len(a.files.data.entries) == 1
	})
	if calls := f.backend.listRequests(); len(calls) != 2 {
		t.Fatalf("files.list after reconnecting = %d calls, want exactly one reload", len(calls))
	}
}

func TestRemoteGitPanelFollowsLinkThroughFrameLifecycle(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "host-before"})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorGit
		f.app.syncHostPanelsForActive()
	})
	f.waitGit("the host's status through the frame lifecycle", func(a *App) bool {
		return a.git.data.Status.Branch == "host-before"
	})
	if calls := f.backend.statusRequests(); len(calls) != 1 {
		t.Fatalf("git.status after the first lifecycle = %d calls, want one", len(calls))
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncHostPanelsForActive()
	})
	var loading, loaded bool
	var branch string
	f.ui.do(t, func() {
		loading, loaded = f.app.git.loading, f.app.git.remote.loaded
		branch = f.app.git.data.Status.Branch
	})
	if loading || loaded || branch != "" {
		t.Fatalf("offline lifecycle kept the host's rows: loading=%v loaded=%v branch=%q", loading, loaded, branch)
	}
	if calls := f.backend.statusRequests(); len(calls) != 1 {
		t.Fatalf("git.status while offline = %d calls, want the earlier one only", len(calls))
	}

	f.backend.setGitStatus(remote.GitStatusResult{Branch: "host-after"})
	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncHostPanelsForActive()
		f.app.syncHostPanelsForActive()
	})
	f.waitGit("the host's new status after the link returned", func(a *App) bool {
		return a.git.data.Status.Branch == "host-after"
	})
	if calls := f.backend.statusRequests(); len(calls) != 2 {
		t.Fatalf("git.status after reconnecting = %d calls, want exactly one reload", len(calls))
	}
}

func TestRemoteFilesPanelFollowsLinkThroughFrameLifecycle(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "before.go", Path: "before.go"},
	}})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorFiles
		f.app.syncHostPanelsForActive()
	})
	f.waitFiles("the host's root through the frame lifecycle", func(a *App) bool {
		return len(a.files.data.entries) == 1 && a.files.data.entries[0].Name == "before.go"
	})
	if calls := f.backend.listRequests(); len(calls) != 1 {
		t.Fatalf("files.list after the first lifecycle = %d calls, want one", len(calls))
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncHostPanelsForActive()
	})
	var loading, loaded bool
	var entries int
	f.ui.do(t, func() {
		loading, loaded = f.app.files.loading, f.app.files.remote.loaded
		entries = len(f.app.files.data.entries)
	})
	if loading || loaded || entries != 0 {
		t.Fatalf("offline lifecycle kept the host's listing: loading=%v loaded=%v entries=%d", loading, loaded, entries)
	}
	if calls := f.backend.listRequests(); len(calls) != 1 {
		t.Fatalf("files.list while offline = %d calls, want the earlier one only", len(calls))
	}

	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "after.go", Path: "after.go"},
	}})
	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncHostPanelsForActive()
		f.app.syncHostPanelsForActive()
	})
	f.waitFiles("the host's new listing after the link returned", func(a *App) bool {
		return len(a.files.data.entries) == 1 && a.files.data.entries[0].Name == "after.go"
	})
	if calls := f.backend.listRequests(); len(calls) != 2 {
		t.Fatalf("files.list after reconnecting = %d calls, want exactly one reload", len(calls))
	}
}

func TestLocalChatKeepsLocalPanels(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "host-main"})
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "host.txt", Path: "host.txt"},
	}})

	localExec := &remoteGuardExec{}
	localFiles := &remoteGuardFiles{}
	dir := t.TempDir()
	var targetKey string
	f.ui.do(t, func() {
		f.app.projects = append(f.app.projects, Project{
			ID: "localp", Name: "local", Path: dir, Machine: f.clientSvc.DeviceID(),
		})
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: "localchat", Title: "local", ProjectID: "localp",
			HostID: f.clientSvc.DeviceID(),
		}})
		f.app.selectChat("localchat")
		f.app.selectedProjectID = "localp"
		f.app.execOverride = localExec
		f.app.files.rpc = localFiles
		f.app.git.open = true
		f.app.loadGit()
		f.app.loadFiles()
	})
	f.waitGit("the local repository's status", func(a *App) bool {
		return a.git.data.Status.Branch == "local-main"
	})
	f.ui.do(t, func() { targetKey = f.app.files.req.target.Key })
	if targetKey == "" || strings.HasPrefix(targetKey, "remote:") {
		t.Fatalf("local files target = %q, want the project's own target", targetKey)
	}
	if localExec.calls() == 0 || localFiles.calls() == 0 {
		t.Fatalf("local clients were not used: git=%d files=%d", localExec.calls(), localFiles.calls())
	}
	if calls := f.backend.statusRequests(); len(calls) != 0 {
		t.Fatalf("local chat called git.status on the host: %+v", calls)
	}
	if calls := f.backend.listRequests(); len(calls) != 0 {
		t.Fatalf("local chat called files.list on the host: %+v", calls)
	}
}

func remoteCommitForGuard(hash string) git.Commit {
	return git.Commit{Hash: hash, Short: hash[:4], Subject: "probe"}
}

type remoteGuardExec struct {
	mu   sync.Mutex
	n    int
	last hc.ExecSpec
}

func (e *remoteGuardExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	e.mu.Lock()
	e.n++
	e.last = spec
	e.mu.Unlock()
	line := strings.Join(spec.Argv, " ")
	code := int32(0)
	switch {
	case strings.Contains(line, " status "):
		return hc.ExecResult{Stdout: "## local-main\x00 M local.go\x00", Code: &code}, nil
	case strings.Contains(line, " diff --stat "):
		return hc.ExecResult{Stdout: " local.go | 1 +\n 1 file changed, 1 insertion(+)\n", Code: &code}, nil
	case strings.Contains(line, " log "):
		return hc.ExecResult{Stdout: "abc\x1fabc\x1fAda\x1f1700000000\x1flocal commit\n", Code: &code}, nil
	default:
		return hc.ExecResult{Code: &code}, nil
	}
}

func (e *remoteGuardExec) calls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.n
}

type remoteGuardFiles struct {
	mu sync.Mutex
	n  int
}

func (f *remoteGuardFiles) Exec(_ context.Context, _ hc.ExecSpec) (hc.ExecResult, error) {
	f.mu.Lock()
	f.n++
	f.mu.Unlock()
	code := int32(0)
	return hc.ExecResult{Code: &code}, nil
}

func (f *remoteGuardFiles) FileRead(_ context.Context, _, _ string) (string, error) {
	f.mu.Lock()
	f.n++
	f.mu.Unlock()
	return "", nil
}

func (f *remoteGuardFiles) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}
