package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/platform"
	"jijm/internal/remote"
)

func liveRepo(t *testing.T, root string, args ...string) {
	t.Helper()
	argv := append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)
	if _, err := platform.RunCommandOutput(t.Context(), "git", argv...); err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
}

func liveApp(t *testing.T, root string) (*App, chan func()) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	posted := make(chan func(), 128)
	a := &App{runCtx: ctx, projects: []Project{{ID: "p", Path: root, Name: "test"}}, selectedProjectID: "p", post: func(fn func()) {
		select {
		case posted <- fn:
		case <-ctx.Done():
		}
	}}
	return a, posted
}

func awaitLive(t *testing.T, posted chan func(), ready func() bool) {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for !ready() {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("Git state did not update")
		}
	}
}

func TestLiveGitClosedPanelAndWorktree(t *testing.T) {
	dir := t.TempDir()
	liveRepo(t, dir, "init", "-b", "main")
	path := filepath.Join(dir, "tracked")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("hello\n")
	liveRepo(t, dir, "add", ".")
	liveRepo(t, dir, "commit", "-m", "init")
	a, posted := liveApp(t, dir)
	a.publishUI()
	awaitLive(t, posted, func() bool { return a.chatGitSummary().branch == "main" })
	start := time.Now()
	write("hello\nnew\n")
	awaitLive(t, posted, func() bool { v := a.chatGitSummary(); return v.files == 1 && v.added == "1" })
	t.Logf("save to summary %s", time.Since(start))
	liveRepo(t, dir, "add", "tracked")
	awaitLive(t, posted, func() bool { v := a.chatGitSummary(); return v.files == 1 && v.added == "" })
	liveRepo(t, dir, "commit", "-m", "change")
	awaitLive(t, posted, func() bool { return a.chatGitSummary().files == 0 })
	wt := filepath.Join(t.TempDir(), "linked")
	liveRepo(t, dir, "worktree", "add", "-b", "topic", wt)
	a.projects[0].Path = wt
	a.publishUI()
	awaitLive(t, posted, func() bool { return a.chatGitSummary().branch == "topic" })
	liveRepo(t, wt, "switch", "-c", "other")
	awaitLive(t, posted, func() bool { return a.chatGitSummary().branch == "other" })
	select {
	case <-posted:
		t.Fatal("idle Git refresh")
	case <-time.After(650 * time.Millisecond):
	}
}

func TestLiveGitPanelAndBadge(t *testing.T) {
	root := t.TempDir()
	liveRepo(t, root, "init", "-b", "main")
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.online()
	f.backend.setGitRepos(remote.GitReposResult{Root: root, Paths: []string{root}})
	var tt *ui.Tester
	f.ui.do(t, func() {
		a := f.app
		a.localHostEndpoint = &remote.LocalEndpoint{HostID: f.hostSvc.DeviceID()}
		a.projects = []Project{{ID: remoteGitFilesProjectID, Name: "repo", Path: root}}
		a.selectedProjectID = remoteGitFilesProjectID
		tt = ui.NewTester(a.chatGitToggle, 400, 60)
		a.publishUI()
		a.git.open = true
		a.loadGit()
	})
	f.waitGit("local status", func(a *App) bool { return a.git.remote.loaded && a.git.data.Status.Branch == "main" })
	// The local host takes the same host-watch path as a remote one when
	// it advertises git.watch (the UI stream remains the fallback when
	// it does not): either way the watched changes above must not turn
	// into a per-frame stream of panel queries.
	path := filepath.Join(root, "new.txt")
	if err := os.WriteFile(path, []byte("change"), 0600); err != nil {
		t.Fatal(err)
	}
	f.waitGit("live change", func(a *App) bool { return len(a.git.data.Status.Entries) == 1 && a.chatGitSummary().files == 1 })
	var texts []string
	f.ui.do(t, func() { tt.Frame(); texts = tt.Texts() })
	badge := strings.Join(texts, "\n")
	if !strings.Contains(badge, "repo / main") || (!strings.Contains(badge, "1 file") && !strings.Contains(badge, "1 文件")) {
		t.Fatalf("chat badge %q", texts)
	}
	liveRepo(t, root, "add", ".")
	liveRepo(t, root, "commit", "-m", "first")
	f.waitGit("commit", func(a *App) bool { return a.chatGitSummary().files == 0 && len(a.git.data.Status.Entries) == 0 })
	f.ui.do(t, func() { f.app.switchGitHistoryTab(true) })
	f.waitGit("history", func(a *App) bool { return len(a.git.data.Log.Commits) == 1 })
	if calls := f.backend.statusRequests(); len(calls) > 3 {
		t.Fatalf("panel queries = %d, want at most the initial load plus one refresh per watched change: %+v", len(calls), calls)
	}
}

func TestLiveGitReadErrorAndRecovery(t *testing.T) {
	root := t.TempDir()
	liveRepo(t, root, "init", "-b", "main")
	a, posted := liveApp(t, root)
	a.execOverride = &fakeExecClient{}
	a.git.open = true
	a.loadGit()
	awaitLive(t, posted, func() bool { return a.git.data.Status.Branch == "main" })
	index := filepath.Join(root, ".git", "index")
	if err := os.WriteFile(index, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	awaitLive(t, posted, func() bool { return a.chatGitSummary().warning != "" })
	if a.chatGitSummary().branch != "main" || a.git.data.Err == "" {
		t.Fatal("missing stale value or failure reason")
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	awaitLive(t, posted, func() bool { return a.chatGitSummary().warning == "" })
	if a.git.data.Err != "" {
		t.Fatalf("stale error after recovery: %s", a.git.data.Err)
	}
}

func TestLiveGitContinuousWrites(t *testing.T) {
	root := t.TempDir()
	liveRepo(t, root, "init", "-b", "main")
	a, posted := liveApp(t, root)
	a.publishUI()
	awaitLive(t, posted, func() bool { return a.chatGitSummary().branch == "main" })
	ticker := time.NewTicker(35 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(1500 * time.Millisecond)
	start := time.Now()
	for a.chatGitSummary().files == 0 {
		select {
		case <-ticker.C:
			if err := os.WriteFile(filepath.Join(root, "active"), []byte(time.Now().String()), 0600); err != nil {
				t.Fatal(err)
			}
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("continuous writes starved Git updates")
		}
	}
	t.Logf("first refresh during continuous saves %s", time.Since(start))
}

func TestLiveGitBadgeFrames(t *testing.T) {
	root := t.TempDir()
	liveRepo(t, root, "init", "-b", "main")
	file := filepath.Join(root, "example.go")
	if err := os.WriteFile(file, []byte("a\nb\n"), 0600); err != nil {
		t.Fatal(err)
	}
	liveRepo(t, root, "add", ".")
	liveRepo(t, root, "commit", "-m", "initial")
	a, posted := liveApp(t, root)
	a.projects[0].Name = "jijm"
	tt := ui.NewTester(a.chatGitToggle, 600, 400)
	tt.SetScale(shotScale)
	frame := func(name string, expected ...string) {
		t.Helper()
		tt.Frame()
		texts := tt.Texts()
		for _, want := range expected {
			found := false
			for _, text := range texts {
				if strings.Contains(text, want) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s: missing %q in %q", name, want, texts)
			}
		}
		if os.Getenv(shotEnv) == "1" {
			saveShot(t, filepath.Join(shotRepoRoot(t), "build", "git-live-verify", name+".png"), tt)
		}
	}
	a.publishUI()
	awaitLive(t, posted, func() bool { return a.chatGitSummary().branch == "main" })
	frame("clean", "jijm / main")
	if err := os.WriteFile(file, []byte("a\nc\nd\n"), 0600); err != nil {
		t.Fatal(err)
	}
	awaitLive(t, posted, func() bool { return a.chatGitSummary().added == "2" })
	frame("changed", "jijm / main", "+2", "−1")
	if err := os.WriteFile(filepath.Join(root, ".git", "index"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	awaitLive(t, posted, func() bool { return a.chatGitSummary().warning != "" })
	frame("stale", "jijm / main", "⚠ "+a.chatGitSummary().warning, "+2", "−1")
}

func TestLiveGitHostBoundaryAndRetry(t *testing.T) {
	root := t.TempDir()
	a, posted := liveApp(t, root)
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "mine"}
	c := &chatState{}
	c.meta.ID = "c"
	c.meta.HostID = "mine"
	c.meta.ProjectID = "p"
	a.chats = []*chatState{c}
	a.activeChatID = "c"
	a.publishUI()
	awaitLive(t, posted, func() bool { return a.chatGitSummary().warning != "" })
	liveRepo(t, root, "init", "-b", "initial")
	a.restartLiveGit()
	awaitLive(t, posted, func() bool { return a.chatGitSummary().branch == "initial" })
	c.meta.HostID = "other"
	a.publishUI()
	if v := a.chatGitSummary(); v.branch != "" || v.warning == "" {
		t.Fatalf("remote leaked local state: %+v", v)
	}
}
