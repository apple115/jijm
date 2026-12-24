package host

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"jijm/internal/git"
)

// fixtureRunner answers the Git commands a read issues, so both hosts can be
// fed the same repository state with no checkout on disk.
type fixtureRunner struct {
	calls []string
	// statusTruncated and logTruncated let a test pin which of the two reads
	// was cut.
	statusTruncated bool
	logTruncated    bool
	// foldFail makes the attribute read fail, which must stay best effort.
	foldFail bool
}

func (f *fixtureRunner) Exec(_ context.Context, on, cwd string, argv []string) (git.Result, error) {
	line := strings.Join(argv, " ")
	f.calls = append(f.calls, on+" "+cwd+" "+line)
	switch {
	case strings.Contains(line, " status "):
		return git.Result{Truncated: f.statusTruncated, Stdout: "## feat/parity...origin/feat/parity [ahead 2]\x00 M src/app.go\x00?? notes.md\x00"}, nil
	case strings.Contains(line, " check-attr "):
		if f.foldFail {
			return git.Result{Stderr: "fatal: attribute read failed\n", Code: 128}, nil
		}
		return git.Result{Stdout: "src/app.go\x00linguist-vendored\x00set\x00" +
			"notes.md\x00linguist-generated\x00true\x00"}, nil
	case strings.Contains(line, " diff --stat "):
		return git.Result{Stdout: " src/app.go | 2 +-\n 1 file changed, 1 insertion(+), 1 deletion(-)\n"}, nil
	case strings.Contains(line, " log "):
		return git.Result{Truncated: f.logTruncated, Stdout: "aaaabbbbccccdddd\x1faaaabbb\x1fAda\x1f1762764001\x1fada@example.com\x1fffff000000000000\x1fHEAD -> feat/parity\x1fremote commit\n"}, nil
	case strings.Contains(line, "worktree list"):
		return git.Result{Stdout: "worktree /work\nHEAD aaaabbbbccccdddd\nbranch refs/heads/feat/parity\n\nworktree /work-topic\nHEAD bbbbccccdddd0000\nbranch refs/heads/topic\n\n"}, nil
	case strings.Contains(line, "branch "):
		return git.Result{Stdout: "*\x00feat/parity\x00origin/feat/parity\x00\n \x00topic\x00\x00\n"}, nil
	case strings.Contains(line, " diff --cached "):
		return git.Result{Stdout: "diff --git a/src/app.go b/src/app.go\n--- a/src/app.go\n+++ b/src/app.go\n@@ -1 +1 @@\n-old\n+new\n"}, nil
	case strings.Contains(line, " show "):
		return git.Result{Stdout: "diff --git a/src/app.go b/src/app.go\n--- a/src/app.go\n+++ b/src/app.go\n@@ -1 +1 @@\n-old\n+new\n"}, nil
	case strings.Contains(line, " rev-parse --show-toplevel"):
		if strings.Contains(cwd, "not-a-repo") {
			return git.Result{Stderr: "fatal: not a git repository\n", Code: 128}, nil
		}
		return git.Result{Stdout: cwd + "\n"}, nil
	case strings.Contains(line, " ls "):
		return git.Result{Stdout: ".git\nsrc/\n"}, nil
	default:
		return git.Result{Stderr: "unexpected " + line, Code: 1}, nil
	}
}

// directLink answers a RemoteHost's calls from the same LocalHost, with the
// wire's JSON round trip, so the test proves the remote mapping and the local
// read agree without a network.
type directLink struct {
	host  *LocalHost
	calls []string
}

func (l *directLink) Call(ctx context.Context, method string, params, result any) error {
	l.calls = append(l.calls, method)
	p, _ := params.(map[string]any)
	projectID, _ := p["project_id"].(string)
	repo, _ := p["repo"].(string)
	ref := ProjectRef{ProjectID: projectID, Cwd: "/work"}
	switch method {
	case "git.repos":
		res, err := l.host.Git().Repos(ctx, ref)
		if err != nil {
			return err
		}
		return decodeVia(res, result)
	case "git.status":
		limit, _ := p["limit"].(int)
		res, err := l.host.Git().Status(ctx, ref, repo, limit)
		if err != nil {
			return err
		}
		return decodeVia(res, result)
	case "git.worktrees":
		res, err := l.host.Git().Worktrees(ctx, ref, repo)
		if err != nil {
			return err
		}
		return decodeVia(res, result)
	case "git.branches":
		res, err := l.host.Git().Branches(ctx, ref, repo)
		if err != nil {
			return err
		}
		return decodeVia(res, result)
	case "git.diff":
		entry, _ := decodeEntry(p["entry"])
		contextLines, _ := p["context"].(int)
		res, err := l.host.Git().FileDiff(ctx, ref, repo, entry, contextLines)
		if err != nil {
			return err
		}
		return decodeVia(res, result)
	case "git.commit":
		hash, _ := p["hash"].(string)
		contextLines, _ := p["context"].(int)
		res, err := l.host.Git().CommitDiff(ctx, ref, repo, hash, contextLines)
		if err != nil {
			return err
		}
		return decodeVia(CommitResult{
			ProjectID: projectID, Hash: hash,
			Patch: Text{Text: res.Text, Truncated: res.Truncated, Note: res.Note},
			Error: res.Error,
		}, result)
	case "git.worktree":
		contextLines, _ := p["context"].(int)
		res, err := l.host.Git().WorktreeDiff(ctx, ref, repo, contextLines)
		if err != nil {
			return err
		}
		return decodeVia(res, result)
	case "git.write":
		op, _ := p["op"].(WriteOp)
		res, err := l.host.Git().Write(ctx, ref, repo, op)
		if err != nil {
			return err
		}
		return decodeVia(res, result)
	}
	return ErrNotReady
}

// decodeVia sends one value through JSON, like the wire does.
func decodeVia(in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func decodeEntry(v any) (Entry, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return Entry{}, false
	}
	var entry Entry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return Entry{}, false
	}
	return entry, true
}

// equalJSON compares two results the way the wire would carry them.
func equalJSON(t *testing.T, a, b any) bool {
	t.Helper()
	return reflect.DeepEqual(a, b)
}

// TestLocalAndRemoteHostsAgree feeds one fixture to both implementations and
// requires identical results from every Git read.
func TestLocalAndRemoteHostsAgree(t *testing.T) {
	ctx := context.Background()
	runner := &fixtureRunner{}
	local := NewLocalHost("local", runner, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	remote := NewRemoteHost("box", &directLink{host: local}, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ref := ProjectRef{ProjectID: "proj", Machine: "", Cwd: "/work"}

	localRepos, err := local.Git().Repos(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	remoteRepos, err := remote.Git().Repos(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if !equalJSON(t, localRepos, remoteRepos) {
		t.Fatalf("repos local=%+v remote=%+v", localRepos, remoteRepos)
	}

	localStatus, err := local.Git().Status(ctx, ref, "", DefaultLogLimit)
	if err != nil {
		t.Fatal(err)
	}
	remoteStatus, err := remote.Git().Status(ctx, ref, "", DefaultLogLimit)
	if err != nil {
		t.Fatal(err)
	}
	if !equalJSON(t, localStatus, remoteStatus) {
		t.Fatalf("status local=%+v remote=%+v", localStatus, remoteStatus)
	}
	if localStatus.Branch != "feat/parity" || len(localStatus.Entries) != 2 || len(localStatus.Log) != 1 {
		t.Fatalf("fixture status = %+v", localStatus)
	}
	if localStatus.Log[0].TimeMS != 1762764001000 {
		t.Fatalf("log time = %d, want Unix milliseconds", localStatus.Log[0].TimeMS)
	}
	if localStatus.Log[0].Email != "ada@example.com" || localStatus.Log[0].Parents != "ffff000000000000" ||
		localStatus.Log[0].Refs != "HEAD -> feat/parity" {
		t.Fatalf("log fields = %+v, want email, parents and refs carried over the wire", localStatus.Log[0])
	}

	localWorktrees, err := local.Git().Worktrees(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	remoteWorktrees, err := remote.Git().Worktrees(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	if !equalJSON(t, localWorktrees, remoteWorktrees) || len(localWorktrees.Worktrees) != 2 {
		t.Fatalf("worktrees local=%+v remote=%+v", localWorktrees, remoteWorktrees)
	}

	localBranches, err := local.Git().Branches(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	remoteBranches, err := remote.Git().Branches(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	if !equalJSON(t, localBranches, remoteBranches) || len(localBranches.Branches) != 2 {
		t.Fatalf("branches local=%+v remote=%+v", localBranches, remoteBranches)
	}

	entry := Entry{X: "M", Y: " ", Path: "src/app.go"}
	localDiff, err := local.Git().FileDiff(ctx, ref, "", entry, 10)
	if err != nil {
		t.Fatal(err)
	}
	remoteDiff, err := remote.Git().FileDiff(ctx, ref, "", entry, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !equalJSON(t, localDiff, remoteDiff) {
		t.Fatalf("file diff local=%+v remote=%+v", localDiff, remoteDiff)
	}

	localCommit, err := local.Git().CommitDiff(ctx, ref, "", "aaaabbbbccccdddd", 3)
	if err != nil {
		t.Fatal(err)
	}
	remoteCommit, err := remote.Git().CommitDiff(ctx, ref, "", "aaaabbbbccccdddd", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !equalJSON(t, localCommit, remoteCommit) {
		t.Fatalf("commit diff local=%+v remote=%+v", localCommit, remoteCommit)
	}

	localTree, err := local.Git().WorktreeDiff(ctx, ref, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	remoteTree, err := remote.Git().WorktreeDiff(ctx, ref, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if !equalJSON(t, localTree, remoteTree) {
		t.Fatalf("worktree diff local=%+v remote=%+v", localTree, remoteTree)
	}
}

// TestRemoteHostCannotWrite pins the capability gate for a host that predates
// the write RPCs: it keeps every read but reports no write access, while the
// local Git domain always writes.
func TestRemoteHostCannotWrite(t *testing.T) {
	local := NewLocalHost("local", &fixtureRunner{}, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	old := NewRemoteHost("box", &directLink{host: local}, Caps{Version: HostWriteAPIVersion - 1, Domains: DomainsAll})
	if old.Git().CanWrite() {
		t.Fatal("a host below the write version reports Git CanWrite true")
	}
	if !local.Git().CanWrite() {
		t.Fatal("local Git domain reports CanWrite false")
	}
}

// TestCapsMinimumVersion pins the hello contract's client side: a host with no
// host_api (version zero) is outdated, and an omitted domain list means every
// domain is served.
func TestCapsMinimumVersion(t *testing.T) {
	old := Caps{}
	if !old.Outdated() {
		t.Fatal("a host without host_api is not outdated")
	}
	current := Caps{Version: HostAPIVersion, Domains: DomainsAll}
	if current.Outdated() {
		t.Fatal("the current host api reads as outdated")
	}
	if !current.Has(DomainGit) {
		t.Fatal("the current host does not serve Git")
	}
	if !old.Has(DomainGit) {
		t.Fatal("an omitted domain list must mean every domain")
	}
	if (Caps{Version: HostAPIVersion, Domains: DomainFiles}).Has(DomainGit) {
		t.Fatal("a host without the Git bit reports it serves Git")
	}
}

// TestReposRejectsRepositoryOutsideProject keeps the server-side boundary:
// a remote read may not name a repository outside the project root.
func TestReposRejectsRepositoryOutsideProject(t *testing.T) {
	ctx := context.Background()
	local := NewLocalHost("local", &fixtureRunner{}, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	_, err := local.Git().Status(ctx, ProjectRef{Cwd: "/work"}, "/elsewhere", 0)
	if err == nil || !strings.Contains(err.Error(), "outside project") {
		t.Fatalf("err = %v, want the outside-project refusal", err)
	}
}

// TestStatusKeepsLogTruncationSeparate pins the two truncation flags: the
// history banner follows the log command's own cut, while the status
// warning follows the working-tree read. One must not borrow the other's.
func TestStatusKeepsLogTruncationSeparate(t *testing.T) {
	ctx := context.Background()
	logCut := NewLocalHost("local", &fixtureRunner{logTruncated: true}, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	res, err := logCut.Git().Status(ctx, ProjectRef{Cwd: "/work"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !res.LogTruncated {
		t.Fatal("the log cut was not reported as LogTruncated")
	}
	if res.Truncated {
		t.Fatal("a truncated log made the status read claim truncation")
	}

	statusCut := NewLocalHost("local", &fixtureRunner{statusTruncated: true}, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	res, err = statusCut.Git().Status(ctx, ProjectRef{Cwd: "/work"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("the status cut was not reported as Truncated")
	}
	if res.LogTruncated {
		t.Fatal("a truncated status made the log read claim truncation")
	}
}

// TestStatusMarksFoldedEntries pins the attribute read on the host: a status
// row whose path .gitattributes marks as vendored or generated carries the
// reason, so every client can keep its patch folded without reading files.
func TestStatusMarksFoldedEntries(t *testing.T) {
	ctx := context.Background()
	local := NewLocalHost("local", &fixtureRunner{}, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	res, err := local.Git().Status(ctx, ProjectRef{Cwd: "/work"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 2 {
		t.Fatalf("entries = %+v, want the two fixture rows", res.Entries)
	}
	if res.Entries[0].Fold != git.FoldVendored {
		t.Errorf("src/app.go fold = %q, want vendored", res.Entries[0].Fold)
	}
	if res.Entries[1].Fold != git.FoldGenerated {
		t.Errorf("notes.md fold = %q, want generated", res.Entries[1].Fold)
	}
}

// TestStatusIgnoresFoldReadFailure keeps the mark a display nicety: when the
// attribute command fails, the status still answers with no fold and no error.
func TestStatusIgnoresFoldReadFailure(t *testing.T) {
	ctx := context.Background()
	local := NewLocalHost("local", &fixtureRunner{foldFail: true}, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	res, err := local.Git().Status(ctx, ProjectRef{Cwd: "/work"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Error != "" {
		t.Fatalf("status error = %q, want none", res.Error)
	}
	for _, e := range res.Entries {
		if e.Fold != "" {
			t.Errorf("%s fold = %q, want no mark", e.Path, e.Fold)
		}
	}
}

// TestFileDiffRejectsUnsafeEntryPaths is the argv boundary: a wire-supplied
// status entry names paths git reads, so an absolute or escaping path must be
// refused before any command runs.
func TestFileDiffRejectsUnsafeEntryPaths(t *testing.T) {
	ctx := context.Background()
	runner := &fixtureRunner{}
	local := NewLocalHost("local", runner, nil, Caps{}).WithGitRepoFactory(testGitRepoFactory)
	ref := ProjectRef{Cwd: "/work"}
	for _, path := range []string{
		"/etc/passwd", "../outside.txt", "src/../../escape.txt",
		"./src/app.go", "src//app.go", ".", "dir//",
	} {
		runner.calls = nil
		_, err := local.Git().FileDiff(ctx, ref, "", Entry{X: "?", Y: "?", Path: path}, 0)
		if !errors.Is(err, ErrGitPathInvalid) {
			t.Errorf("path %q err = %v, want ErrGitPathInvalid", path, err)
		}
		if len(runner.calls) != 0 {
			t.Errorf("path %q ran %d git commands before validation", path, len(runner.calls))
		}
	}
	// A rename's previous path is argv too, so it is validated as well.
	runner.calls = nil
	if _, err := local.Git().FileDiff(ctx, ref, "", Entry{X: "R", Y: " ", Path: "src/app.go", Orig: "../old.go"}, 0); !errors.Is(err, ErrGitPathInvalid) {
		t.Fatalf("rename orig err = %v, want ErrGitPathInvalid", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("a rejected rename ran %d git commands", len(runner.calls))
	}

	for _, path := range []string{"src/app.go", "notes/", "a/b.txt"} {
		runner.calls = nil
		if _, err := local.Git().FileDiff(ctx, ref, "", Entry{X: "M", Y: " ", Path: path}, 0); err != nil {
			t.Fatalf("safe path %q err = %v", path, err)
		}
		if len(runner.calls) == 0 {
			t.Fatalf("safe path %q ran no command", path)
		}
	}
}
