package app

import (
	"context"
	"testing"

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
