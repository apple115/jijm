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
		f.app.git.open = true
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
		f.app.git.open = true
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

// TestRemoteGitPanelDropsReplyFromAnotherChat pins the reload rule: a reply
// that belongs to the chat the panel left never reaches the new chat's data.
func TestRemoteGitPanelDropsReplyFromAnotherChat(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "stale"})
	f.online()
	release := f.backend.holdGitStatus()

	f.ui.do(t, func() {
		f.app.git.open = true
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
