package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/git"
	"jijm/internal/hc"
)

type gitDiscoveryExec struct {
	fn    func(context.Context, hc.ExecSpec) (hc.ExecResult, error)
	calls []hc.ExecSpec
}

func (f *gitDiscoveryExec) Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.calls = append(f.calls, spec)
	return f.fn(ctx, spec)
}
func gitExecSuccess(out string) hc.ExecResult {
	code := int32(0)
	return hc.ExecResult{Stdout: out, Code: &code}
}

func TestGitDiscoveryRemoteBoundedAndSkipsDependencies(t *testing.T) {
	fake := &gitDiscoveryExec{}
	fake.fn = func(_ context.Context, s hc.ExecSpec) (hc.ExecResult, error) {
		if s.On != "remote-box" {
			t.Fatalf("lost remote: %+v", s)
		}
		if strings.Contains(s.Cwd, "node_modules") || strings.Contains(s.Cwd, "/.git") || strings.Contains(s.Cwd, "/vendor") {
			t.Fatalf("walked excluded path: %+v", s)
		}
		if s.Argv[0] == "git" {
			return gitExecSuccess(s.Cwd + "\n"), nil
		}
		switch s.Cwd {
		case "/project":
			return gitExecSuccess(".git/\nnode_modules/\nvendor/\napps/\nlink\n"), nil
		case "/project/apps":
			return gitExecSuccess("service/\n"), nil
		default:
			return gitExecSuccess(".git\n"), nil
		}
	}
	result := discoverGitRepositories(context.Background(), fake, gitRequest{on: "remote-box", cwd: "/project"})
	if strings.Join(result.paths, ",") != "/project,/project/apps/service" || result.limited || result.err != "" {
		t.Fatalf("%+v", result)
	}
	fake.calls = nil
	fake.fn = func(_ context.Context, s hc.ExecSpec) (hc.ExecResult, error) {
		if s.Argv[0] == "git" {
			return gitExecSuccess(s.Cwd + "\n"), nil
		}
		var out strings.Builder
		for i := 0; i < 200; i++ {
			fmt.Fprintf(&out, "dir%03d/\n", i)
		}
		return gitExecSuccess(out.String()), nil
	}
	result = discoverGitRepositories(context.Background(), fake, gitRequest{on: "remote-box", cwd: "/project"})
	if !result.limited || len(fake.calls) > gitDiscoverDirs+1 {
		t.Fatalf("bounded=%v calls=%d", result.limited, len(fake.calls))
	}
}

func TestGitDiscoveryLocalRealNestedRepositoriesAndWorktree(t *testing.T) {
	root := t.TempDir()
	// Keep a TMPDIR inside a checkout from inheriting its parent repository.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.test", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	for _, dir := range []string{"apps/api", "apps/web", "node_modules/hidden"} {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		run(path, "init", "-b", "main")
		run(path, "commit", "--allow-empty", "-m", "initial")
	}
	run(filepath.Join(root, "apps/api"), "worktree", "add", "-b", "topic", filepath.Join(root, "api-topic"))
	if err := os.Symlink(root, filepath.Join(root, "cycle")); err != nil {
		t.Fatal(err)
	}
	fake := &gitDiscoveryExec{fn: func(ctx context.Context, s hc.ExecSpec) (hc.ExecResult, error) {
		cmd := exec.CommandContext(ctx, s.Argv[0], s.Argv[1:]...)
		cmd.Dir = s.Cwd
		out, err := cmd.Output()
		code := int32(0)
		if exit, ok := err.(*exec.ExitError); ok {
			code = int32(exit.ExitCode())
			err = nil
		}
		return hc.ExecResult{Stdout: string(out), Code: &code}, err
	}}
	result := discoverGitRepositories(context.Background(), fake, gitRequest{cwd: root})
	if len(result.paths) != 3 || result.err != "" || result.limited {
		t.Fatalf("%+v", result)
	}
	for _, path := range result.paths {
		if strings.Contains(path, "node_modules") {
			t.Fatal(path)
		}
	}
}

func TestGitRepositorySwitchDropsEveryOldResult(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	gitFixtureProject(a)
	base, ok := a.gitBaseTarget()
	if !ok {
		t.Fatal("no base")
	}
	a.git.repositories = gitRepositories{base: base, paths: []string{base.cwd, base.cwd + "/nested"}, selected: base.cwd}
	a.git.req = base
	a.selectGitEntry("a.go")
	a.loadGitLog()
	oldPanel, oldDiff, oldLog := a.git.seq, a.git.diffSeq, a.git.logSeq
	a.selectGitRepository(base.cwd + "/nested")
	target, _ := a.gitTarget()
	if target.cwd != base.cwd+"/nested" || a.git.req.cwd != target.cwd || a.git.selectedPath != "" {
		t.Fatalf("target=%+v req=%+v selection=%q", target, a.git.req, a.git.selectedPath)
	}
	a.applyGitResult(oldPanel, gitData{Status: git.Status{Branch: "STALE"}})
	a.applyGitDiffResult(oldDiff, git.FileDiff{Path: "STALE"}, "")
	a.applyGitCommitResult(oldDiff, git.Diff{Text: "STALE"}, "")
	a.applyGitLogResult(oldLog, git.Log{Commits: []git.Commit{{Hash: "STALE"}}}, "")
	if a.git.data.Status.Branch == "STALE" || a.git.diff.Path != "" || a.git.commitDiff.Text != "" || len(a.git.data.Log.Commits) != 0 {
		t.Fatalf("stale data installed: %+v", a.git)
	}
	a.git.data.Status.Entries = []git.Entry{{X: " ", Y: "M", Path: "nested.go"}}
	a.selectGitEntry("nested.go")
	if a.git.diffReq.cwd != target.cwd {
		t.Fatalf("diff route: %+v", a.git.diffReq)
	}
	a.loadGitLog()
	if a.git.logReq.cwd != target.cwd {
		t.Fatalf("log route: %+v", a.git.logReq)
	}
	a.selectGitWorktree(base.cwd + "/topic")
	target, _ = a.gitTarget()
	if target.cwd != base.cwd+"/topic" {
		t.Fatalf("worktree route: %+v", target)
	}
}

func TestGitDiscoveryDropsStaleAndClosedResults(t *testing.T) {
	a := gitAppWithEntries()
	gitFixtureProject(a)
	base, _ := a.gitBaseTarget()
	a.git.repositories = gitRepositories{base: base, seq: 2}
	a.applyGitRepositories(1, base, gitDiscovery{paths: []string{"/stale"}})
	if len(a.git.repositories.paths) != 0 {
		t.Fatal("stale result")
	}
	other := base
	other.cwd += "/other"
	a.applyGitRepositories(2, other, gitDiscovery{paths: []string{"/stale"}})
	if len(a.git.repositories.paths) != 0 {
		t.Fatal("wrong base")
	}
	a.git.open = false
	a.applyGitRepositories(2, base, gitDiscovery{paths: []string{"/closed"}})
	if len(a.git.repositories.paths) != 0 {
		t.Fatal("closed result")
	}
}

func TestGitDiscoveryReachesTheWorkbenchRailWhileClosed(t *testing.T) {
	a := gitAppWithEntries()
	a.workbenchShell = true
	gitFixtureProject(a)
	base, _ := a.gitBaseTarget()
	a.git.open = false
	a.git.repositories = gitRepositories{base: base, seq: 2}
	a.applyGitRepositories(2, base, gitDiscovery{paths: []string{base.cwd, base.cwd + "/nested"}})
	if len(a.git.repositories.paths) != 2 || a.git.repositories.selected != base.cwd {
		t.Fatalf("repositories = %+v", a.git.repositories)
	}
}

func TestGitWorktreeSwitchInvalidatesDiffAndLog(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "same.go"})
	gitFixtureProject(a)
	base, _ := a.gitBaseTarget()
	a.git.req = base
	a.selectGitEntry("same.go")
	a.loadGitLog()
	diffSeq, logSeq := a.git.diffSeq, a.git.logSeq
	a.selectGitWorktree(base.cwd + "-wt")
	a.applyGitDiffResult(diffSeq, git.FileDiff{Path: "OLD"}, "")
	a.applyGitLogResult(logSeq, git.Log{Commits: []git.Commit{{Hash: "OLD"}}}, "")
	if a.git.diff.Path != "" || len(a.git.data.Log.Commits) > 0 {
		t.Fatal("worktree stale data")
	}
}

func gitFixtureProject(a *App) {
	a.projects = []Project{{ID: "git-fixture", Name: "workspace", Path: "/workspace", Machine: "box"}}
	a.selectedProjectID = "git-fixture"
}

func TestGitDiscoveryKeepsNewerWorktreeChoice(t *testing.T) {
	a := gitAppWithEntries()
	gitFixtureProject(a)
	base, _ := a.gitBaseTarget()
	a.git.repositories = gitRepositories{base: base, seq: 3}
	a.git.worktreePath, a.git.worktreeID = "/workspace/wt/topic", gitTargetID(base)
	a.applyGitRepositories(3, base, gitDiscovery{paths: []string{base.cwd}})
	target, _ := a.gitTarget()
	if target.cwd != "/workspace/wt/topic" || a.git.repositories.selected != base.cwd {
		t.Fatalf("target=%+v repository=%q", target, a.git.repositories.selected)
	}
}
