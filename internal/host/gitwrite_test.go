package host

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jijm/internal/git"
)

type writeRunner struct {
	calls []string

	fail string
}

func (r *writeRunner) Exec(_ context.Context, on, cwd string, argv []string) (git.Result, error) {
	line := on + " " + cwd + " " + strings.Join(argv, " ")
	r.calls = append(r.calls, line)
	if strings.Contains(line, " rev-parse --show-toplevel") {
		return git.Result{Stdout: cwd + "\n"}, nil
	}
	if r.fail != "" && strings.Contains(line, r.fail) {
		return git.Result{Stderr: "fatal: nope\n", Code: 1}, nil
	}
	return git.Result{}, nil
}

func testGitRepoFactory(runner GitRunner, on, cwd string, contextLines int) GitRepo {
	repo := git.New(runner, on, cwd)
	repo.ContextLines = contextLines
	return repo
}

func TestLocalGitWriteStagesOnePath(t *testing.T) {
	runner := &writeRunner{}
	local := NewLocalHost("local", runner, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	result, err := local.Git().Write(context.Background(), ProjectRef{Cwd: "/work"}, "", WriteOp{Kind: WriteStage, Path: "src/app.go"})
	if err != nil || result.Error != "" {
		t.Fatalf("stage err=%v result=%+v", err, result)
	}
	if len(runner.calls) != 1 || !strings.Contains(runner.calls[0], " add -A -- src/app.go") {
		t.Fatalf("stage calls = %q", runner.calls)
	}
}

func TestLocalGitWriteKeepsGitsRefusalInTheResult(t *testing.T) {
	runner := &writeRunner{fail: " commit "}
	local := NewLocalHost("local", runner, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	result, err := local.Git().Write(context.Background(), ProjectRef{Cwd: "/work"}, "", WriteOp{Kind: WriteCommit, Message: "try"})
	if err != nil {
		t.Fatalf("commit returned a host error: %v", err)
	}
	if result.Error != "fatal: nope" {
		t.Fatalf("result = %+v, want git's stderr", result)
	}
}

func TestLocalGitWriteRefusesEscapingRequests(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		op   WriteOp
	}{
		{"stage escape", WriteOp{Kind: WriteStage, Path: "../etc/passwd"}},
		{"discard absolute", WriteOp{Kind: WriteDiscard, Path: "/etc/passwd"}},
		{"branch flag", WriteOp{Kind: WriteSwitchBranch, Name: "-f"}},
		{"worktree outside", WriteOp{Kind: WriteAddWorktree, Worktree: "/tmp/elsewhere", Branch: "topic", Create: true}},
		{"unknown kind", WriteOp{Kind: "rebase"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &writeRunner{}
			local := NewLocalHost("local", runner, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
			if _, err := local.Git().Write(ctx, ProjectRef{Cwd: "/work"}, "", tc.op); !errors.Is(err, ErrGitPathInvalid) {
				t.Fatalf("err = %v, want ErrGitPathInvalid", err)
			}
			if len(runner.calls) != 0 {
				t.Fatalf("a refused request ran commands: %q", runner.calls)
			}
		})
	}
}

func TestLocalGitWriteCreatesAWorktreeInsideTheProject(t *testing.T) {
	runner := &writeRunner{}
	local := NewLocalHost("local", runner, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	op := WriteOp{Kind: WriteAddWorktree, Worktree: "/work/topic", Branch: "topic", Create: true}
	if _, err := local.Git().Write(context.Background(), ProjectRef{Cwd: "/work"}, "", op); err != nil {
		t.Fatal(err)
	}
	last := runner.calls[len(runner.calls)-1]
	if !strings.Contains(last, " worktree add -b topic /work/topic") {
		t.Fatalf("worktree calls = %q", runner.calls)
	}
}

func TestRemoteGitWriteSpeaksTheWire(t *testing.T) {
	runner := &writeRunner{fail: " stash "}
	local := NewLocalHost("local", runner, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	link := &directLink{host: local}
	remote := NewRemoteHost("box", link, Caps{Version: HostWriteAPIVersion, Domains: DomainsAll})
	result, err := remote.Git().Write(context.Background(), ProjectRef{ProjectID: "proj"}, "",
		WriteOp{Kind: WriteStash, Message: "jijm: now"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Error != "fatal: nope" {
		t.Fatalf("result = %+v, want git's stderr through the wire", result)
	}
	if len(link.calls) == 0 || link.calls[0] != "git.write" {
		t.Fatalf("link calls = %q", link.calls)
	}
	if len(runner.calls) == 0 || !strings.Contains(runner.calls[len(runner.calls)-1], " stash push -m jijm: now") {
		t.Fatalf("runner calls = %q", runner.calls)
	}
}

func TestRemoteCanWriteFromTheWriteVersion(t *testing.T) {
	local := NewLocalHost("local", &writeRunner{}, nil, Caps{})
	current := NewRemoteHost("box", &directLink{host: local}, Caps{Version: HostWriteAPIVersion, Domains: DomainsAll})
	if !current.Git().CanWrite() {
		t.Fatal("a host at the write version reports Git CanWrite false")
	}
	old := NewRemoteHost("box", &directLink{host: local}, Caps{Version: HostWriteAPIVersion - 1, Domains: DomainsAll})
	if old.Git().CanWrite() {
		t.Fatal("a host below the write version reports Git CanWrite true")
	}
	if !local.Git().CanWrite() {
		t.Fatal("the local Git domain reports CanWrite false")
	}
}
