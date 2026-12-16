package app

import (
	"testing"

	"jijm/internal/host"
	"jijm/internal/remote"
)

// TestRemoteGitWatchRefreshesWithoutManualRefresh covers the remote path of
// the live Git watch: the host pushes git.changed and the composer chip and
// Git panel update even while the tools card is closed.
func TestRemoteGitWatchRefreshesWithoutManualRefresh(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.enableGitWatch()
	f.backend.setGitRepos(remote.GitReposResult{Root: "/work", Paths: []string{"/work/repoA"}})
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch:  "main",
		Entries: []remote.GitEntry{{X: "M", Y: " ", Path: "a.txt"}},
		Stat:    remote.GitText{Text: " a.txt | 1 +\n"},
	})
	f.online()
	f.waitGit("hello seen", func(a *App) bool {
		l := a.remoteChatLink()
		return l != nil && l.HelloSeen()
	})
	f.ui.do(t, func() { f.app.publishUI() })
	f.waitGit("initial live remote status", func(a *App) bool {
		return a.git.remote.loaded && a.git.data.Status.Branch == "main"
	})
	// Discovery selects the repository; the watch follows it from "" to the
	// concrete repository path.
	f.waitGit("watch follows discovered repo", func(a *App) bool {
		calls := f.backend.gitWatchCalls()
		return len(calls) > 0 && calls[len(calls)-1].Repo == "/work/repoA"
	})
	var summary chatGitSummary
	f.ui.do(t, func() {
		summary = f.app.chatGitSummary()
		if summary.warning != "" {
			t.Fatalf("supported remote watch still shows warning %q", summary.warning)
		}
		if summary.branch != "main" {
			t.Fatalf("initial branch = %q", summary.branch)
		}
	})

	// The host reports a new branch and change count; the client refreshes
	// itself without the user pressing refresh.
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch:  "feature",
		Entries: []remote.GitEntry{{X: "M", Y: " ", Path: "a.txt"}, {X: "A", Y: " ", Path: "b.txt"}},
		Stat:    remote.GitText{Text: " a.txt | 1 +\n b.txt | 2 ++\n"},
	})
	f.backend.emitGitWatchChange(host.GitChange{Refs: true})
	f.waitGit("live remote status refresh", func(a *App) bool {
		return a.git.remote.loaded && a.git.data.Status.Branch == "feature" && len(a.git.data.Status.Entries) == 2
	})
	f.ui.do(t, func() {
		summary = f.app.chatGitSummary()
		if summary.branch != "feature" || summary.files != 2 {
			t.Fatalf("summary after watch = %+v", summary)
		}
		if summary.warning != "" {
			t.Fatalf("summary warning after watch = %q", summary.warning)
		}
	})
}

// TestRemoteGitWatchShowsManualForUnsupportedHost keeps the old host contract:
// no watcher capability means the existing manual refresh warning remains.
func TestRemoteGitWatchShowsManualForUnsupportedHost(t *testing.T) {
	f := newRemoteGitFilesTestFixtureHostAPI(t, "127.0.0.1:0", 13)
	f.online()
	f.waitGit("hello seen", func(a *App) bool {
		l := a.remoteChatLink()
		return l != nil && l.HelloSeen()
	})
	f.ui.do(t, func() {
		f.app.publishUI()
		summary := f.app.chatGitSummary()
		if summary.warning == "" {
			t.Fatal("old remote host should show the manual warning")
		}
		if calls := f.backend.gitWatchCalls(); len(calls) != 0 {
			t.Fatalf("old remote host was asked to watch: %+v", calls)
		}
	})
}
