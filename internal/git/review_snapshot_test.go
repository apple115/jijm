package git

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jijm/internal/review"
)

func reviewFixture(t *testing.T) (string, *Repo) {
	t.Helper()
	root := t.TempDir()
	localGit(t, root, "init", "-q", "-b", "main")
	return root, New(execRunner{}, "", root)
}

func captureFixture(t *testing.T, repo *Repo, mode review.Mode, commit string) *review.ReviewSnapshot {
	t.Helper()
	s, err := repo.CaptureReview(context.Background(), review.Request{Owner: review.Owner{ProjectID: "p", ChatID: "c", Machine: repo.On}, Mode: mode, Commit: commit})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func reviewFile(t *testing.T, s *review.ReviewSnapshot, path string) review.File {
	t.Helper()
	for _, f := range s.Files {
		if f.Path() == path {
			return f
		}
	}
	t.Fatalf("file %q missing from snapshot", path)
	return review.File{}
}

func TestParseReviewHunksReadsCountsAndPrefixes(t *testing.T) {
	cases := []struct {
		name  string
		patch string
		want  []review.Hunk
	}{
		{name: "empty patch", patch: ""},
		{name: "no hunk", patch: "diff --git a/a b/a\n--- a/a\n+++ b/a\n"},
		{
			name:  "omitted count means one line",
			patch: "@@ -1 +1 @@\n-old\n+new\n",
			want:  []review.Hunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Lines: []string{"-old", "+new"}}},
		},
		{
			name:  "explicit counts and context",
			patch: "@@ -10,3 +10,4 @@ func f()\n one\n-two\n+TWO\n+extra\n",
			want:  []review.Hunk{{OldStart: 10, OldLines: 3, NewStart: 10, NewLines: 4, Lines: []string{" one", "-two", "+TWO", "+extra"}}},
		},
		{
			name:  "zero old count and backslash marker",
			patch: "@@ -0,0 +1,2 @@\n+a\n+b\n\\ No newline at end of file\n",
			want:  []review.Hunk{{OldStart: 0, OldLines: 0, NewStart: 1, NewLines: 2, Lines: []string{"+a", "+b", "\\ No newline at end of file"}}},
		},
		{
			name:  "second hunk and lines outside any hunk",
			patch: "diff --git a/a b/a\n@@ -1,2 +1,2 @@\n a\n-b\n+B\ndiff --git a/b b/b\n@@ -5 +5 @@\n-c\n+C\n",
			want: []review.Hunk{
				{OldStart: 1, OldLines: 2, NewStart: 1, NewLines: 2, Lines: []string{" a", "-b", "+B"}},
				{OldStart: 5, OldLines: 1, NewStart: 5, NewLines: 1, Lines: []string{"-c", "+C"}},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ParseReviewHunks(c.patch); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ParseReviewHunks(%q) = %+v, want %+v", c.patch, got, c.want)
			}
		})
	}
}

func TestReviewSnapshotNetStagedRenameAndStale(t *testing.T) {
	root, repo := reviewFixture(t)
	writeFile(t, root, "cancel.txt", "base\n")
	writeFile(t, root, "old.txt", "one\ntwo\nthree\nfour\nfive\n")
	writeFile(t, root, "gone.txt", "deleted source\n")
	localGit(t, root, "add", ".")
	localGit(t, root, "commit", "-qm", "base")
	writeFile(t, root, "cancel.txt", "staged\n")
	localGit(t, root, "add", "cancel.txt")
	writeFile(t, root, "cancel.txt", "base\n")
	localGit(t, root, "mv", "old.txt", "new.txt")
	writeFile(t, root, "new.txt", "one\nchanged\nthree\nfour\nfive\n")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "untracked"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "untracked/中文.txt", "新文件\n")
	writeFile(t, root, ":(glob)*.txt", "literal\n")

	s := captureFixture(t, repo, review.Workspace, "")
	if !s.Coverage.Complete {
		t.Fatalf("coverage: %+v", s.Coverage)
	}
	for _, f := range s.Files {
		if f.Path() == "cancel.txt" {
			t.Fatal("net review included a staged change undone in the worktree")
		}
	}
	rename := reviewFile(t, s, "new.txt")
	if rename.Old.Path != "old.txt" || rename.New.Content != "one\nchanged\nthree\nfour\nfive\n" || !strings.Contains(rename.Patch, "-two\n+changed\n") {
		t.Fatalf("rename contents: %+v", rename)
	}
	deleted := reviewFile(t, s, "gone.txt")
	if deleted.Old.Content != "deleted source\n" || deleted.New.Path != "" {
		t.Fatalf("delete: %+v", deleted)
	}
	for _, pair := range []struct {
		f    review.File
		side review.Side
		line int
	}{{rename, review.Old, 2}, {rename, review.New, 2}, {deleted, review.Old, 1}} {
		e, err := s.Evidence(pair.f.ID, pair.side, pair.line, pair.line)
		if err != nil || s.ValidateEvidence(e) != nil {
			t.Fatalf("evidence: %+v %v", e, err)
		}
	}
	if reviewFile(t, s, "untracked/中文.txt").New.Content != "新文件\n" || reviewFile(t, s, ":(glob)*.txt").New.Content != "literal\n" {
		t.Fatal("untracked or literal path read failed")
	}
	staged := captureFixture(t, repo, review.Staged, "")
	if reviewFile(t, staged, "cancel.txt").New.Content != "staged\n" || reviewFile(t, staged, "new.txt").New.Content == rename.New.Content {
		t.Fatal("index snapshot used working tree content")
	}
	fresh, err := repo.CheckReview(context.Background(), s)
	if err != nil || fresh != ReviewCurrent {
		t.Fatalf("fresh: %s %v", fresh, err)
	}
	writeFile(t, root, "new.txt", "one\nchanged again\nthree\nfour\nfive\n")
	fresh, err = repo.CheckReview(context.Background(), s)
	if err != nil || fresh != ReviewStale || rename.New.Content != reviewFile(t, s, "new.txt").New.Content {
		t.Fatalf("stale or immutable content: %s %v", fresh, err)
	}
	next := captureFixture(t, repo, review.Workspace, "")
	if next.ID == s.ID {
		t.Fatal("refresh reused old snapshot identity")
	}
}

func TestReviewSnapshotRootBinaryLargeAndUnsafeFiles(t *testing.T) {
	root, repo := reviewFixture(t)
	writeFile(t, root, "root.txt", "root\n")
	localGit(t, root, "add", ".")
	localGit(t, root, "commit", "-qm", "root")
	rootCommit := localGit(t, root, "rev-parse", "HEAD")
	s := captureFixture(t, repo, review.Commit, rootCommit)
	if s.TargetSHA != rootCommit || reviewFile(t, s, "root.txt").Old.Path != "" {
		t.Fatal("root comparison is not empty-tree to fixed commit")
	}
	writeFile(t, root, "binary", "a\x00b")
	writeFile(t, root, "large", strings.Repeat("x", 128*1024+1))
	writeFile(t, root, "many", strings.Repeat("line\n", 2100))
	if err := os.Symlink("root.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	s = captureFixture(t, repo, review.Workspace, "")
	if s.Coverage.Complete || len(s.Coverage.Omitted) != 3 {
		t.Fatalf("coverage: %+v", s.Coverage)
	}
	for _, name := range []string{"binary", "large", "link"} {
		f := reviewFile(t, s, name)
		if f.Omission == "" || f.Covered() {
			t.Fatalf("%s falsely covered", name)
		}
		if _, err := s.Evidence(f.ID, review.New, 1, 1); err == nil {
			t.Fatalf("%s falsely accepted evidence", name)
		}
	}
	many := reviewFile(t, s, "many")
	if many.PatchComplete || many.PatchOmission == "" || !many.New.Complete {
		t.Fatal("partial patch confused with complete source")
	}
	if !many.Covered() {
		t.Fatal("display limit treated as an omission")
	}
	if e, err := s.Evidence(many.ID, review.New, 1, 1); err != nil || s.ValidateEvidence(e) != nil {
		t.Fatalf("complete source behind display limit is not citable: %+v %v", e, err)
	}
	fresh, err := repo.CheckReview(context.Background(), s)
	if err != nil || fresh != ReviewUnknown {
		t.Fatalf("omitted content cannot establish current status: %s %v", fresh, err)
	}
}

func TestReviewWorkspaceIndexDeleteReconcilesNetContent(t *testing.T) {
	root, repo := reviewFixture(t)
	writeFile(t, root, "same.txt", "same\n")
	writeFile(t, root, "changed.txt", "before\n")
	writeFile(t, root, "recreated.txt", "keep\n")
	localGit(t, root, "add", ".")
	localGit(t, root, "commit", "-qm", "base")
	localGit(t, root, "rm", "-q", "--cached", "same.txt")
	localGit(t, root, "rm", "-q", "--cached", "changed.txt")
	localGit(t, root, "rm", "-q", "recreated.txt")
	writeFile(t, root, "changed.txt", "after\n")
	writeFile(t, root, "recreated.txt", "keep\n")

	s := captureFixture(t, repo, review.Workspace, "")
	if len(s.Files) != 1 {
		t.Fatalf("index deletion and untracked file should be one net entry: %+v", s.Files)
	}
	f := s.Files[0]
	if f.Path() != "changed.txt" || f.Status != "M" || f.Old.Path != "changed.txt" || f.New.Path != "changed.txt" {
		t.Fatalf("net deletion/recreate pair: %+v", f)
	}
	if f.Old.Content != "before\n" || f.New.Content != "after\n" || f.IndexStatus != "D" || f.WorkStatus != "?" {
		t.Fatalf("net contents or status: %+v", f)
	}
	for _, side := range []review.Side{review.Old, review.New} {
		e, err := s.Evidence(f.ID, side, 1, 1)
		if err != nil || s.ValidateEvidence(e) != nil {
			t.Fatalf("%s evidence: %+v %v", side, e, err)
		}
	}
	if fresh, err := repo.CheckReview(context.Background(), s); err != nil || fresh != ReviewCurrent {
		t.Fatalf("fresh: %s %v", fresh, err)
	}
}

func TestReviewDisplayTruncatedPatchStaysCurrent(t *testing.T) {
	root, repo := reviewFixture(t)
	var oldLines, newLines []string
	for i := range 1500 {
		oldLines = append(oldLines, fmt.Sprintf("old line %d\n", i))
		newLines = append(newLines, fmt.Sprintf("new line %d\n", i))
	}
	writeFile(t, root, "big.txt", strings.Join(oldLines, ""))
	localGit(t, root, "add", ".")
	localGit(t, root, "commit", "-qm", "base")
	writeFile(t, root, "big.txt", strings.Join(newLines, ""))

	s := captureFixture(t, repo, review.Workspace, "")
	f := reviewFile(t, s, "big.txt")
	if f.PatchComplete || f.PatchOmission == "" || !f.New.Complete {
		t.Fatalf("display limit state: %+v", f)
	}
	if !f.Covered() || !s.Coverage.Complete || len(s.Coverage.Omitted) != 0 {
		t.Fatalf("display limit became an omission: %+v %+v", f, s.Coverage)
	}
	if e, err := s.Evidence(f.ID, review.New, 1500, 1500); err != nil || s.ValidateEvidence(e) != nil {
		t.Fatalf("source behind display limit not citable: %+v %v", e, err)
	}
	if fresh, err := repo.CheckReview(context.Background(), s); err != nil || fresh != ReviewCurrent {
		t.Fatalf("display limit broke freshness: %s %v", fresh, err)
	}
}

func TestReviewWorkspaceAutocrlfHidesLineEndingNoise(t *testing.T) {
	root, repo := reviewFixture(t)
	localGit(t, root, "config", "core.autocrlf", "true")
	writeFile(t, root, "file.txt", "one\ntwo\nthree\n")
	localGit(t, root, "add", ".")
	localGit(t, root, "commit", "-qm", "base")
	writeFile(t, root, "file.txt", "one\r\ntwo changed\r\nthree\r\n")

	s := captureFixture(t, repo, review.Workspace, "")
	f := reviewFile(t, s, "file.txt")
	if f.Old.Content != "one\ntwo\nthree\n" || f.New.Content != "one\r\ntwo changed\r\nthree\r\n" {
		t.Fatalf("frozen bytes were normalized: %+v", f)
	}
	if !strings.Contains(f.Patch, "-two\n+two changed\n") {
		t.Fatalf("real line change missing: %q", f.Patch)
	}
	if strings.Contains(f.Patch, "-one") || strings.Contains(f.Patch, "+one") || strings.Contains(f.Patch, "\r") {
		t.Fatalf("checkout line endings shown as a rewrite: %q", f.Patch)
	}
	if !f.Covered() || !s.Coverage.Complete {
		t.Fatalf("line ending conversion prevented coverage: %+v %+v", f, s.Coverage)
	}
}

type reviewCutRunner struct{}

func (reviewCutRunner) Exec(context.Context, string, string, []string) (Result, error) {
	return Result{Stdout: `{}`, Truncated: true}, nil
}

func TestReviewSnapshotRejectsTruncatedTransport(t *testing.T) {
	repo := New(reviewCutRunner{}, "", "unused")
	if _, err := repo.CaptureReview(context.Background(), review.Request{Mode: review.Workspace}); err == nil {
		t.Fatal("truncated JSON treated as a complete snapshot")
	}
}

func TestReviewSnapshotRangeSemantics(t *testing.T) {
	root, repo := reviewFixture(t)
	writeFile(t, root, "file.txt", "base\n")
	localGit(t, root, "add", ".")
	localGit(t, root, "commit", "-qm", "base")
	base := localGit(t, root, "rev-parse", "HEAD")
	localGit(t, root, "checkout", "-qb", "side")
	writeFile(t, root, "file.txt", "side\n")
	localGit(t, root, "commit", "-qam", "side")
	target := localGit(t, root, "rev-parse", "HEAD")
	localGit(t, root, "checkout", "-q", "main")
	writeFile(t, root, "file.txt", "main\n")
	localGit(t, root, "commit", "-qam", "main")
	main := localGit(t, root, "rev-parse", "HEAD")
	req := review.Request{Mode: review.Range, Base: main, Target: "side", MergeBase: true}
	s, err := repo.CaptureReview(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if s.BaseSHA != base || s.TargetSHA != target || reviewFile(t, s, "file.txt").Old.Content != "base\n" {
		t.Fatalf("merge-base comparison: %+v", s)
	}
	req.MergeBase = false
	direct, err := repo.CaptureReview(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if direct.BaseSHA != main || reviewFile(t, direct, "file.txt").Old.Content != "main\n" || direct.ID == s.ID {
		t.Fatal("direct comparison reused merge-base scope")
	}
	writeFile(t, root, "file.txt", "live\n")
	if fresh, err := repo.CheckReview(context.Background(), s); err != nil || fresh != ReviewCurrent {
		t.Fatalf("fixed range changed with worktree: %s %v", fresh, err)
	}
}

// Exercise the actual helper process pump with a child that never writes or
// exits. A short internal deadline must terminate it, not wait for Go's timeout.
func TestReviewHelperDeadlineReapsChild(t *testing.T) {
	prefix, _, ok := strings.Cut(reviewReader, "\ntry:\n    for path in REQ")
	if !ok {
		t.Fatal("helper entry point missing")
	}
	script := prefix + `
DEADLINE = time.monotonic() + 0.15
signal.setitimer(signal.ITIMER_REAL, 6)
GIT = [sys.executable, '-I', '-c', 'import time; time.sleep(30)']
started = time.monotonic()
try:
    command([])
    raise AssertionError('child unexpectedly returned')
except (ValueError, TimeoutError):
    print(json.dumps(dict(elapsed=time.monotonic()-started, reaped=ACTIVE is None)))
`
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "python3", "-I", "-c", script, `{}`).CombinedOutput()
	if err != nil {
		t.Fatalf("helper deadline: %v %s", err, out)
	}
	var result struct {
		Elapsed float64
		Reaped  bool
	}
	if err := json.Unmarshal(out, &result); err != nil || !result.Reaped || result.Elapsed > 3 {
		t.Fatalf("child not promptly reaped: %s %v", out, err)
	}
}

func TestReviewFingerprintScopeAndLineBoundaries(t *testing.T) {
	prefix, _, _ := strings.Cut(reviewReader, "\ntry:\n    for path in REQ")
	script := prefix + `
a = dict(request=dict(mode='staged'),baseSHA='base',targetSHA='',files=[])
f = dict(id='file',old=fill(version('file','100644'),b'a\x0bb\n'),new=fill(version('file','100644'),b'c\x0bd\n'),indexStatus='M',workStatus=' ',indexBlobID='blob',omission='',patchComplete=True)
a['files']=[f]
first=fingerprint(a)
f['workStatus']='M'
assert fingerprint(a)==first
f['new']=fill(version('file','100644'),b'changed\n')
assert fingerprint(a)!=first
f['new']=fill(version('file','100644'),b'c\x0bd\n')
make_patch(f)
assert '@@ -1 +1 @@' in f['patch'],f['patch']
print('ok')
`
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "python3", "-I", "-c", script, `{}`).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatal(fmt.Sprintf("fingerprint/line semantics: %v %s", err, out))
	}
}
