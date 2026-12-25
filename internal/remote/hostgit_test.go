package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/model"
)

type hostGitRunner struct {
	mu    sync.Mutex
	calls []string
}

func (r *hostGitRunner) Exec(_ context.Context, _, cwd string, argv []string) (git.Result, error) {
	line := strings.Join(argv, " ")
	r.mu.Lock()
	r.calls = append(r.calls, line)
	r.mu.Unlock()
	switch {
	case strings.Contains(line, " status "):
		return git.Result{Stdout: "## main\x00 M src/app.go\x00"}, nil
	case strings.Contains(line, " diff --stat "):
		return git.Result{Stdout: " src/app.go | 2 +-\n"}, nil
	case strings.Contains(line, " log "):
		return git.Result{Stdout: "abc1234\x1fabc1234\x1fAda\x1f1700000000\x1fa@example.com\x1f\x1f\x1ffix auth\n"}, nil
	case strings.Contains(line, "worktree list"):
		return git.Result{Stdout: "worktree /work\nHEAD abc1234\nbranch refs/heads/main\n\n"}, nil
	case strings.Contains(line, "branch "):
		return git.Result{Stdout: "*\x00main\x00\x00\n"}, nil
	case strings.Contains(line, " diff "):
		return git.Result{Stdout: "diff --git a/src/app.go b/src/app.go\n--- a/src/app.go\n+++ b/src/app.go\n@@ -1 +1 @@\n-old\n+new\n"}, nil
	case strings.Contains(line, "rev-parse --show-toplevel"):
		return git.Result{Stdout: cwd + "\n"}, nil
	case strings.Contains(line, " add -A "), strings.Contains(line, " commit -m "):
		return git.Result{}, nil
	case strings.Contains(line, "stash list"):
		return git.Result{Stdout: "stash@{0}\x00On main: wip\x001700000000\n"}, nil
	case strings.Contains(line, "stash apply"):
		return git.Result{}, nil
	case strings.HasPrefix(line, "ls "):
		return git.Result{Stdout: ".git\n"}, nil
	default:
		return git.Result{Stderr: "unexpected " + line, Code: 1}, nil
	}
}

func (r *hostGitRunner) last() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		return ""
	}
	return r.calls[len(r.calls)-1]
}

func (r *hostGitRunner) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

type hostGitTestBackend struct {
	*fakeBackend
	local  *host.LocalHost
	runner *hostGitRunner
}

func (b *hostGitTestBackend) Host() host.Host { return b.local }

func newHostGitBackend() *hostGitTestBackend {
	runner := &hostGitRunner{}
	return &hostGitTestBackend{
		fakeBackend: newFakeBackend(),
		runner:      runner,
		local: host.NewLocalHost("test", nil, func(context.Context, host.ProjectRef) (host.Target, error) {
			return host.Target{Cwd: "/work", Runner: runner}, nil
		}, host.Caps{}).WithGitRepoFactory(testGitRepoFactory),
	}
}

func testGitRepoFactory(runner host.GitRunner, on, cwd string, contextLines int) host.GitRepo {
	repo := git.New(runner, on, cwd)
	repo.ContextLines = contextLines
	return repo
}

func TestServerServesHostGitTable(t *testing.T) {
	backend := newHostGitBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	status := client.request(t, "git.status", map[string]any{"project_id": "proj-1", "limit": 5})
	if !status.OK {
		t.Fatalf("git.status failed: %+v", status.Error)
	}
	var st GitStatusResult
	if err := json.Unmarshal(status.Result, &st); err != nil {
		t.Fatal(err)
	}
	if st.Branch != "main" || len(st.Entries) != 1 || len(st.Log) != 1 {
		t.Fatalf("status = %+v", st)
	}
	if st.Log[0].TimeMS != 1700000000000 {
		t.Fatalf("log time = %d, want Unix milliseconds", st.Log[0].TimeMS)
	}

	repos := client.request(t, "git.repos", map[string]any{"project_id": "proj-1"})
	if !repos.OK {
		t.Fatalf("git.repos failed: %+v", repos.Error)
	}
	var repoResult GitReposResult
	if err := json.Unmarshal(repos.Result, &repoResult); err != nil {
		t.Fatal(err)
	}
	if repoResult.Root != "/work" || len(repoResult.Paths) != 1 || repoResult.Paths[0] != "/work" {
		t.Fatalf("repos = %+v", repoResult)
	}

	worktrees := client.request(t, "git.worktrees", map[string]any{"project_id": "proj-1"})
	if !worktrees.OK {
		t.Fatalf("git.worktrees failed: %+v", worktrees.Error)
	}
	var trees GitWorktreesResult
	if err := json.Unmarshal(worktrees.Result, &trees); err != nil {
		t.Fatal(err)
	}
	if len(trees.Worktrees) != 1 || trees.Worktrees[0].Path != "/work" || !trees.Worktrees[0].Main {
		t.Fatalf("worktrees = %+v", trees)
	}

	branches := client.request(t, "git.branches", map[string]any{"project_id": "proj-1"})
	if !branches.OK {
		t.Fatalf("git.branches failed: %+v", branches.Error)
	}
	var branchResult GitBranchesResult
	if err := json.Unmarshal(branches.Result, &branchResult); err != nil {
		t.Fatal(err)
	}
	if len(branchResult.Branches) != 1 || branchResult.Branches[0].Name != "main" ||
		!branchResult.Branches[0].Current {
		t.Fatalf("branches = %+v", branchResult)
	}

	stashes := client.request(t, "git.stashes", map[string]any{"project_id": "proj-1", "repo": "/work"})
	if !stashes.OK {
		t.Fatalf("git.stashes failed: %+v", stashes.Error)
	}
	var stashResult host.StashesResult
	if err := json.Unmarshal(stashes.Result, &stashResult); err != nil {
		t.Fatal(err)
	}
	if len(stashResult.Stashes) != 1 || stashResult.Stashes[0].Ref != "stash@{0}" ||
		stashResult.Stashes[0].TimeMS != 1700000000000 {
		t.Fatalf("stashes = %+v", stashResult)
	}

	logSearch := client.request(t, "git.log", map[string]any{
		"project_id": "proj-1", "repo": "/work", "text": "fix", "author": "Ada", "limit": 10,
	})
	if !logSearch.OK {
		t.Fatalf("git.log failed: %+v", logSearch.Error)
	}
	var logResult host.LogSearchResult
	if err := json.Unmarshal(logSearch.Result, &logResult); err != nil {
		t.Fatal(err)
	}
	if len(logResult.Commits) != 1 || logResult.Commits[0].Subject != "fix auth" {
		t.Fatalf("git.log = %+v", logResult)
	}

	diff := client.request(t, "git.diff", map[string]any{
		"project_id": "proj-1",
		"entry":      map[string]any{"x": "M", "y": " ", "path": "src/app.go"},
		"context":    10,
	})
	if !diff.OK {
		t.Fatalf("git.diff failed: %+v", diff.Error)
	}
	var fileDiff GitFileDiffResult
	if err := json.Unmarshal(diff.Result, &fileDiff); err != nil {
		t.Fatal(err)
	}
	if fileDiff.Path != "src/app.go" || fileDiff.Staged.Text == "" {
		t.Fatalf("file diff = %+v", fileDiff)
	}

	commit := client.request(t, "git.commit", map[string]any{
		"project_id": "proj-1", "hash": "abc1234", "context": 3,
	})
	if !commit.OK {
		t.Fatalf("git.commit failed: %+v", commit.Error)
	}
	var commitResult GitCommitResult
	if err := json.Unmarshal(commit.Result, &commitResult); err != nil {
		t.Fatal(err)
	}
	if commitResult.Hash != "abc1234" || commitResult.Patch.Text == "" {
		t.Fatalf("commit = %+v", commitResult)
	}

	tree := client.request(t, "git.worktree", map[string]any{"project_id": "proj-1", "context": 100})
	if !tree.OK {
		t.Fatalf("git.worktree failed: %+v", tree.Error)
	}
	var treeDiff GitFileDiffResult
	if err := json.Unmarshal(tree.Result, &treeDiff); err != nil {
		t.Fatal(err)
	}
	if treeDiff.Work.Text == "" {
		t.Fatalf("worktree diff = %+v", treeDiff)
	}

	write := client.request(t, "git.write", map[string]any{
		"project_id": "proj-1",
		"op":         map[string]any{"kind": "stage", "path": "src/app.go"},
	})
	if !write.OK {
		t.Fatalf("git.write failed: %+v", write.Error)
	}
	var writeResult host.WriteResult
	if err := json.Unmarshal(write.Result, &writeResult); err != nil {
		t.Fatal(err)
	}
	if writeResult.Error != "" {
		t.Fatalf("write result = %+v", writeResult)
	}
	if last := backend.runner.last(); !strings.Contains(last, " add -A -- src/app.go") {
		t.Fatalf("git.write ran %q", last)
	}

	apply := client.request(t, "git.write", map[string]any{
		"project_id": "proj-1",
		"op":         map[string]any{"kind": "stash_apply", "ref": "stash@{0}"},
	})
	if !apply.OK {
		t.Fatalf("stash apply failed: %+v", apply.Error)
	}
	if last := backend.runner.last(); !strings.Contains(last, "stash apply stash@{0}") {
		t.Fatalf("stash apply ran %q", last)
	}

	before := len(backend.runner.snapshot())
	escape := client.request(t, "git.write", map[string]any{
		"project_id": "proj-1",
		"op":         map[string]any{"kind": "stage", "path": "../etc/passwd"},
	})
	if escape.OK || escape.Error == nil || escape.Error.Code != "bad_request" {
		t.Fatalf("escaping git.write = %+v, want bad_request", escape)
	}
	if after := backend.runner.snapshot(); len(after) != before {
		t.Fatalf("a refused write ran %q", after[before:])
	}
}

func TestHostGitTableCoversTheDomain(t *testing.T) {
	for _, method := range []string{
		"git.repos", "git.status", "git.worktrees", "git.branches",
		"git.diff", "git.commit", "git.worktree", "git.write",
		"git.stashes", "git.log",
		"github.prs", "github.checks", "github.prCommit", "github.prActivity",
		"files.list", "files.read", "files.save", "dir.list", "github.snapshot",
	} {
		if hostMethods[method] == nil {
			t.Errorf("host table has no %s handler", method)
		}
	}
}

func TestHostErrorCodes(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{host.ErrUnknownProject, "unknown_project"},
		{host.ErrNotReady, "not_ready"},
		{host.ErrGitRepoInvalid, "bad_request"},
		{host.ErrGitPathInvalid, "bad_request"},
	}
	for _, tc := range cases {
		if got := errorCode(tc.err); got != tc.want {
			t.Errorf("errorCode(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestClampGitDiffResultBoundsUntrackedTotal(t *testing.T) {
	large := strings.Repeat("+line with some text\n", 8000)
	result := GitFileDiffResult{
		Work: GitText{Text: "diff --git a/a b/a\n"},
	}
	for i := 0; i < 12; i++ {
		result.UntrackedEntries = append(result.UntrackedEntries, GitUntrackedEntry{
			Path: "notes/file" + string(rune('a'+i)) + ".txt",
			Diff: GitText{Text: large},
		})
	}
	if gitDiffResultFits(result) {
		t.Fatal("the fixture already fits; the test proves nothing")
	}
	clamped := clampGitDiffResult(result)
	if !gitDiffResultFits(clamped) {
		raw, _ := json.Marshal(clamped)
		t.Fatalf("clamped result is %d bytes, still over the %d-byte budget", len(raw), maxFilesResultBytes)
	}
	if !clamped.Truncated {
		t.Fatal("clamped result is not marked truncated")
	}
	if len(clamped.UntrackedEntries) >= len(result.UntrackedEntries) {
		t.Fatalf("kept %d untracked entries, want fewer than %d",
			len(clamped.UntrackedEntries), len(result.UntrackedEntries))
	}
	if clamped.Work.Text != result.Work.Text {
		t.Fatal("the clamp dropped the work text before the untracked tail")
	}

	fits := GitFileDiffResult{Work: GitText{Text: "diff --git a/a b/a\n"}}
	if got := clampGitDiffResult(fits); got.Truncated {
		t.Fatal("a result that fits was marked truncated")
	}
}

func TestClampGitDiffResultCutsOversizeSections(t *testing.T) {

	escaped := strings.Repeat("\x01", maxGitTextBytes)
	result := GitFileDiffResult{
		Staged: GitText{Text: escaped},
		Work:   GitText{Text: escaped},
	}
	clamped := clampGitDiffResult(result)
	if !gitDiffResultFits(clamped) {
		raw, _ := json.Marshal(clamped)
		t.Fatalf("clamped result is %d bytes, still over the %d-byte budget", len(raw), maxFilesResultBytes)
	}
	if !clamped.Truncated || !clamped.Work.Truncated || !clamped.Staged.Truncated {
		t.Fatalf("truncation flags = result:%v work:%v staged:%v, want all true",
			clamped.Truncated, clamped.Work.Truncated, clamped.Staged.Truncated)
	}
}

type realHostGitRunner struct{}

func (realHostGitRunner) Exec(ctx context.Context, on, cwd string, argv []string) (model.GitResult, error) {
	if len(argv) == 0 {
		return model.GitResult{}, errors.New("empty argv")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
			err = nil
		}
	}
	return model.GitResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}, err
}

func runRemoteHostTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

type realHostGitBackend struct {
	*fakeBackend
	local *host.LocalHost
}

func (b *realHostGitBackend) Host() host.Host { return b.local }

func TestServerGitFullTextWithRealHostRepo(t *testing.T) {
	dir := t.TempDir()
	runRemoteHostTestGit(t, dir, "init", "-q")
	var oldLines, newLines []string
	for i := 0; i < 40; i++ {
		line := "line"
		oldLines = append(oldLines, line)
		if i == 20 {
			newLines = append(newLines, "changed")
		} else {
			newLines = append(newLines, line)
		}
	}
	path := filepath.Join(dir, "long.go")
	if err := os.WriteFile(path, []byte(strings.Join(oldLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRemoteHostTestGit(t, dir, "add", "long.go")
	runRemoteHostTestGit(t, dir, "commit", "-q", "-m", "init")
	if err := os.WriteFile(path, []byte(strings.Join(newLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := realHostGitRunner{}
	local := host.NewLocalHost("test", runner, func(context.Context, host.ProjectRef) (host.Target, error) {
		return host.Target{Cwd: dir, Runner: runner}, nil
	}, host.Caps{}).WithGitRepoFactory(testGitRepoFactory)
	backend := &realHostGitBackend{fakeBackend: newFakeBackend(), local: local}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "git.fulltext", map[string]any{
		"project_id": "proj-1",
		"sections": []map[string]any{
			{"label": "working tree: long.go", "path": "long.go"},
		},
	})
	if !resp.OK {
		t.Fatalf("git.fulltext failed: %+v", resp.Error)
	}
	var result GitFullTextResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Sections) != 1 || result.Sections[0].OldText != strings.Join(oldLines, "\n")+"\n" ||
		result.Sections[0].NewText != strings.Join(newLines, "\n")+"\n" {
		t.Fatalf("full text sections = %+v", result.Sections)
	}
}
