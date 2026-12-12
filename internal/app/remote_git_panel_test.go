package app

import (
	"testing"
	"time"

	"jijm/internal/git"
	"jijm/internal/remote"
)

// TestRemoteGitPanelLoadsHostStatus is the slice's Git contract: an online
// link's git.status fills the existing panel data with the host's branch,
// entries, stat and log, and never touches a local path.
func TestRemoteGitPanelLoadsHostStatus(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{
		ProjectID: remoteGitFilesProjectID,
		Branch:    "feat/remote",
		Upstream:  "origin/feat/remote",
		Ahead:     2,
		Behind:    1,
		Changed:   1,
		Untracked: 1,
		Entries: []remote.GitEntry{
			{X: "M", Y: " ", Path: "src/app.go"},
			{X: "?", Y: "?", Path: "notes.md"},
		},
		Stat: remote.GitText{Text: " src/app.go | 2 +-\n 1 file changed, 1 insertion(+), 1 deletion(-)\n"},
		Log: []remote.GitCommitSummary{{
			Hash: "aaaabbbbccccdddd", Short: "aaaabbb", Subject: "remote commit",
			Author: "Ada", TimeMS: 1762764001000,
		}},
	})
	f.online()

	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the host's status", func(a *App) bool {
		return a.git.data.Status.Branch == "feat/remote"
	})

	data := f.gitData()
	if data.Status.Upstream != "origin/feat/remote" || data.Status.Ahead != 2 || data.Status.Behind != 1 {
		t.Fatalf("status = %+v, want the host's upstream and ahead/behind", data.Status)
	}
	if len(data.Status.Entries) != 2 ||
		data.Status.Entries[0] != (git.Entry{X: "M", Y: " ", Path: "src/app.go"}) ||
		data.Status.Entries[1] != (git.Entry{X: "?", Y: "?", Path: "notes.md"}) {
		t.Fatalf("entries = %+v, want the host's rows", data.Status.Entries)
	}
	if data.Stat.Text == "" || data.Stat.Truncated {
		t.Fatalf("stat = %+v, want the host's diff --stat text", data.Stat)
	}
	if len(data.Log.Commits) != 1 {
		t.Fatalf("log = %+v, want the host's commit", data.Log.Commits)
	}
	if commit := data.Log.Commits[0]; commit.Hash != "aaaabbbbccccdddd" ||
		commit.Short != "aaaabbb" || commit.Subject != "remote commit" ||
		commit.Author != "Ada" || commit.Time != 1762764001 {
		t.Fatalf("commit = %+v, want the wire fields with Unix seconds", commit)
	}
	if len(data.Worktrees) != 0 || len(data.Branches) != 0 {
		t.Fatalf("worktrees = %+v branches = %+v, want empty without an RPC", data.Worktrees, data.Branches)
	}

	calls := f.backend.statusRequests()
	if len(calls) != 1 || calls[0].ProjectID != remoteGitFilesProjectID {
		t.Fatalf("git.status calls = %+v, want one for the chat's project", calls)
	}
}

// TestRemoteGitPanelShowsSelectedPatch covers the diff half: selecting a
// status entry asks the host for that entry's patch and installs it in the
// existing inline viewer.
func TestRemoteGitPanelShowsSelectedPatch(t *testing.T) {
	const patch = "diff --git a/src/app.go b/src/app.go\n" +
		"--- a/src/app.go\n" +
		"+++ b/src/app.go\n" +
		"@@ -1,2 +1,2 @@\n" +
		" package app\n" +
		"-old line\n" +
		"+new line\n"
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch: "main",
		Entries: []remote.GitEntry{
			{X: "M", Y: " ", Path: "src/app.go"},
			{X: " ", Y: "M", Path: "src/routes.go"},
		},
	})
	f.backend.setGitDiff("src/app.go", remote.GitFileDiffResult{
		Path: "src/app.go",
		Work: remote.GitText{Text: patch},
	})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the host's status", func(a *App) bool {
		return len(a.git.data.Status.Entries) == 2
	})

	f.ui.do(t, func() { f.app.selectGitEntry("src/app.go") })
	f.waitGit("the host's patch", func(a *App) bool {
		return !a.git.diffLoading && len(a.git.sections) > 0
	})

	diff, sections, errText, _, selected := f.gitDiffState()
	if selected != "src/app.go" {
		t.Fatalf("selected = %q, want the status entry", selected)
	}
	if errText != "" || diff.Work.Text != patch || diff.Path != "src/app.go" {
		t.Fatalf("diff = %+v err = %q, want the host's patch", diff, errText)
	}
	if sections != 1 {
		t.Fatalf("sections = %d, want the parsed patch", sections)
	}

	calls := f.backend.diffRequests()
	if len(calls) != 1 || calls[0].ProjectID != remoteGitFilesProjectID ||
		calls[0].Entry != (remote.GitEntry{X: "M", Y: " ", Path: "src/app.go"}) {
		t.Fatalf("git.diff calls = %+v, want the selected entry and the chat's project", calls)
	}
}

// TestRemoteGitPanelDiscoversRepositories covers the container project: one
// git.repos per online target fills the existing selector, the first
// repository becomes the default, and the status read is retargeted to it.
func TestRemoteGitPanelDiscoversRepositories(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch:  "main",
		Entries: []remote.GitEntry{{X: " ", Y: "M", Path: "src/app.go"}},
	})
	f.online()

	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the host's repository list", func(a *App) bool {
		return len(a.git.repositories.paths) == 2
	})
	f.waitGit("the first repository's status", func(a *App) bool {
		return a.git.data.Status.Branch == "main"
	})

	var base gitRequest
	var selected string
	f.ui.do(t, func() {
		base, selected = f.app.git.repositories.base, f.app.git.repositories.selected
	})
	if selected != "/work/repoA" {
		t.Fatalf("selected = %q, want the first repository", selected)
	}
	if base.on != "host" || base.cwd != "/work" || base.runID == "" {
		t.Fatalf("repository base = %+v, want the remote run, host and project root", base)
	}
	calls := f.backend.statusRequests()
	if len(calls) != 1 || calls[0].Repo != "/work/repoA" {
		t.Fatalf("git.status calls = %+v, want one for the selected repository", calls)
	}
	if repos := f.backend.reposRequests(); len(repos) != 1 || repos[0] != remoteGitFilesProjectID {
		t.Fatalf("git.repos calls = %+v, want one discovery for the project", repos)
	}

	// Further frames keep the same discovery; only a reconnect re-reads it.
	f.ui.do(t, func() {
		f.app.syncRemotePanels()
		f.app.syncRemotePanels()
	})
	if repos := f.backend.reposRequests(); len(repos) != 1 {
		t.Fatalf("git.repos after more frames = %+v, want the first one only", repos)
	}
}

// TestRemoteGitPanelRepositoryDefaultRoot prefers the project root when the
// project is itself one of the discovered repositories.
func TestRemoteGitPanelRepositoryDefaultRoot(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work", "/work/repoA"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "main"})
	f.online()

	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the project root's status", func(a *App) bool {
		return a.git.data.Status.Branch == "main"
	})

	var selected string
	f.ui.do(t, func() { selected = f.app.git.repositories.selected })
	if selected != "/work" {
		t.Fatalf("selected = %q, want the project root", selected)
	}
	calls := f.backend.statusRequests()
	if len(calls) != 1 || calls[0].Repo != "/work" {
		t.Fatalf("git.status calls = %+v, want one for the project root", calls)
	}
}

// TestRemoteGitPanelSelectionRetargets pins switching: choosing another
// repository reads its status, and a selected file's patch is read from that
// same repository.
func TestRemoteGitPanelSelectionRetargets(t *testing.T) {
	const patch = "diff --git a/src/app.go b/src/app.go\n--- a/src/app.go\n+++ b/src/app.go\n@@ -1 +1 @@\n-old\n+new\n"
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch:  "main",
		Entries: []remote.GitEntry{{X: " ", Y: "M", Path: "src/app.go"}},
	})
	f.backend.setGitDiff("src/app.go", remote.GitFileDiffResult{Path: "src/app.go", Work: remote.GitText{Text: patch}})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the first repository's status", func(a *App) bool {
		return len(a.git.repositories.paths) == 2 && a.git.data.Status.Branch == "main"
	})

	f.ui.do(t, func() { f.app.selectGitRepository("/work/repoB") })
	waitFor(t, "the second repository's status", 10*time.Second, func() bool {
		calls := f.backend.statusRequests()
		return len(calls) >= 2 && calls[len(calls)-1].Repo == "/work/repoB"
	})
	f.waitGit("the second repository's rows", func(a *App) bool {
		return a.git.repositories.selected == "/work/repoB" &&
			len(a.git.data.Status.Entries) == 1
	})

	f.ui.do(t, func() { f.app.selectGitEntry("src/app.go") })
	waitFor(t, "the second repository's patch", 10*time.Second, func() bool {
		calls := f.backend.diffRequests()
		return len(calls) == 1 && calls[0].Repo == "/work/repoB" &&
			calls[0].Entry == (remote.GitEntry{X: " ", Y: "M", Path: "src/app.go"})
	})
	f.waitGit("the host's patch", func(a *App) bool {
		return !a.git.diffLoading && a.git.diff.Work.Text == patch
	})
}

// TestRemoteGitPanelOfflineClearsRepositories follows the panel's link
// rules: a dropped link clears the discovered list and its selection, and a
// returning link discovers and reads once more.
func TestRemoteGitPanelOfflineClearsRepositories(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "main"})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the host's repositories and status", func(a *App) bool {
		return len(a.git.repositories.paths) == 2 && a.git.data.Status.Branch == "main"
	})
	statusCalls := len(f.backend.statusRequests())

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.syncRemotePanels()
	})
	var paths int
	var selected, branch string
	var loading bool
	f.ui.do(t, func() {
		paths, selected, branch = len(f.app.git.repositories.paths), f.app.git.repositories.selected, f.app.git.data.Status.Branch
		loading = f.app.git.loading
	})
	if paths != 0 || selected != "" || branch != "" || loading {
		t.Fatalf("offline repositories=%d selected=%q branch=%q loading=%v, want all empty", paths, selected, branch, loading)
	}
	if calls := len(f.backend.statusRequests()); calls != statusCalls {
		t.Fatalf("git.status while offline = %d calls, want the earlier ones only", calls)
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.syncRemotePanels()
		f.app.syncRemotePanels()
	})
	f.waitGit("the host's repositories after the link returned", func(a *App) bool {
		return len(a.git.repositories.paths) == 2 && a.git.data.Status.Branch == "main"
	})
	if repos := f.backend.reposRequests(); len(repos) != 2 {
		t.Fatalf("git.repos after reconnecting = %d calls, want exactly one reload", len(repos))
	}
}

// TestRemoteGitPanelIgnoresRepositoriesAboveRoot covers an old or stray host
// that names a repository above the project: the panel must not select it,
// so the status read keeps the project path.
func TestRemoteGitPanelIgnoresRepositoriesAboveRoot(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work/sub",
		Paths: []string{"/work"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "main"})
	f.online()

	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the project's status", func(a *App) bool {
		return a.git.data.Status.Branch == "main"
	})

	var paths int
	var selected string
	f.ui.do(t, func() {
		paths, selected = len(f.app.git.repositories.paths), f.app.git.repositories.selected
	})
	if paths != 0 || selected != "" {
		t.Fatalf("repositories=%d selected=%q, want an above-root path ignored", paths, selected)
	}
	calls := f.backend.statusRequests()
	if len(calls) != 1 || calls[0].Repo != "" {
		t.Fatalf("git.status calls = %+v, want the project path without a repo", calls)
	}
}

// TestRemoteGitPanelCloseReopenDiscoversAgain covers the panel's close path:
// reopening during the same online epoch must rediscover, not trust a
// repository list the close already cleared.
func TestRemoteGitPanelCloseReopenDiscoversAgain(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "main"})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the first discovery", func(a *App) bool {
		return len(a.git.repositories.paths) == 2 && a.git.data.Status.Branch == "main"
	})

	f.ui.do(t, func() { f.app.toggleGitPanel() }) // close
	f.ui.do(t, func() { f.app.toggleGitPanel() }) // reopen
	f.waitGit("the repository list after reopening", func(a *App) bool {
		return len(a.git.repositories.paths) == 2
	})
	waitFor(t, "a second discovery after reopening", 10*time.Second, func() bool {
		return len(f.backend.reposRequests()) == 2
	})
	waitFor(t, "a status read for the selected repository", 10*time.Second, func() bool {
		calls := f.backend.statusRequests()
		return len(calls) >= 2 && calls[len(calls)-1].Repo == "/work/repoA"
	})
}

// TestRemoteGitPanelCloseDuringDiscoveryRecovers covers closing the panel
// while git.repos is still in flight: the late reply must release the busy
// flag and let the reopened panel discover again.
func TestRemoteGitPanelCloseDuringDiscoveryRecovers(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "main"})
	f.online()
	release := f.backend.holdGitRepos()
	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	waitFor(t, "the held discovery", 10*time.Second, func() bool {
		return len(f.backend.reposRequests()) == 1
	})

	f.ui.do(t, func() { f.app.toggleGitPanel() }) // close mid-flight
	f.ui.do(t, func() { f.app.toggleGitPanel() }) // reopen
	release()

	f.waitGit("the repository list after the late reply", func(a *App) bool {
		return len(a.git.repositories.paths) == 2
	})
	waitFor(t, "a fresh discovery after the late reply", 10*time.Second, func() bool {
		return len(f.backend.reposRequests()) >= 2
	})
}

// TestRemoteGitPanelRefreshRediscovers makes the header refresh an explicit
// way to recover from a failed or timed-out discovery, as the local panel's
// refresh rescans the machine.
func TestRemoteGitPanelRefreshRediscovers(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	})
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "main"})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	f.waitGit("the first discovery", func(a *App) bool {
		return len(a.git.repositories.paths) == 2
	})

	f.ui.do(t, func() { f.app.refreshGitPanel() })
	waitFor(t, "a discovery after refresh", 10*time.Second, func() bool {
		return len(f.backend.reposRequests()) == 2
	})
	f.waitGit("the refreshed repository list", func(a *App) bool {
		return len(a.git.repositories.paths) == 2
	})
}

// TestRemoteGitPanelDropsReplyFromAnotherChat pins the reload rule: a reply
// that belongs to the chat the panel left never reaches the new chat's data.
func TestRemoteGitPanelDropsReplyFromAnotherChat(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "stale"})
	f.online()
	release := f.backend.holdGitStatus()

	f.ui.do(t, func() {
		f.app.git.open, f.app.inspector.tab = true, inspectorGit
		f.app.loadGit()
	})
	// Wait for the request to reach the host before the panel moves on.
	waitFor(t, "the held git.status", 10*time.Second, func() bool {
		return len(f.backend.statusRequests()) == 1
	})

	// The person leaves the remote chat for a local one.
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: "localchat", Title: "local", HostID: f.clientSvc.DeviceID(),
		}})
		f.app.selectChat("localchat")
	})
	// The stale reply arrives after the switch.
	release()

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got := f.gitData().Status.Branch; got != "" {
			t.Fatalf("branch = %q, want the other chat's reply dropped", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
