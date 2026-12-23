package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	githubpkg "jijm/internal/github"
	"jijm/internal/remote"
)

func remoteGitHubWireSnapshot(login string) remote.GitHubSnapshotResult {
	return remote.GitHubSnapshotResult{
		ProjectID: remoteGitFilesProjectID,
		Repo: remote.GitHubRepo{
			Name: "repoA", Path: "/work/repoA", Remote: "o/repoA",
			HasRemote: true, Branch: "feat/gh",
		},
		Login: login,
		PR: &remote.GitHubPullRequest{
			Number: 12, Title: "Fix the thing", State: "OPEN", Author: "ada",
			URL: "https://github.com/o/repoA/pull/12", HeadRefName: "feat/gh",
			BaseRefName: "main", UpdatedAtMS: time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC).UnixMilli(),
		},
		Checks: []remote.GitHubCheck{{
			Name: "CI", State: "SUCCESS", Bucket: "pass", Event: "push",
			Workflow: "ci", Branch: "feat/gh", Link: "https://ci.example/1",
		}},
		Runs: []remote.GitHubRun{{
			ID: 99, Name: "CI", DisplayTitle: "Fix the thing", Branch: "feat/gh",
			Status: "completed", Conclusion: "success", Event: "push",
			CreatedAtMS: time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC).UnixMilli(),
			URL:         "https://github.com/o/repoA/actions/runs/99",
		}},
		Issues: []remote.GitHubIssue{{
			Number: 7, Title: "Crash on empty sync", URL: "https://github.com/o/repoA/issues/7",
			Labels: []string{"bug"}, Comments: 3,
			UpdatedAtMS: time.Date(2026, 11, 11, 8, 0, 0, 0, time.UTC).UnixMilli(),
		}},
		BranchPushed: true,
		PushChecked:  true,
	}
}

// waitGitHub polls one condition against the GitHub panel on the UI loop.
func (f *remoteGitFilesTestFixture) waitGitHub(what string, cond func(*App) bool) {
	f.t.Helper()
	waitFor(f.t, what, 10*time.Second, func() bool {
		var ok bool
		f.ui.do(f.t, func() { ok = cond(f.app) })
		return ok
	})
}

// openRemoteGitHub opens the GitHub tab for the fixture's remote chat and
// keeps it open. The fixture already names one host project.
func openRemoteGitHub(t *testing.T, f *remoteGitFilesTestFixture) {
	t.Helper()
	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGitHub
		f.app.git.open = true
		f.app.ensureGitHubLoaded()
	})
}

// TestRemoteGitHubPanelLoadsHostSnapshot is the remote GitHub contract: the
// host repository list decides the target, github.snapshot fills the existing
// panel data, and nothing is read from this machine's checkouts or gh.
func TestRemoteGitHubPanelLoadsHostSnapshot(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("octocat"))
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the host's snapshot", func(a *App) bool {
		return a.github.data.login == "octocat"
	})

	var data githubData
	var selected githubpkg.Repo
	var repos []githubpkg.Repo
	f.ui.do(t, func() {
		data, selected = f.app.github.data, f.app.github.selected
		repos = append([]githubpkg.Repo(nil), f.app.github.repos...)
	})
	if selected.Path != "/work/repoA" || selected.Remote.String() != "o/repoA" ||
		selected.Branch != "feat/gh" || !selected.HasRemote {
		t.Fatalf("selected = %+v, want the host-inspected repo", selected)
	}
	if len(repos) != 1 || repos[0].Path != "/work/repoA" {
		t.Fatalf("repos = %+v, want the host root's repository", repos)
	}
	if data.pr == nil || data.pr.Number != 12 || data.pr.Author != "ada" ||
		data.pr.UpdatedAt.UnixMilli() != time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("pr = %+v", data.pr)
	}
	if len(data.checks) != 1 || data.checks[0].Bucket != "pass" ||
		len(data.runs) != 1 || data.runs[0].CreatedAt.UnixMilli() !=
		time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC).UnixMilli() ||
		len(data.issues) != 1 || data.issues[0].Comments != 3 {
		t.Fatalf("sections = checks %+v runs %+v issues %+v", data.checks, data.runs, data.issues)
	}
	if !data.branchPushed || !data.pushChecked || data.errKind != githubErrNone {
		t.Fatalf("state = %+v", data)
	}
	if data.remoteHost != "host" {
		t.Fatalf("remote host = %q, want the chat's host", data.remoteHost)
	}

	calls := f.backend.snapshotRequests()
	if len(calls) != 1 || calls[0] != (remoteGitFilesSnapshotCall{ProjectID: remoteGitFilesProjectID, Repo: "/work/repoA"}) {
		t.Fatalf("github.snapshot calls = %+v", calls)
	}
	if repos := f.backend.reposRequests(); len(repos) != 1 || repos[0] != remoteGitFilesProjectID {
		t.Fatalf("git.repos calls = %+v", repos)
	}

	var recent []string
	var chatRepo map[string]string
	f.ui.do(t, func() { recent, chatRepo = f.app.cfg.GitHubRecent, f.app.cfg.GitHubChatRepo })
	if len(recent) != 0 || len(chatRepo) != 0 {
		t.Fatalf("host paths were persisted: recent=%+v chatRepo=%+v", recent, chatRepo)
	}
}

// TestRemoteGitHubPanelOfflineClearsAndReloadsOnce follows the panel's link
// rules: a dropped link clears the host's data and draws the offline state;
// a returning link reads the host once more.
func TestRemoteGitHubPanelOfflineClearsAndReloadsOnce(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("octocat"))
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the host's snapshot", func(a *App) bool {
		return a.github.data.login == "octocat"
	})

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncRemoteGitHubPanel()
	})
	var login, selected string
	var repos int
	var loading bool
	f.ui.do(t, func() {
		login, selected = f.app.github.data.login, f.app.github.selected.Path
		repos, loading = len(f.app.github.repos), f.app.github.loading
	})
	if login != "" || selected != "" || repos != 0 || loading {
		t.Fatalf("offline login=%q selected=%q repos=%d loading=%v, want all empty",
			login, selected, repos, loading)
	}
	if calls := f.backend.snapshotRequests(); len(calls) != 1 {
		t.Fatalf("github.snapshot while offline = %+v, want none new", calls)
	}

	tt := ui.NewTester(func() { f.app.githubPanelView() }, float32(400), float32(700))
	tt.Frame()
	if !tt.HasText("Host offline") || !tt.HasText("host") {
		t.Fatalf("offline state = %q, want the host named", tt.Texts())
	}
	if tt.HasText("~/Develop") || tt.HasText("仓库文件夹") {
		t.Fatalf("offline state mentions this machine: %q", tt.Texts())
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncRemoteGitHubPanel()
		f.app.syncRemoteGitHubPanel()
	})
	f.waitGitHub("the host's snapshot after the link returned", func(a *App) bool {
		return a.github.data.login == "octocat"
	})
	if calls := f.backend.snapshotRequests(); len(calls) != 2 {
		t.Fatalf("github.snapshot after reconnecting = %d calls, want one reload", len(calls))
	}
	if repos := f.backend.reposRequests(); len(repos) != 2 {
		t.Fatalf("git.repos after reconnecting = %d calls, want one reload", len(repos))
	}
}

// TestRemoteGitHubPanelLoadsBeforeClaimingNoRemote pins the first remote
// read: discovery names a repository but its remote is unknown until the
// snapshot lands, so the panel shows the loader, not "No GitHub remote".
func TestRemoteGitHubPanelLoadsBeforeClaimingNoRemote(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("octocat"))
	f.online()
	release := f.backend.holdGitHubSnapshot()
	openRemoteGitHub(t, f)
	waitFor(t, "the held github.snapshot", 10*time.Second, func() bool {
		return len(f.backend.snapshotRequests()) == 1
	})

	tt := ui.NewTester(func() { f.app.githubPanelView() }, float32(400), float32(700))
	tt.Frame()
	if !tt.HasText("Reading GitHub…") {
		t.Fatalf("first read = %q, want the loader", tt.Texts())
	}
	if tt.HasText("No GitHub remote") {
		t.Fatalf("first read claimed no remote before the host answered: %q", tt.Texts())
	}
	release()
	f.waitGitHub("the host's snapshot", func(a *App) bool {
		return a.github.data.login == "octocat"
	})
}

// TestRemoteGitHubPanelFallsBackWhenDiscoveryUnsupported covers an older host
// that cannot list a project's repositories: the panel asks github.snapshot
// for the project root instead of guessing a path.
func TestRemoteGitHubPanelFallsBackWhenDiscoveryUnsupported(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitReposErr(remote.ErrUnsupported)
	rootSnap := remoteGitHubWireSnapshot("octocat")
	rootSnap.Repo = remote.GitHubRepo{
		Name: "work", Path: "/work", Remote: "o/work", HasRemote: true, Branch: "main",
	}
	f.backend.setGitHubSnapshot("", rootSnap)
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the host root's snapshot", func(a *App) bool {
		return a.github.data.login == "octocat"
	})

	calls := f.backend.snapshotRequests()
	if len(calls) != 1 || calls[0].Repo != "" {
		t.Fatalf("github.snapshot calls = %+v, want one for the project root", calls)
	}
	var selected githubpkg.Repo
	f.ui.do(t, func() { selected = f.app.github.selected })
	if selected.Path != "/work" || selected.Remote.String() != "o/work" {
		t.Fatalf("selected = %+v, want the root the host inspected", selected)
	}
}

// TestRemoteGitHubPanelGHMissingNamesHost pins the fatal host state: the
// panel shows the host's own gh problem, never this machine's settings.
func TestRemoteGitHubPanelGHMissingNamesHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	snap := remoteGitHubWireSnapshot("")
	snap.ErrCode = "gh_missing"
	snap.Error = "host 上未找到 gh；请在该主机安装 GitHub CLI"
	f.backend.setGitHubSnapshot("/work/repoA", snap)
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the host's gh_missing state", func(a *App) bool {
		return a.github.data.errKind == githubErrMissing
	})

	var errText, remoteHost string
	f.ui.do(t, func() {
		errText, remoteHost = f.app.github.data.errText, f.app.github.data.remoteHost
	})
	if !strings.Contains(errText, "host") || remoteHost != "host" {
		t.Fatalf("error = %q host = %q, want the host named", errText, remoteHost)
	}

	tt := ui.NewTester(func() { f.app.githubPanelView() }, float32(400), float32(700))
	tt.Frame()
	if !tt.HasText("host 上未找到 gh") {
		t.Fatalf("missing state = %q, want the host's own text", tt.Texts())
	}
	if tt.HasText("在设置里指定 gh 路径") {
		t.Fatalf("missing state offers this machine's settings: %q", tt.Texts())
	}
}

// TestRemoteGitHubPanelDropsReplyFromAnotherChat pins the stale-reply rule: a
// snapshot answer for the chat the panel left never reaches the new chat.
func TestRemoteGitHubPanelDropsReplyFromAnotherChat(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("stale-login"))
	f.online()
	release := f.backend.holdGitHubSnapshot()
	openRemoteGitHub(t, f)
	waitFor(t, "the held github.snapshot", 10*time.Second, func() bool {
		return len(f.backend.snapshotRequests()) == 1
	})

	// The person leaves the remote chat for a local one.
	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGit
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: "localchat", Title: "local", HostID: f.clientSvc.DeviceID(),
		}})
		f.app.selectChat("localchat")
	})
	release()

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got := f.githubLogin(); got == "stale-login" {
			t.Fatal("the other chat's snapshot landed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *remoteGitFilesTestFixture) githubLogin() string {
	var login string
	f.ui.do(f.t, func() { login = f.app.github.data.login })
	return login
}

// TestRemoteGitHubSelectionStaysInMemory proves choosing another host repo
// rereads that repo and never writes the host path into settings.
func TestRemoteGitHubSelectionStaysInMemory(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("repo-a-login"))
	second := remoteGitHubWireSnapshot("repo-b-login")
	second.Repo = remote.GitHubRepo{
		Name: "repoB", Path: "/work/repoB", Remote: "o/repoB", HasRemote: true, Branch: "main",
	}
	f.backend.setGitHubSnapshot("/work/repoB", second)
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the first repository's snapshot", func(a *App) bool {
		return a.github.data.login == "repo-a-login"
	})

	f.ui.do(t, func() { f.app.selectGitHubRepo("/work/repoB") })
	f.waitGitHub("the second repository's snapshot", func(a *App) bool {
		return a.github.data.login == "repo-b-login"
	})

	var selected string
	var recent []string
	var chatRepo map[string]string
	f.ui.do(t, func() {
		selected = f.app.github.selected.Path
		recent, chatRepo = f.app.cfg.GitHubRecent, f.app.cfg.GitHubChatRepo
	})
	if selected != "/work/repoB" {
		t.Fatalf("selected = %q, want the in-memory host selection", selected)
	}
	if len(recent) != 0 || len(chatRepo) != 0 {
		t.Fatalf("host path persisted: recent=%+v chatRepo=%+v", recent, chatRepo)
	}
	calls := f.backend.snapshotRequests()
	if len(calls) != 2 || calls[1].Repo != "/work/repoB" {
		t.Fatalf("github.snapshot calls = %+v, want the selected repository", calls)
	}
}

// TestRemoteGitHubPanelReloadsAfterHiddenReconnect pins the link bookkeeping:
// a drop and a reconnect that happen while another inspector tab is shown
// still clear and reread the host, so switching back never revives the
// pre-disconnect snapshot.
func TestRemoteGitHubPanelReloadsAfterHiddenReconnect(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("first"))
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the first snapshot", func(a *App) bool {
		return a.github.data.login == "first"
	})

	// The person moves to the Git tab while the inspector stays open.
	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGit
		f.app.github.checksOpen = false
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("second"))
	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncHostPanelsForActive()
	})
	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncHostPanelsForActive()
	})

	// Back on the GitHub tab the panel must already show the new read.
	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGitHub
		f.app.ensureGitHubLoaded()
	})
	f.waitGitHub("a fresh read after the hidden reconnect", func(a *App) bool {
		return a.github.data.login == "second"
	})
	if calls := f.backend.snapshotRequests(); len(calls) != 2 {
		t.Fatalf("github.snapshot calls = %d, want the initial read and one reload", len(calls))
	}
}

// TestRemoteGitHubHostReposDoNotSurviveLocalChat pins the transition back:
// host paths are dropped with the remote binding, so a local chat can neither
// select nor persist them.
func TestRemoteGitHubHostReposDoNotSurviveLocalChat(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("octocat"))
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the host's snapshot", func(a *App) bool {
		return a.github.data.login == "octocat"
	})

	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGit
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: "localchat", Title: "local", HostID: f.clientSvc.DeviceID(),
		}})
		f.app.selectChat("localchat")
		f.app.githubBindChat()
	})

	var repos []githubpkg.Repo
	var selected string
	f.ui.do(t, func() {
		repos = append([]githubpkg.Repo(nil), f.app.github.repos...)
		selected = f.app.github.selected.Path
	})
	if selected == "/work/repoA" {
		t.Fatalf("selected = %q, want the local chat to forget the host repository", selected)
	}
	for _, repo := range repos {
		if repo.Path == "/work/repoA" {
			t.Fatalf("repos = %+v, want no host repository in local mode", repos)
		}
	}

	// Even a stale click on the host path cannot write it into settings.
	f.ui.do(t, func() { f.app.selectGitHubRepo("/work/repoA") })
	var recent []string
	var chatRepo map[string]string
	f.ui.do(t, func() {
		recent, chatRepo = f.app.cfg.GitHubRecent, f.app.cfg.GitHubChatRepo
	})
	if len(recent) != 0 || len(chatRepo) != 0 {
		t.Fatalf("host path persisted: recent=%+v chatRepo=%+v", recent, chatRepo)
	}
}

// TestRemoteGitHubPanelSurfacesDiscoveryFailure pins a failed repository
// discovery: only an older host's unsupported answer falls back to the
// project root. Any other failure stays visible instead of claiming the host
// has no repositories or no remote.
func TestRemoteGitHubPanelSurfacesDiscoveryFailure(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitReposErr(errors.New("host discovery timed out"))
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the discovery error", func(a *App) bool {
		return a.github.reposErr != ""
	})
	if calls := f.backend.snapshotRequests(); len(calls) != 0 {
		t.Fatalf("github.snapshot calls = %+v, want no project-root fallback", calls)
	}

	tt := ui.NewTester(func() { f.app.githubPanelView() }, float32(400), float32(700))
	tt.Frame()
	if !tt.HasText("Failed to read host repositories") {
		t.Fatalf("discovery state = %q, want it labelled as a failure", tt.Texts())
	}
	if !tt.HasText("host") || !tt.HasText("host discovery timed out") {
		t.Fatalf("discovery state = %q, want the host and its error", tt.Texts())
	}
	if tt.HasText("No host repositories found") || tt.HasText("No GitHub remote") {
		t.Fatalf("discovery state = %q, want neither a no-repos nor a no-remote claim", tt.Texts())
	}
}

// TestRemoteGitHubPanelNoRemoteNamesHost pins the no_remote copy: the client
// names the host that read the checkout, never "This Mac".
func TestRemoteGitHubPanelNoRemoteNamesHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	snap := remoteGitHubWireSnapshot("")
	snap.ErrCode = "no_remote"
	snap.Repo.Remote, snap.Repo.HasRemote = "", false
	snap.Error = "主机上的仓库没有 origin，或 origin 不是 github.com"
	f.backend.setGitHubSnapshot("/work/repoA", snap)
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the no_remote state", func(a *App) bool {
		return !a.github.data.loadedAt.IsZero()
	})

	tt := ui.NewTester(func() { f.app.githubPanelView() }, float32(400), float32(700))
	tt.Frame()
	if !tt.HasText("No GitHub remote") || !tt.HasText("host") {
		t.Fatalf("no_remote state = %q, want the host named", tt.Texts())
	}
	if tt.HasText("This Mac") {
		t.Fatalf("no_remote state names this Mac: %q", tt.Texts())
	}
}

// TestRemoteGitHubPanelGenericErrorNamesHost pins the generic fatal state: a
// host tool or project failure names the host the read ran on.
func TestRemoteGitHubPanelGenericErrorNamesHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	snap := remoteGitHubWireSnapshot("")
	snap.ErrCode = "git_missing"
	snap.Error = "主机上未找到 git；请在该主机安装 git"
	f.backend.setGitHubSnapshot("/work/repoA", snap)
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the missing-git state", func(a *App) bool {
		return a.github.data.errKind == githubErrGeneric
	})

	tt := ui.NewTester(func() { f.app.githubPanelView() }, float32(400), float32(700))
	tt.Frame()
	if !tt.HasText("host") || !tt.HasText("主机上未找到 git") {
		t.Fatalf("generic state = %q, want the host and its error", tt.Texts())
	}
	if tt.HasText("This Mac") || tt.HasText("No GitHub remote") {
		t.Fatalf("generic state = %q, want no this-Mac or no-remote claim", tt.Texts())
	}
}

// TestRemoteGitHubPanelNotLoggedInNamesHost holds the login state's copy to
// the host that owns gh.
func TestRemoteGitHubPanelNotLoggedInNamesHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA"},
	})
	snap := remoteGitHubWireSnapshot("")
	snap.ErrCode = "not_logged_in"
	snap.Error = "主机上的 gh 未登录；请在该主机运行 gh auth login"
	f.backend.setGitHubSnapshot("/work/repoA", snap)
	f.online()
	openRemoteGitHub(t, f)
	f.waitGitHub("the login state", func(a *App) bool {
		return a.github.data.errKind == githubErrNotLoggedIn
	})

	tt := ui.NewTester(func() { f.app.githubPanelView() }, float32(400), float32(700))
	tt.Frame()
	if !tt.HasText("host") || !tt.HasText("gh auth login") {
		t.Fatalf("login state = %q, want the host named", tt.Texts())
	}
	if tt.HasText("This Mac") {
		t.Fatalf("login state names this Mac: %q", tt.Texts())
	}
}

// TestGitHubPanelLocalChatKeepsLocalDiscovery holds the local behavior still:
// a local chat reads the local cache and never claims a remote target.
func TestGitHubPanelLocalChatKeepsLocalDiscovery(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.inspector.tab = inspectorGitHub
	selected := githubpkg.Repo{
		Name: "jijm", Path: "/w/jijm", Branch: "feat/sync", HasRemote: true,
		Remote: githubpkg.Remote{Owner: "o", Name: "jijm"},
	}
	a.github.reposLoaded = true
	a.github.repos = []githubpkg.Repo{selected}
	a.github.selected = selected
	key := githubRequestKey(selected.Path, selected.Remote, selected.Branch)
	a.github.cache = map[string]githubCacheEntry{
		key: {at: time.Now(), data: githubData{login: "cached", key: key}},
	}

	a.ensureGitHubLoaded()
	if a.github.data.login != "cached" {
		t.Fatalf("local cache was not used: %+v", a.github.data)
	}
	if a.github.remote.known {
		t.Fatal("a local chat claimed a remote GitHub target")
	}
}
