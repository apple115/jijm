package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// TestRemoteGitPanelWaitsForOnlineAndReloadsOnce pins the link rules: a
// panel opened while the link is still connecting issues no host read and
// shows no data, a link that comes online reads once, and a link that drops
// and returns clears the claim and reads once more — never on a timer.
func TestRemoteGitPanelWaitsForOnlineAndReloadsOnce(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "host-main"})

	// Opening the panel while the link is still connecting must not reach
	// the host, and nothing may claim to be the host's data yet.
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

	// The link comes online: one read fills the panel.
	f.waitOnline()
	f.ui.do(t, func() { f.app.syncRemotePanels() })
	f.waitGit("the host's status after the link came online", func(a *App) bool {
		return a.git.data.Status.Branch == "host-main"
	})
	if calls := f.backend.statusRequests(); len(calls) != 1 {
		t.Fatalf("git.status after connecting = %d calls, want one", len(calls))
	}

	// The link drops: the host's rows leave instead of reading as live.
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

	// The link returns: exactly one reload, even across two frames.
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

// TestRemoteFilesPanelWaitsForOnlineAndReloadsOnce is the Files half of the
// same link rules.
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

// TestRemoteGitPanelFollowsLinkThroughFrameLifecycle pins the production
// path. While the link is offline the inspector draws the host-unavailable
// state and returns before the Git view, so the panel's own sync never runs;
// only the frame lifecycle can see the drop. It must clear the host's rows
// then, and read once more when the host returns.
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

	// The link drops while the Git view cannot draw. The lifecycle must
	// still drop the host's rows so nothing claims to be live.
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

	// The host comes back with a new commit: exactly one read, new rows.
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

// TestRemoteFilesPanelFollowsLinkThroughFrameLifecycle is the Files half:
// the listing must leave while the link is offline and come back once, even
// though the Files view never draws under the inspector's offline state.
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

// TestLocalChatKeepsLocalPanels guards the other direction: with a live
// remote link in the app, a local chat's Git and Files still read through
// the machine client and never touch the host's link RPCs.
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
	f.ui.do(t, func() { targetKey = f.app.files.req.target.key })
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

// TestRemoteGitPanelIsReadOnly pins the old-host ruling: a host whose hello
// predates git.write reads status, patches and the whole working tree, and
// every write path refuses through its CanWrite capability even when a local
// project and machine client would otherwise let it run. The panel says so
// and drops the controls it cannot honour.
func TestRemoteGitPanelIsReadOnly(t *testing.T) {
	f := newRemoteGitFilesTestFixtureHostAPI(t, "127.0.0.1:0", host.HostWriteAPIVersion-1)
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch: "host-main",
		Entries: []remote.GitEntry{
			{X: "M", Y: " ", Path: "src/app.go"},
		},
	})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadGit()
	})
	f.waitGit("the host's status", func(a *App) bool {
		return a.git.data.Status.Branch == "host-main"
	})

	probe := &remoteGuardExec{}
	var ran bool
	var mu sync.Mutex
	var canWrite bool
	f.ui.do(t, func() {
		// A local project and client make the write path runnable on its
		// own; only the target host's capability may refuse it.
		f.app.projects = append(f.app.projects, Project{
			ID: "localp", Name: "local", Path: t.TempDir(), Machine: f.clientSvc.DeviceID(),
		})
		f.app.selectedProjectID = "localp"
		f.app.execOverride = probe
		canWrite = f.app.gitCanWrite()
		f.app.runGitWrite(host.WriteOp{Kind: host.WriteStageAll}, func(context.Context, *git.Repo) error {
			mu.Lock()
			ran = true
			mu.Unlock()
			return nil
		}, false, nil)
	})
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	wrote := ran
	mu.Unlock()
	if canWrite {
		t.Fatal("a remote Git target reports CanWrite true")
	}
	if wrote {
		t.Fatal("a remote Git tab ran a write")
	}
	if probe.calls() != 0 {
		t.Fatalf("a remote Git tab ran %d machine commands, want none", probe.calls())
	}

	// The whole-tree read has an RPC now, so it is a read the remote panel
	// may take; only writes stay gated.
	f.ui.do(t, func() { f.app.selectGitAll() })
	var allChanges bool
	f.ui.do(t, func() { allChanges = f.app.git.allChanges })
	if !allChanges {
		t.Fatal("a remote Git panel refused the whole-tree read")
	}

	// The header explains the state and hides the controls that cannot run.
	// The panel is drawn directly: the inspector's host-tab gate belongs to
	// the shell worker and is tested with the other host-bound tabs.
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().FillHeight().Children(func() {
			f.app.gitPanelHeader(c)
			f.app.gitPanelBody(c)
		})
	}, 700, 900)
	tt.Frame()
	for _, name := range []string{"git sync", "open git review", "commit staged changes"} {
		if _, ok := tt.Find(name); ok {
			t.Errorf("remote Git shows %q, want it hidden", name)
		}
	}
	if !tt.HasText("远端只读") {
		t.Errorf("remote Git does not say it is read-only: %q", tt.Texts())
	}
}

// TestRemoteFilesPanelIsReadOnly pins the Files ruling for an old host: its
// listing has no search or write affordance, and the header says the files
// are the host's and read-only.
func TestRemoteFilesPanelIsReadOnly(t *testing.T) {
	f := newRemoteGitFilesTestFixtureHostAPI(t, "127.0.0.1:0", host.HostWriteAPIVersion-1)
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "main.go", Path: "main.go"},
	}})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadFiles()
	})
	f.waitFiles("the host's root listing", func(a *App) bool {
		return len(a.files.data.entries) == 1
	})

	tt := ui.NewTester(f.app.filesPanelView, 700, 900)
	tt.Frame()
	if _, ok := tt.Find("files search field"); ok {
		t.Error("remote Files shows a search field, want it hidden")
	}
	if !tt.HasText("远端只读") {
		t.Errorf("remote Files does not say it is read-only: %q", tt.Texts())
	}
}

// remoteCommitForGuard builds a log row the read-only probe can select.
func remoteCommitForGuard(hash string) git.Commit {
	return git.Commit{Hash: hash, Short: hash[:4], Subject: "probe"}
}

// remoteGuardExec answers the git commands a local panel would run and
// counts every machine call, so a refusal and a run are distinguishable.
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

// remoteGuardFiles is the local Files client stand-in: it answers the
// machine RPCs and counts them.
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
