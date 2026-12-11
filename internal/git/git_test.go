package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

type call struct {
	on   string
	cwd  string
	argv []string
}

// fakeRunner returns one canned result and records every invocation.
type fakeRunner struct {
	result Result
	err    error
	fn     func(argv []string) (Result, error)
	calls  []call
}

func (f *fakeRunner) Exec(_ context.Context, on, cwd string, argv []string) (Result, error) {
	f.calls = append(f.calls, call{on: on, cwd: cwd, argv: slices.Clone(argv)})
	if f.fn != nil {
		return f.fn(argv)
	}
	return f.result, f.err
}

func assertArgv(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

// records builds status -z output: every field, including the branch
// header and rename's old path, ends with NUL.
func records(fields ...string) string {
	return strings.Join(fields, "\x00") + "\x00"
}

func TestStatusParsesBranchAndEntries(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: records(
		"## main...origin/main [ahead 2, behind 1]",
		" M internal/app/view.go",
		"M  internal/hc/client.go",
		"R  internal/new.go",
		"internal/old.go",
		"?? notes.txt",
	)}}
	repo := New(fake, "box:1", "/work")

	st, err := repo.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Branch != "main" || st.Upstream != "origin/main" {
		t.Errorf("branch = %q upstream = %q", st.Branch, st.Upstream)
	}
	if st.Ahead != 2 || st.Behind != 1 {
		t.Errorf("ahead = %d behind = %d", st.Ahead, st.Behind)
	}
	if st.Changed != 3 || st.Untracked != 1 {
		t.Errorf("changed = %d untracked = %d", st.Changed, st.Untracked)
	}
	if len(st.Entries) != 4 {
		t.Fatalf("entries = %d, want 4", len(st.Entries))
	}
	if e := st.Entries[0]; e.X != " " || e.Y != "M" || e.Path != "internal/app/view.go" || e.Orig != "" {
		t.Errorf("entry 0 = %+v", e)
	}
	if e := st.Entries[1]; e.X != "M" || e.Y != " " {
		t.Errorf("entry 1 = %+v", e)
	}
	if e := st.Entries[2]; e.X != "R" || e.Y != " " || e.Path != "internal/new.go" || e.Orig != "internal/old.go" {
		t.Errorf("rename entry = %+v", e)
	}
	if e := st.Entries[3]; e.X != "?" || e.Y != "?" || e.Path != "notes.txt" {
		t.Errorf("untracked entry = %+v", e)
	}

	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:1" || fake.calls[0].cwd != "/work" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"status", "--porcelain=v1", "-z", "-b",
	})
}

func TestStatusWithoutUpstream(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: records("## feature/thing")}}
	st, err := New(fake, "", "/w").Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Branch != "feature/thing" || st.Upstream != "" {
		t.Errorf("branch = %q upstream = %q", st.Branch, st.Upstream)
	}
	if st.Ahead != 0 || st.Behind != 0 {
		t.Errorf("ahead = %d behind = %d", st.Ahead, st.Behind)
	}
}

func TestStatusBranchEdges(t *testing.T) {
	cases := []struct {
		name  string
		line  string
		check func(t *testing.T, st Status)
	}{
		{
			name: "detached",
			line: records("## HEAD (no branch)"),
			check: func(t *testing.T, st Status) {
				if !st.Detached || st.Branch != "HEAD" {
					t.Errorf("detached = %v branch = %q", st.Detached, st.Branch)
				}
			},
		},
		{
			name: "unborn",
			line: records("## No commits yet on main"),
			check: func(t *testing.T, st Status) {
				if !st.NoCommits || st.Branch != "main" {
					t.Errorf("no commits = %v branch = %q", st.NoCommits, st.Branch)
				}
			},
		},
		{
			name: "upstream gone",
			line: records("## main...origin/main [gone]"),
			check: func(t *testing.T, st Status) {
				if !st.UpstreamGone || st.Upstream != "origin/main" {
					t.Errorf("gone = %v upstream = %q", st.UpstreamGone, st.Upstream)
				}
			},
		},
		{
			name: "behind only",
			line: records("## main...origin/main [behind 4]"),
			check: func(t *testing.T, st Status) {
				if st.Ahead != 0 || st.Behind != 4 {
					t.Errorf("ahead = %d behind = %d", st.Ahead, st.Behind)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{result: Result{Stdout: tc.line}}
			st, err := New(fake, "", "/w").Status(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, st)
		})
	}
}

func TestStatusEmpty(t *testing.T) {
	for _, out := range []string{"", records("## main")} {
		fake := &fakeRunner{result: Result{Stdout: out}}
		st, err := New(fake, "", "/w").Status(context.Background())
		if err != nil {
			t.Fatalf("output %q: %v", out, err)
		}
		if len(st.Entries) != 0 || st.Changed != 0 || st.Untracked != 0 {
			t.Errorf("output %q: status = %+v", out, st)
		}
	}
}

func TestStatusKeepsRunnerTruncation(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: records("## main", " M a.go"), Truncated: true}}
	st, err := New(fake, "", "/w").Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Truncated {
		t.Error("Truncated = false, want true")
	}
	if len(st.Entries) != 1 || st.Entries[0].Path != "a.go" {
		t.Errorf("entries = %+v", st.Entries)
	}
}

func TestStatusRawPaths(t *testing.T) {
	const (
		unicodeName = "新 文件.txt"
		arrowName   = "old -> name.txt"
		newArrow    = "new -> name.txt"
	)
	fake := &fakeRunner{result: Result{Stdout: records(
		"## main",
		"?? "+unicodeName,
		"R  "+newArrow,
		arrowName,
	)}}
	st, err := New(fake, "", "/w").Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 2 {
		t.Fatalf("entries = %+v", st.Entries)
	}
	if e := st.Entries[0]; e.Path != unicodeName {
		t.Errorf("unicode path = %q, want %q", e.Path, unicodeName)
	}
	if e := st.Entries[1]; e.Path != newArrow || e.Orig != arrowName {
		t.Errorf("rename = %+v", e)
	}
	if st.Untracked != 1 || st.Changed != 1 {
		t.Errorf("untracked = %d changed = %d", st.Untracked, st.Changed)
	}
}

func TestStatusTruncatedKeepsCompletePrefix(t *testing.T) {
	cases := []struct {
		name    string
		out     string
		entries int
		path    string // first entry's path, when entries > 0
	}{
		{
			name:    "partial path",
			out:     strings.Join([]string{"## main", " M done.go", " M parti"}, "\x00"),
			entries: 1,
			path:    "done.go",
		},
		{
			name:    "rename missing old path",
			out:     records("## main", " M done.go", "R  new.txt"),
			entries: 1,
			path:    "done.go",
		},
		{
			name:    "only a partial record",
			out:     " M parti",
			entries: 0,
		},
		{
			name:    "partial branch header",
			out:     "## mai",
			entries: 0,
		},
		{
			name:    "empty",
			out:     "",
			entries: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{result: Result{Stdout: tc.out, Truncated: true}}
			st, err := New(fake, "", "/w").Status(context.Background())
			if err != nil {
				t.Fatalf("truncated output must not fail: %v", err)
			}
			if !st.Truncated {
				t.Error("Truncated = false, want true")
			}
			if len(st.Entries) != tc.entries {
				t.Fatalf("entries = %+v, want %d", st.Entries, tc.entries)
			}
			if tc.entries > 0 && st.Entries[0].Path != tc.path {
				t.Errorf("path = %q, want %q", st.Entries[0].Path, tc.path)
			}
		})
	}
}

func TestStatusMalformedLine(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: "M\x00"}}
	_, err := New(fake, "", "/w").Status(context.Background())
	var perr *ParseError
	if !errors.As(err, &perr) {
		t.Fatalf("err = %v, want *ParseError", err)
	}
	if perr.What != "status" {
		t.Errorf("What = %q", perr.What)
	}
}

func TestStatusNonZeroExitKeepsStderr(t *testing.T) {
	const stderr = "fatal: not a git repository (or any of the parent directories): .git\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}
	_, err := New(fake, "", "/w").Status(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if got, want := err.Error(), strings.TrimRight(stderr, "\n"); got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	var cerr *CommandError
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, want *CommandError", err)
	}
	if cerr.Result.Code != 128 || cerr.Result.Stderr != stderr {
		t.Errorf("result = %+v", cerr.Result)
	}
}

func TestStatusTimeout(t *testing.T) {
	fake := &fakeRunner{result: Result{TimedOut: true}}
	_, err := New(fake, "", "/w").Status(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("error = %q", err)
	}
	var cerr *CommandError
	if !errors.As(err, &cerr) || !cerr.Result.TimedOut {
		t.Fatalf("TimedOut not exposed: %v", err)
	}
}

func TestTransportError(t *testing.T) {
	fake := &fakeRunner{err: context.DeadlineExceeded}
	_, err := New(fake, "", "/w").Status(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestNoRunner(t *testing.T) {
	if _, err := (&Repo{}).Status(context.Background()); !errors.Is(err, ErrNoRunner) {
		t.Fatalf("err = %v, want ErrNoRunner", err)
	}
	var nilRepo *Repo
	if _, err := nilRepo.Diff(context.Background()); !errors.Is(err, ErrNoRunner) {
		t.Fatalf("nil repo err = %v, want ErrNoRunner", err)
	}
}

func TestDiff(t *testing.T) {
	const out = "diff --git a/x b/x\n+hi\n"
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "", "/work").Diff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if diff.Text != out || diff.Truncated {
		t.Errorf("diff = %+v", diff)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--no-color",
	})
}

func TestDiffStat(t *testing.T) {
	const out = " internal/git/git.go | 10 ++++++++++\n 1 file changed, 10 insertions(+)\n"
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "", "/work").DiffStat(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if diff.Text != out || diff.Truncated {
		t.Errorf("diff = %+v", diff)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--stat", "--no-color",
	})
}

func TestDiffLineLimit(t *testing.T) {
	out := strings.Repeat("+\n", maxDiffLines+1)
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "", "/w").Diff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if got := strings.Count(diff.Text, "\n"); got != maxDiffLines {
		t.Errorf("lines = %d, want %d", got, maxDiffLines)
	}
	if diff.Text != strings.Repeat("+\n", maxDiffLines) {
		t.Error("kept text is not the first maxDiffLines lines")
	}
}

func TestDiffByteLimit(t *testing.T) {
	out := strings.Repeat("a", maxDiffBytes+1)
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "", "/w").Diff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if len(diff.Text) != maxDiffBytes {
		t.Errorf("len = %d, want %d", len(diff.Text), maxDiffBytes)
	}
}

func TestDiffByteLimitKeepsValidUTF8(t *testing.T) {
	// The cut lands inside the two-byte é, which must be dropped.
	out := strings.Repeat("a", maxDiffBytes-1) + "é" + "x"
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "", "/w").Diff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(diff.Text) {
		t.Error("truncated text is not valid UTF-8")
	}
	if !diff.Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestDiffKeepsRunnerTruncation(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: "diff\n", Truncated: true}}
	diff, err := New(fake, "", "/w").Diff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestCommitDiffArgvAndOutput(t *testing.T) {
	const out = "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n"
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "box:1", "/work").CommitDiff(context.Background(), "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if diff.Text != out || diff.Truncated {
		t.Errorf("diff = %+v", diff)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:1" || fake.calls[0].cwd != "/work" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--no-color", "--no-ext-diff", "abc123^", "abc123",
	})
}

func TestCommitDiffMergeUsesFirstParent(t *testing.T) {
	const out = "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n"
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "", "/w").CommitDiff(context.Background(), "merge")
	if err != nil {
		t.Fatal(err)
	}
	if diff.Text != out {
		t.Errorf("diff = %+v", diff)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want the parent diff only", len(fake.calls))
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--no-color", "--no-ext-diff", "merge^", "merge",
	})
}

func TestCommitDiffRootFallsBackToShow(t *testing.T) {
	const out = "diff --git a/x b/x\nnew file mode 100644\n--- /dev/null\n+++ b/x\n@@ -0,0 +1 @@\n+x\n"
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		if slices.Contains(argv, "show") {
			return Result{Stdout: out}, nil
		}
		return Result{Stderr: "fatal: ambiguous argument 'root^'\n", Code: 128}, nil
	}}
	diff, err := New(fake, "", "/w").CommitDiff(context.Background(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if diff.Text != out || diff.Truncated {
		t.Errorf("diff = %+v", diff)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("calls = %d, want the parent diff then show --root", len(fake.calls))
	}
	assertArgv(t, fake.calls[1].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"show", "--no-color", "--no-ext-diff", "--root", "--patch", "--format=", "root",
	})
}

// localGit runs git for a throwaway repository, isolated from the machine's
// configuration so a signing hook or an alias cannot change the outcome.
func localGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(dir+"/"+name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// execRunner runs the argv on this machine, the way the panel's machine
// runner would for a local target.
type execRunner struct{}

func (execRunner) Exec(ctx context.Context, on, cwd string, argv []string) (Result, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
	)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return Result{}, err
		}
		code = exitErr.ExitCode()
	}
	return Result{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}, nil
}

func TestCommitDiffRealMergeAndRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	localGit(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, "root.txt", "root\n")
	localGit(t, dir, "add", "root.txt")
	localGit(t, dir, "commit", "-qm", "root")
	root := localGit(t, dir, "rev-parse", "HEAD")

	localGit(t, dir, "checkout", "-qb", "side")
	writeFile(t, dir, "side.txt", "side\n")
	localGit(t, dir, "add", "side.txt")
	localGit(t, dir, "commit", "-qm", "side")
	localGit(t, dir, "checkout", "-q", "main")
	writeFile(t, dir, "main.txt", "main\n")
	localGit(t, dir, "add", "main.txt")
	localGit(t, dir, "commit", "-qm", "main")
	localGit(t, dir, "merge", "-q", "--no-ff", "-m", "merge side", "side")
	merge := localGit(t, dir, "rev-parse", "HEAD")

	repo := New(execRunner{}, "", dir)
	ctx := context.Background()

	rootDiff, err := repo.CommitDiff(ctx, root)
	if err != nil {
		t.Fatalf("root commit: %v", err)
	}
	if rootDiff.Text == "" || !strings.Contains(rootDiff.Text, "root.txt") {
		t.Errorf("root commit diff = %q, want the added file", rootDiff.Text)
	}

	mergeDiff, err := repo.CommitDiff(ctx, merge)
	if err != nil {
		t.Fatalf("merge commit: %v", err)
	}
	// git show prints nothing for a merge; the first-parent diff has the
	// side branch's addition.
	if mergeDiff.Text == "" || !strings.Contains(mergeDiff.Text, "side.txt") {
		t.Errorf("merge commit diff = %q, want the side branch's change", mergeDiff.Text)
	}
}

func TestCommitDiffEmptyHash(t *testing.T) {
	fake := &fakeRunner{}
	_, err := New(fake, "", "/w").CommitDiff(context.Background(), "")
	if !errors.Is(err, ErrEmptyCommit) {
		t.Fatalf("err = %v, want ErrEmptyCommit", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("calls = %d, want none", len(fake.calls))
	}
}

func TestCommitDiffLineLimit(t *testing.T) {
	out := strings.Repeat("+\n", maxDiffLines+1)
	fake := &fakeRunner{result: Result{Stdout: out}}
	diff, err := New(fake, "", "/w").CommitDiff(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if got := strings.Count(diff.Text, "\n"); got != maxDiffLines {
		t.Errorf("lines = %d, want %d", got, maxDiffLines)
	}
}

func TestCommitDiffKeepsRunnerTruncation(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: "diff\n", Truncated: true}}
	diff, err := New(fake, "", "/w").CommitDiff(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestCommitDiffErrorKeepsStderr(t *testing.T) {
	fake := &fakeRunner{result: Result{
		Stderr: "fatal: bad object abc\n", Code: 128,
	}}
	_, err := New(fake, "", "/w").CommitDiff(context.Background(), "abc")
	if err == nil {
		t.Fatal("err = nil, want the command failure")
	}
	if err.Error() != "fatal: bad object abc" {
		t.Errorf("err = %q, want git's stderr", err)
	}
}

func TestLogParsesCommits(t *testing.T) {
	out := "abc123\x1fabc\x1fAda Lovelace\x1f1700000000\x1finit commit\n" +
		"def456\x1fdef\x1fLin\x1f1700000100\x1ffix: the thing\n"
	fake := &fakeRunner{result: Result{Stdout: out}}
	log, err := New(fake, "box:2", "/w").Log(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(log.Commits) != 2 {
		t.Fatalf("commits = %d, want 2", len(log.Commits))
	}
	want := Commit{Hash: "abc123", Short: "abc", Author: "Ada Lovelace", Time: 1700000000, Subject: "init commit"}
	if log.Commits[0] != want {
		t.Errorf("commit 0 = %+v, want %+v", log.Commits[0], want)
	}
	if log.Commits[1].Subject != "fix: the thing" || log.Commits[1].Time != 1700000100 {
		t.Errorf("commit 1 = %+v", log.Commits[1])
	}
	if fake.calls[0].on != "box:2" {
		t.Errorf("on = %q", fake.calls[0].on)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"log", "-n", "6", "--no-color", "--graph", "--topo-order", "--all",
		"--format=" + logFormat,
	})
}

func TestLogDefaultLimitAndEmpty(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: ""}}
	log, err := New(fake, "", "/w").Log(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(log.Commits) != 0 || log.Truncated {
		t.Errorf("log = %+v", log)
	}
	argv := fake.calls[0].argv
	if i := slices.Index(argv, "-n"); i < 0 || i+1 >= len(argv) || argv[i+1] != "21" {
		t.Errorf("limit argv = %q", argv)
	}
}

func TestLogReportsHistoryBeyondThePage(t *testing.T) {
	subjects := []string{"one", "two", "three"}
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		limit := 0
		if i := slices.Index(argv, "-n"); i >= 0 && i+1 < len(argv) {
			limit, _ = strconv.Atoi(argv[i+1])
		}
		var b strings.Builder
		for i, subject := range subjects {
			if i >= limit {
				break
			}
			fmt.Fprintf(&b, "h%d\x1fh%d\x1fAda\x1f17000000%02d\x1f%s\n", i, i, i, subject)
		}
		return Result{Stdout: b.String()}, nil
	}}
	repo := New(fake, "", "/w")

	page, err := repo.Log(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Commits) != 2 || !page.Truncated {
		t.Fatalf("page = %d commits, truncated %v; want 2 and true", len(page.Commits), page.Truncated)
	}

	whole, err := repo.Log(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(whole.Commits) != 3 || whole.Truncated {
		t.Fatalf("whole = %d commits, truncated %v; want 3 and false", len(whole.Commits), whole.Truncated)
	}
}

func TestLogTruncated(t *testing.T) {
	const complete = "abc\x1fa\x1fAda\x1f1700000000\x1fone\n"
	cases := []struct {
		name    string
		out     string
		commits int
	}{
		{name: "at line boundary", out: complete, commits: 1},
		{name: "mid line", out: complete + "def\x1fd\x1fLin\x1f170000010", commits: 1},
		{name: "no complete line", out: "def\x1fd\x1fLin", commits: 0},
		{name: "empty", out: "", commits: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{result: Result{Stdout: tc.out, Truncated: true}}
			log, err := New(fake, "", "/w").Log(context.Background(), 2)
			if err != nil {
				t.Fatalf("truncated output must not fail: %v", err)
			}
			if !log.Truncated {
				t.Error("Truncated = false, want true")
			}
			if len(log.Commits) != tc.commits {
				t.Errorf("commits = %d, want %d", len(log.Commits), tc.commits)
			}
			if tc.commits > 0 && log.Commits[0].Hash != "abc" {
				t.Errorf("first commit = %+v", log.Commits[0])
			}
		})
	}
}

func TestLogMalformed(t *testing.T) {
	cases := []string{
		"abc\x1fa\x1fAda\x1f1700000000\n",      // missing subject
		"abc\x1fa\x1fAda\x1fnot-a-time\x1fx\n", // bad timestamp
	}
	for _, out := range cases {
		fake := &fakeRunner{result: Result{Stdout: out}}
		_, err := New(fake, "", "/w").Log(context.Background(), 1)
		var perr *ParseError
		if !errors.As(err, &perr) {
			t.Fatalf("err = %v, want *ParseError for %q", err, out)
		}
		if perr.What != "log" {
			t.Errorf("What = %q", perr.What)
		}
	}
}

func TestLogNonZeroExit(t *testing.T) {
	const stderr = "fatal: your current branch 'main' does not have any commits yet\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}
	_, err := New(fake, "", "/w").Log(context.Background(), 10)
	if got, want := err.Error(), strings.TrimRight(stderr, "\n"); got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

const (
	stagedPatch = `diff --git a/a.go b/a.go
index 111..222 100644
--- a/a.go
+++ b/a.go
@@ -1 +1 @@
-old
+new
`
	workPatch = `diff --git a/a.go b/a.go
index 222..333 100644
--- a/a.go
+++ b/a.go
@@ -1 +1 @@
+more
 `
	untrackedPatch = `diff --git a/notes.txt b/notes.txt
new file mode 100644
index 0000000..07f33c4
--- /dev/null
+++ b/notes.txt
@@ -0,0 +1,2 @@
+one
+two
`
)

func TestFileDiffReadsStagedAndWork(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " diff --cached "):
			return Result{Stdout: stagedPatch}, nil
		case strings.Contains(line, " diff "):
			return Result{Stdout: workPatch}, nil
		default:
			return Result{Stderr: "unexpected " + line, Code: 1}, nil
		}
	}}

	fd, err := New(fake, "box:1", "/work").FileDiff(context.Background(),
		Entry{X: "M", Y: "M", Path: "a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if fd.Path != "a.go" || fd.Untracked {
		t.Errorf("file diff = %+v", fd)
	}
	if fd.Staged.Text != stagedPatch || fd.Work.Text != workPatch {
		t.Errorf("staged = %q work = %q", fd.Staged.Text, fd.Work.Text)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(fake.calls))
	}
	if fake.calls[0].on != "box:1" || fake.calls[0].cwd != "/work" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--cached", "--no-color", "--no-ext-diff", "--", "a.go",
	})
	assertArgv(t, fake.calls[1].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--no-color", "--no-ext-diff", "--", "a.go",
	})
}

func TestFileDiffReadsOnlyTheChangedSide(t *testing.T) {
	cases := []struct {
		name  string
		entry Entry
		flag  string
	}{
		{name: "staged", entry: Entry{X: "A", Y: " ", Path: "a.go"}, flag: "--cached"},
		{name: "work", entry: Entry{X: " ", Y: "M", Path: "a.go"}, flag: "--no-ext-diff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{result: Result{Stdout: workPatch}}
			fd, err := New(fake, "", "/w").FileDiff(context.Background(), tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if len(fake.calls) != 1 {
				t.Fatalf("calls = %d, want 1", len(fake.calls))
			}
			if !slices.Contains(fake.calls[0].argv, tc.flag) {
				t.Errorf("argv = %q, want %q", fake.calls[0].argv, tc.flag)
			}
			if tc.name == "staged" {
				if fd.Staged.Text == "" || fd.Work.Text != "" {
					t.Errorf("file diff = %+v", fd)
				}
			} else if fd.Work.Text == "" || fd.Staged.Text != "" {
				t.Errorf("file diff = %+v", fd)
			}
		})
	}
}

func TestFileDiffUntrackedIsAnAddition(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: untrackedPatch, Code: 1}}

	fd, err := New(fake, "", "/w").FileDiff(context.Background(),
		Entry{X: "?", Y: "?", Path: "notes.txt"})
	if err != nil {
		t.Fatalf("exit 1 means the files differ, not an error: %v", err)
	}
	if !fd.Untracked || fd.Staged.Text != untrackedPatch || fd.Work.Text != "" {
		t.Errorf("file diff = %+v", fd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--no-color", "--no-ext-diff", "--no-index", "--", "/dev/null", "notes.txt",
	})
}

func TestFileDiffUntrackedDirectoryNote(t *testing.T) {
	fake := &fakeRunner{}
	fd, err := New(fake, "", "/w").FileDiff(context.Background(),
		Entry{X: "?", Y: "?", Path: "dir/"})
	if err != nil {
		t.Fatal(err)
	}
	if !fd.Untracked || fd.Staged.Text != "" || fd.Staged.Note != "untracked directory" {
		t.Errorf("file diff = %+v", fd)
	}
	if len(fake.calls) != 0 {
		t.Errorf("calls = %d, want none for a directory git cannot diff", len(fake.calls))
	}
}

func TestFileDiffUntrackedFailureKeepsStderr(t *testing.T) {
	const stderr = "fatal: Could not access 'dir'\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}

	fd, err := New(fake, "", "/w").FileDiff(context.Background(),
		Entry{X: "?", Y: "?", Path: "dir"})
	if got, want := err.Error(), strings.TrimRight(stderr, "\n"); got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if fd.Staged.Note != strings.TrimRight(stderr, "\n") {
		t.Errorf("note = %q, want git's stderr instead of a blank viewer", fd.Staged.Note)
	}
}

func TestFileDiffKeepsStagedWhenWorkFails(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		if slices.Contains(argv, "--cached") {
			return Result{Stdout: stagedPatch}, nil
		}
		return Result{Stderr: "fatal: work failed\n", Code: 128}, nil
	}}

	fd, err := New(fake, "", "/w").FileDiff(context.Background(),
		Entry{X: "M", Y: "M", Path: "a.go"})
	if err == nil || !strings.Contains(err.Error(), "fatal: work failed") {
		t.Fatalf("err = %v, want the work error", err)
	}
	if fd.Staged.Text != stagedPatch {
		t.Errorf("staged = %q, want what loaded", fd.Staged.Text)
	}
}

func TestFileDiffClampsAndReportsTruncation(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: stagedPatch, Truncated: true}}
	fd, err := New(fake, "", "/w").FileDiff(context.Background(),
		Entry{X: "M", Y: " ", Path: "a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !fd.Staged.Truncated {
		t.Error("Staged.Truncated = false, want true")
	}
}

func TestFileDiffRenamePathspecUsesBothNames(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: stagedPatch}}

	fd, err := New(fake, "", "/w").FileDiff(context.Background(),
		Entry{X: "R", Y: "R", Path: "-new.go", Orig: "-old.go"})
	if err != nil {
		t.Fatal(err)
	}
	if fd.Staged.Text != stagedPatch || fd.Work.Text != stagedPatch {
		t.Errorf("file diff = %+v", fd)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(fake.calls))
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--cached", "--no-color", "--no-ext-diff", "--", "-old.go", "-new.go",
	})
	assertArgv(t, fake.calls[1].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--no-color", "--no-ext-diff", "--", "-old.go", "-new.go",
	})
}

func TestFileDiffNoRunner(t *testing.T) {
	_, err := New(nil, "", "/w").FileDiff(context.Background(),
		Entry{X: "M", Y: "M", Path: "a.go"})
	if !errors.Is(err, ErrNoRunner) {
		t.Errorf("err = %v, want ErrNoRunner", err)
	}
}

// TestFileDiffRealRenameShowsRename covers a rename in both places it can
// land: the index after git mv, and the working tree once an intent-to-add
// path is compared with the tracked one. With only the new name as the
// pathspec, git has no old blob to compare against and prints the whole
// file as a new addition.
func TestFileDiffRealRenameShowsRename(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	localGit(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, "old.txt", "one\ntwo\nthree\n")
	localGit(t, dir, "add", "old.txt")
	localGit(t, dir, "commit", "-qm", "add old")

	localGit(t, dir, "mv", "old.txt", "new.txt")
	writeFile(t, dir, "new.txt", "one\ntwo\nthree\nfour\n")
	localGit(t, dir, "add", "new.txt")

	repo := New(execRunner{}, "", dir)
	ctx := context.Background()
	st, err := repo.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := entryNamed(st.Entries, "new.txt")
	if !ok || entry.X != "R" || entry.Orig != "old.txt" {
		t.Fatalf("status = %+v, want a staged rename from old.txt", st.Entries)
	}

	fd, err := repo.FileDiff(ctx, entry)
	if err != nil {
		t.Fatal(err)
	}
	assertRenamePatch(t, "staged", fd.Staged.Text, "old.txt", "new.txt")
	if fd.Work.Text != "" {
		t.Errorf("work = %q, want no change on top of the index", fd.Work.Text)
	}

	localGit(t, dir, "commit", "-qm", "rename")
	if err := os.Rename(dir+"/new.txt", dir+"/moved.txt"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "moved.txt", "one\ntwo\nthree\nfour\nfive\n")
	localGit(t, dir, "add", "-N", "moved.txt")

	st, err = repo.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok = entryNamed(st.Entries, "moved.txt")
	if !ok || entry.Y != "R" || entry.Orig != "new.txt" {
		t.Fatalf("status = %+v, want a worktree rename from new.txt", st.Entries)
	}

	fd, err = repo.FileDiff(ctx, entry)
	if err != nil {
		t.Fatal(err)
	}
	assertRenamePatch(t, "worktree", fd.Work.Text, "new.txt", "moved.txt")
	if fd.Staged.Text != "" {
		t.Errorf("staged = %q, want no change in the index", fd.Staged.Text)
	}
}

func entryNamed(entries []Entry, path string) (Entry, bool) {
	for _, e := range entries {
		if e.Path == path {
			return e, true
		}
	}
	return Entry{}, false
}

// assertRenamePatch checks that a patch is git's rename form, not an
// addition of the whole new file.
func assertRenamePatch(t *testing.T, where, text, from, to string) {
	t.Helper()
	for _, want := range []string{"rename from " + from, "rename to " + to} {
		if !strings.Contains(text, want) {
			t.Errorf("%s patch = %q, want %q", where, text, want)
		}
	}
	if strings.Contains(text, "new file mode") || strings.Contains(text, "--- /dev/null") {
		t.Errorf("%s patch renders the rename as an addition:\n%s", where, text)
	}
}

func TestWorktreeDiffReadsBothSections(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		switch {
		case slices.Contains(argv, "--cached"):
			return Result{Stdout: stagedPatch}, nil
		case slices.Contains(argv, "status"):
			return Result{Stdout: "## main\x00"}, nil
		default:
			return Result{Stdout: workPatch}, nil
		}
	}}

	fd, err := New(fake, "box:1", "/work").WorktreeDiff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if fd.Path != "" || fd.Untracked {
		t.Errorf("path = %q untracked = %v, want neither", fd.Path, fd.Untracked)
	}
	if fd.Staged.Text != stagedPatch || fd.Work.Text != workPatch {
		t.Errorf("staged = %q work = %q", fd.Staged.Text, fd.Work.Text)
	}
	if len(fake.calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(fake.calls))
	}
	if fake.calls[0].on != "box:1" || fake.calls[0].cwd != "/work" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--cached", "--no-color", "--no-ext-diff",
	})
	assertArgv(t, fake.calls[1].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"diff", "--no-color", "--no-ext-diff",
	})
	assertArgv(t, fake.calls[2].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"status", "--porcelain=v1", "-z", "-b",
	})
}

func TestWorktreeDiffIncludesUntracked(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		switch {
		case slices.Contains(argv, "status"):
			return Result{Stdout: "## main\x00?? new.txt\x00?? dir/\x00"}, nil
		case slices.Contains(argv, "--no-index"):
			return Result{Stdout: untrackedPatch, Code: 1}, nil
		case slices.Contains(argv, "--cached"):
			return Result{}, nil
		default:
			return Result{}, nil
		}
	}}

	fd, err := New(fake, "", "/w").WorktreeDiff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fd.UntrackedEntries) != 2 {
		t.Fatalf("untracked = %+v, want the file and the directory", fd.UntrackedEntries)
	}
	if e := fd.UntrackedEntries[0]; e.Path != "new.txt" || e.Dir || e.Diff.Text != untrackedPatch {
		t.Errorf("untracked file = %+v", e)
	}
	if e := fd.UntrackedEntries[1]; e.Path != "dir/" || !e.Dir || e.Diff.Note != "untracked directory" {
		t.Errorf("untracked directory = %+v", e)
	}
	var indexed int
	for _, c := range fake.calls {
		if slices.Contains(c.argv, "--no-index") {
			indexed++
			assertArgv(t, c.argv, []string{
				"git", "--no-pager",
				"-c", "color.ui=false",
				"-c", "core.quotePath=false",
				"diff", "--no-color", "--no-ext-diff", "--no-index", "--", "/dev/null", "new.txt",
			})
		}
	}
	if indexed != 1 {
		t.Errorf("--no-index calls = %d, want one for the regular file only", indexed)
	}
}

func TestWorktreeDiffOnlyTheChangedSection(t *testing.T) {
	cases := []struct {
		name string
		out  func(argv []string) string
		want func(t *testing.T, fd FileDiff)
	}{
		{
			name: "staged",
			out: func(argv []string) string {
				if slices.Contains(argv, "--cached") {
					return stagedPatch
				}
				return ""
			},
			want: func(t *testing.T, fd FileDiff) {
				if fd.Staged.Text == "" || fd.Work.Text != "" {
					t.Errorf("file diff = %+v", fd)
				}
			},
		},
		{
			name: "working tree",
			out: func(argv []string) string {
				if slices.Contains(argv, "--cached") || slices.Contains(argv, "status") {
					return ""
				}
				return workPatch
			},
			want: func(t *testing.T, fd FileDiff) {
				if fd.Work.Text == "" || fd.Staged.Text != "" {
					t.Errorf("file diff = %+v", fd)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{fn: func(argv []string) (Result, error) {
				return Result{Stdout: tc.out(argv)}, nil
			}}
			fd, err := New(fake, "", "/w").WorktreeDiff(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			tc.want(t, fd)
		})
	}
}

func TestWorktreeDiffClampsAndKeepsTruncation(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		if slices.Contains(argv, "status") {
			return Result{}, nil
		}
		return Result{Stdout: strings.Repeat("+\n", maxDiffLines+1), Truncated: true}, nil
	}}
	fd, err := New(fake, "", "/w").WorktreeDiff(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]Diff{"staged": fd.Staged, "work": fd.Work} {
		if !d.Truncated {
			t.Errorf("%s.Truncated = false, want true", name)
		}
		if got := strings.Count(d.Text, "\n"); got != maxDiffLines {
			t.Errorf("%s lines = %d, want %d", name, got, maxDiffLines)
		}
	}
}

func TestWorktreeDiffKeepsFirstError(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		if slices.Contains(argv, "--cached") {
			return Result{Stderr: "fatal: index failed\n", Code: 128}, nil
		}
		return Result{Stdout: workPatch}, nil
	}}
	fd, err := New(fake, "", "/w").WorktreeDiff(context.Background())
	if err == nil || !strings.Contains(err.Error(), "fatal: index failed") {
		t.Fatalf("err = %v, want the staged error", err)
	}
	if fd.Work.Text != workPatch {
		t.Errorf("work = %q, want what loaded", fd.Work.Text)
	}
}

func TestWorktreeDiffNoRunner(t *testing.T) {
	_, err := New(nil, "", "/w").WorktreeDiff(context.Background())
	if !errors.Is(err, ErrNoRunner) {
		t.Errorf("err = %v, want ErrNoRunner", err)
	}
}

func TestWorktreesParsesPorcelain(t *testing.T) {
	const out = "worktree /src/main\n" +
		"HEAD 1111111111111111111111111111111111111111\n" +
		"branch refs/heads/main\n" +
		"\n" +
		"worktree /src/feature\n" +
		"HEAD 2222222222222222222222222222222222222222\n" +
		"detached\n" +
		"locked reason here\n" +
		"\n" +
		"worktree /src/bare\n" +
		"HEAD 3333333333333333333333333333333333333333\n" +
		"bare\n" +
		"prunable gitdir file points to non-existent location\n"
	fake := &fakeRunner{result: Result{Stdout: out}}
	worktrees, err := New(fake, "box:3", "/src/main").Worktrees(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(worktrees) != 3 {
		t.Fatalf("worktrees = %+v", worktrees)
	}
	main := worktrees[0]
	if main.Path != "/src/main" || main.Branch != "main" || !main.Main ||
		main.Detached || main.Bare || main.Locked || main.Prunable {
		t.Errorf("main = %+v", main)
	}
	if main.Head != "1111111111111111111111111111111111111111" {
		t.Errorf("main head = %q", main.Head)
	}
	feature := worktrees[1]
	if feature.Path != "/src/feature" || !feature.Detached || !feature.Locked || feature.Main {
		t.Errorf("feature = %+v", feature)
	}
	bare := worktrees[2]
	if bare.Path != "/src/bare" || !bare.Bare || !bare.Prunable {
		t.Errorf("bare = %+v", bare)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:3" || fake.calls[0].cwd != "/src/main" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"worktree", "list", "--porcelain",
	})
}

func TestWorktreesEmpty(t *testing.T) {
	for _, out := range []string{"", "\n\n"} {
		fake := &fakeRunner{result: Result{Stdout: out}}
		worktrees, err := New(fake, "", "/w").Worktrees(context.Background())
		if err != nil {
			t.Fatalf("output %q: %v", out, err)
		}
		if len(worktrees) != 0 {
			t.Errorf("output %q: worktrees = %+v", out, worktrees)
		}
	}
}

func TestWorktreesBadOutput(t *testing.T) {
	cases := []string{
		"HEAD 1111111111111111111111111111111111111111\n", // no worktree line first
		"worktree /src\nHEAD 111\nnonsense\n",             // unknown key
		"worktree \nHEAD 111\n",                           // empty path
	}
	for _, out := range cases {
		fake := &fakeRunner{result: Result{Stdout: out}}
		_, err := New(fake, "", "/w").Worktrees(context.Background())
		var perr *ParseError
		if !errors.As(err, &perr) {
			t.Fatalf("output %q: err = %v, want *ParseError", out, err)
		}
		if perr.What != "worktree" {
			t.Errorf("output %q: What = %q", out, perr.What)
		}
	}
}

func TestWorktreesDropsPartialRecordWhenTruncated(t *testing.T) {
	const complete = "worktree /src/main\nHEAD 111\nbranch refs/heads/main\n"
	fake := &fakeRunner{result: Result{
		Stdout:    complete + "\nworktree /src/other\nHEAD 22",
		Truncated: true,
	}}
	worktrees, err := New(fake, "", "/w").Worktrees(context.Background())
	if err != nil {
		t.Fatalf("truncated output must not fail: %v", err)
	}
	if len(worktrees) != 1 || worktrees[0].Path != "/src/main" {
		t.Errorf("worktrees = %+v", worktrees)
	}
}

func TestWorktreesKeepsStderr(t *testing.T) {
	const stderr = "fatal: not a git repository\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}
	_, err := New(fake, "", "/w").Worktrees(context.Background())
	if got, want := err.Error(), strings.TrimRight(stderr, "\n"); got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestBranchesParsesFormat(t *testing.T) {
	const out = " \x00feat/api\x00origin/feat/api\n" +
		"*\x00main\x00origin/main\n" +
		" \x00local-only\x00\n"
	fake := &fakeRunner{result: Result{Stdout: out}}
	branches, err := New(fake, "box:2", "/src").Branches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 3 {
		t.Fatalf("branches = %+v", branches)
	}
	if branches[0].Name != "feat/api" || branches[0].Current ||
		branches[0].Upstream != "origin/feat/api" {
		t.Errorf("first = %+v", branches[0])
	}
	if branches[1].Name != "main" || !branches[1].Current ||
		branches[1].Upstream != "origin/main" {
		t.Errorf("current = %+v", branches[1])
	}
	if branches[2].Name != "local-only" || branches[2].Current ||
		branches[2].Upstream != "" {
		t.Errorf("local = %+v", branches[2])
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:2" || fake.calls[0].cwd != "/src" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"branch", "--no-column",
		"--format=%(HEAD)%00%(refname:short)%00%(upstream:short)",
	})
}

func TestBranchesEmpty(t *testing.T) {
	for _, out := range []string{"", "\n"} {
		fake := &fakeRunner{result: Result{Stdout: out}}
		branches, err := New(fake, "", "/w").Branches(context.Background())
		if err != nil {
			t.Fatalf("output %q: %v", out, err)
		}
		if len(branches) != 0 {
			t.Errorf("output %q: branches = %+v", out, branches)
		}
	}
}

func TestBranchesBadOutput(t *testing.T) {
	for _, out := range []string{
		"main\n",                 // no fields at all
		"*\x00\x00origin/main\n", // empty name
	} {
		fake := &fakeRunner{result: Result{Stdout: out}}
		branches, err := New(fake, "", "/w").Branches(context.Background())
		var perr *ParseError
		if !errors.As(err, &perr) {
			t.Fatalf("output %q: branches = %+v err = %v, want *ParseError", out, branches, err)
		}
		if perr.What != "branch" {
			t.Errorf("output %q: What = %q", out, perr.What)
		}
	}
}

func TestBranchesDropsPartialRecordWhenTruncated(t *testing.T) {
	fake := &fakeRunner{result: Result{
		Stdout:    " \x00main\x00origin/main\n \x00feat",
		Truncated: true,
	}}
	branches, err := New(fake, "", "/w").Branches(context.Background())
	if err != nil {
		t.Fatalf("truncated output must not fail: %v", err)
	}
	if len(branches) != 1 || branches[0].Name != "main" {
		t.Errorf("branches = %+v", branches)
	}
}

func TestBranchesKeepsStderr(t *testing.T) {
	const stderr = "fatal: not a git repository\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}
	_, err := New(fake, "", "/w").Branches(context.Background())
	if err == nil || err.Error() != strings.TrimRight(stderr, "\n") {
		t.Errorf("error = %v, want %q", err, strings.TrimRight(stderr, "\n"))
	}
}

func TestSwitchBranchRunsGitSwitch(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:4", "/src/wt").SwitchBranch(context.Background(), "feat/relay-go"); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:4" || fake.calls[0].cwd != "/src/wt" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"switch", "feat/relay-go",
	})
}

func TestSwitchBranchKeepsStderr(t *testing.T) {
	const stderr = "error: Your local changes to the following files would be overwritten by checkout:\n\tapp.go\nAborting\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 1}}
	err := New(fake, "", "/w").SwitchBranch(context.Background(), "feature")
	if err == nil {
		t.Fatal("a failed switch must be an error")
	}
	var cmdErr *CommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("err = %T, want *CommandError", err)
	}
	if cmdErr.Result.Stderr != stderr {
		t.Errorf("result stderr = %q, want %q", cmdErr.Result.Stderr, stderr)
	}
	if got, want := err.Error(), strings.TrimRight(stderr, "\n"); got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestSwitchBranchEmptyName(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").SwitchBranch(context.Background(), ""); !errors.Is(err, ErrEmptyBranch) {
		t.Errorf("err = %v, want ErrEmptyBranch", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("empty name ran %d commands", len(fake.calls))
	}
}

func TestFetchRunsGitFetchInTarget(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:4", "/src/wt").Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:4" || fake.calls[0].cwd != "/src/wt" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"fetch"})
}

func TestPullRunsFastForwardOnly(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:4", "/src/wt").Pull(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"pull", "--ff-only"})
}

func TestPushRunsGitPushAndKeepsStderr(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		fake := &fakeRunner{result: Result{}}
		if err := New(fake, "box:4", "/src/wt").Push(context.Background()); err != nil {
			t.Fatal(err)
		}
		assertArgv(t, fake.calls[0].argv[6:], []string{"push"})
	})
	t.Run("no upstream", func(t *testing.T) {
		const stderr = "fatal: The current branch topic has no upstream branch\n"
		fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}
		err := New(fake, "", "/w").Push(context.Background())
		if err == nil || err.Error() != strings.TrimRight(stderr, "\n") {
			t.Errorf("error = %v, want git's stderr verbatim", err)
		}
	})
}

func TestStageRunsGitAddInTarget(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:2", "/repo/wt").Stage(context.Background(), "src/a file.go"); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:2" || fake.calls[0].cwd != "/repo/wt" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"add", "-A", "--", "src/a file.go",
	})
}

func TestStageAllRunsGitAddAll(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").StageAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"add", "-A",
	})
}

func TestStageEmptyPath(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").Stage(context.Background(), ""); !errors.Is(err, ErrEmptyPath) {
		t.Errorf("err = %v, want ErrEmptyPath", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("an empty path ran %d commands", len(fake.calls))
	}
}

func TestUnstageRunsGitRestoreStaged(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:3", "/repo").Unstage(context.Background(), "-odd name.go"); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:3" || fake.calls[0].cwd != "/repo" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv, []string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
		"restore", "--staged", "--", "-odd name.go",
	})
}

func TestUnstageFallsBackOnUnbornHead(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " restore "):
			return Result{Stderr: "fatal: could not resolve 'HEAD'\n", Code: 128}, nil
		case strings.Contains(line, " rev-parse "):
			return Result{Code: 1}, nil
		default:
			return Result{}, nil
		}
	}}
	if err := New(fake, "", "/w").Unstage(context.Background(), "a.go"); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 3 {
		t.Fatalf("calls = %d, want restore, rev-parse and reset", len(fake.calls))
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"restore", "--staged", "--", "a.go"})
	assertArgv(t, fake.calls[1].argv[6:], []string{"rev-parse", "--verify", "--quiet", "HEAD"})
	assertArgv(t, fake.calls[2].argv[6:], []string{"reset", "-q", "HEAD", "--", "a.go"})
}

func TestUnstageKeepsRestoreErrorOnBornHead(t *testing.T) {
	const stderr = "error: pathspec 'gone.go' did not match any file(s) known to git\n"
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " restore "):
			return Result{Stderr: stderr, Code: 1}, nil
		case strings.Contains(line, " rev-parse "):
			return Result{Stdout: "abc123\n"}, nil
		default:
			return Result{}, nil
		}
	}}
	err := New(fake, "", "/w").Unstage(context.Background(), "gone.go")
	if err == nil || err.Error() != strings.TrimRight(stderr, "\n") {
		t.Errorf("error = %v, want the restore stderr", err)
	}
	if len(fake.calls) != 2 {
		t.Errorf("calls = %d, want no reset with a born HEAD", len(fake.calls))
	}
}

func TestUnstageAllRunsGitRestoreStagedAll(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").UnstageAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"restore", "--staged", "."})
}

func TestUnstageAllFallsBackOnUnbornHead(t *testing.T) {
	fake := &fakeRunner{fn: func(argv []string) (Result, error) {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " restore "):
			return Result{Stderr: "fatal: could not resolve 'HEAD'\n", Code: 128}, nil
		case strings.Contains(line, " rev-parse "):
			return Result{Code: 1}, nil
		default:
			return Result{}, nil
		}
	}}
	if err := New(fake, "", "/w").UnstageAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 3 {
		t.Fatalf("calls = %d, want restore, rev-parse and reset", len(fake.calls))
	}
	assertArgv(t, fake.calls[2].argv[6:], []string{"reset", "-q", "HEAD", "--", "."})
}

func TestCommitRunsGitCommitWithOneMessageElement(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	message := "fix: keep the relay alive\n\nsecond line"
	if err := New(fake, "box:9", "/repo").Commit(context.Background(), "  "+message+"  "); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:9" || fake.calls[0].cwd != "/repo" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"commit", "-m", message})
}

func TestCommitEmptyMessage(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").Commit(context.Background(), "  \n "); !errors.Is(err, ErrEmptyMessage) {
		t.Errorf("err = %v, want ErrEmptyMessage", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("an empty message ran %d commands", len(fake.calls))
	}
}

func TestCommitKeepsStderr(t *testing.T) {
	const stderr = "nothing to commit, working tree clean\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 1}}
	err := New(fake, "", "/w").Commit(context.Background(), "fix")
	if err == nil || err.Error() != strings.TrimRight(stderr, "\n") {
		t.Errorf("error = %v, want %q", err, strings.TrimRight(stderr, "\n"))
	}
}

func TestStashRunsGitStashPush(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:5", "/repo").Stash(context.Background(), "jijm: 2026-11-10 12:34:56"); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:5" || fake.calls[0].cwd != "/repo" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{
		"stash", "push", "-m", "jijm: 2026-11-10 12:34:56",
	})
}

func TestDiscardRunsGitRestoreWorktree(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:5", "/repo").Discard(context.Background(), "src/a.go"); err != nil {
		t.Fatal(err)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"restore", "--", "src/a.go"})
}

func TestDiscardEmptyPath(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").Discard(context.Background(), ""); !errors.Is(err, ErrEmptyPath) {
		t.Errorf("err = %v, want ErrEmptyPath", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("an empty path ran %d commands", len(fake.calls))
	}
}

func TestLogProbesOneBeyondTheRequestedCount(t *testing.T) {
	fake := &fakeRunner{result: Result{Stdout: ""}}
	if _, err := New(fake, "", "/w").Log(context.Background(), 200); err != nil {
		t.Fatal(err)
	}
	argv := fake.calls[0].argv
	if i := slices.Index(argv, "-n"); i < 0 || i+1 >= len(argv) || argv[i+1] != "201" {
		t.Errorf("limit argv = %q", argv)
	}
}

func TestCreateBranchRunsSwitchC(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:7", "/repo/wt").CreateBranch(context.Background(), "  feat/relay-go  "); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(fake.calls))
	}
	if fake.calls[0].on != "box:7" || fake.calls[0].cwd != "/repo/wt" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"switch", "-c", "feat/relay-go"})
}

func TestCreateBranchRejectsBlankName(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").CreateBranch(context.Background(), " \n "); !errors.Is(err, ErrEmptyBranch) {
		t.Errorf("err = %v, want ErrEmptyBranch", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("a blank name ran %d commands", len(fake.calls))
	}
}

func TestCreateBranchKeepsStderr(t *testing.T) {
	const stderr = "fatal: a branch named 'topic' already exists\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}
	err := New(fake, "", "/w").CreateBranch(context.Background(), "topic")
	if err == nil || err.Error() != strings.TrimRight(stderr, "\n") {
		t.Errorf("error = %v, want %q", err, strings.TrimRight(stderr, "\n"))
	}
}

func TestDeleteBranchRunsBranchDOrDForce(t *testing.T) {
	t.Run("safe", func(t *testing.T) {
		fake := &fakeRunner{result: Result{}}
		if err := New(fake, "box:1", "/repo").DeleteBranch(context.Background(), "topic", false); err != nil {
			t.Fatal(err)
		}
		assertArgv(t, fake.calls[0].argv[6:], []string{"branch", "-d", "topic"})
	})
	t.Run("force", func(t *testing.T) {
		fake := &fakeRunner{result: Result{}}
		if err := New(fake, "box:1", "/repo").DeleteBranch(context.Background(), "topic", true); err != nil {
			t.Fatal(err)
		}
		assertArgv(t, fake.calls[0].argv[6:], []string{"branch", "-D", "topic"})
	})
}

func TestDeleteBranchRejectsBlankName(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").DeleteBranch(context.Background(), " ", true); !errors.Is(err, ErrEmptyBranch) {
		t.Errorf("err = %v, want ErrEmptyBranch", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("a blank name ran %d commands", len(fake.calls))
	}
}

func TestAddWorktreeRunsExistingBranchForm(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "box:2", "/repo").AddWorktree(context.Background(),
		"/src/repo-topic", "topic", false); err != nil {
		t.Fatal(err)
	}
	if fake.calls[0].on != "box:2" || fake.calls[0].cwd != "/repo" {
		t.Errorf("on = %q cwd = %q", fake.calls[0].on, fake.calls[0].cwd)
	}
	assertArgv(t, fake.calls[0].argv[6:], []string{"worktree", "add", "/src/repo-topic", "topic"})
}

func TestAddWorktreeRunsNewBranchForm(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/repo").AddWorktree(context.Background(),
		"/src/repo-feat-x", "feat/x", true); err != nil {
		t.Fatal(err)
	}
	assertArgv(t, fake.calls[0].argv[6:],
		[]string{"worktree", "add", "-b", "feat/x", "/src/repo-feat-x"})
}

func TestAddWorktreeRejectsEmptyPathOrBranch(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	repo := New(fake, "", "/w")
	if err := repo.AddWorktree(context.Background(), "", "topic", false); !errors.Is(err, ErrEmptyPath) {
		t.Errorf("empty path err = %v, want ErrEmptyPath", err)
	}
	if err := repo.AddWorktree(context.Background(), "/p", " ", false); !errors.Is(err, ErrEmptyBranch) {
		t.Errorf("empty branch err = %v, want ErrEmptyBranch", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("invalid worktree ran %d commands", len(fake.calls))
	}
}

func TestAddWorktreeKeepsStderr(t *testing.T) {
	const stderr = "fatal: '/src/repo-topic' already exists\n"
	fake := &fakeRunner{result: Result{Stderr: stderr, Code: 128}}
	err := New(fake, "", "/w").AddWorktree(context.Background(), "/src/repo-topic", "topic", false)
	if err == nil || err.Error() != strings.TrimRight(stderr, "\n") {
		t.Errorf("error = %v, want %q", err, strings.TrimRight(stderr, "\n"))
	}
}

func TestRemoveWorktreeRunsWorktreeRemove(t *testing.T) {
	t.Run("safe", func(t *testing.T) {
		fake := &fakeRunner{result: Result{}}
		if err := New(fake, "box:3", "/repo").RemoveWorktree(context.Background(), "/src/repo-topic", false); err != nil {
			t.Fatal(err)
		}
		assertArgv(t, fake.calls[0].argv[6:], []string{"worktree", "remove", "/src/repo-topic"})
	})
	t.Run("force", func(t *testing.T) {
		fake := &fakeRunner{result: Result{}}
		if err := New(fake, "", "/repo").RemoveWorktree(context.Background(), "/src/repo-topic", true); err != nil {
			t.Fatal(err)
		}
		assertArgv(t, fake.calls[0].argv[6:],
			[]string{"worktree", "remove", "--force", "/src/repo-topic"})
	})
}

func TestRemoveWorktreeEmptyPath(t *testing.T) {
	fake := &fakeRunner{result: Result{}}
	if err := New(fake, "", "/w").RemoveWorktree(context.Background(), " ", false); !errors.Is(err, ErrEmptyPath) {
		t.Errorf("err = %v, want ErrEmptyPath", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("an empty path ran %d commands", len(fake.calls))
	}
}

// contextArgv is the global prefix every command shares, followed by the
// subcommand and its own arguments. It keeps the context tests readable.
func contextArgv(args ...string) []string {
	return append([]string{
		"git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false",
	}, args...)
}

// ContextLines puts --unified exactly between the subcommand's options and
// the pathspec, so every patch read widens the same way.
func TestContextLinesWidenDiffCommands(t *testing.T) {
	t.Run("diff", func(t *testing.T) {
		fake := &fakeRunner{}
		repo := New(fake, "", "/w")
		repo.ContextLines = 10
		if _, err := repo.Diff(context.Background()); err != nil {
			t.Fatal(err)
		}
		assertArgv(t, fake.calls[0].argv,
			contextArgv("diff", "--no-color", "--unified=10"))
	})

	t.Run("commit", func(t *testing.T) {
		fake := &fakeRunner{fn: func(argv []string) (Result, error) {
			if slices.Contains(argv, "show") {
				return Result{}, nil
			}
			return Result{Stderr: "fatal: bad parent\n", Code: 128}, nil
		}}
		repo := New(fake, "", "/w")
		repo.ContextLines = 10
		if _, err := repo.CommitDiff(context.Background(), "abc123"); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 2 {
			t.Fatalf("calls = %d, want the parent diff then show", len(fake.calls))
		}
		assertArgv(t, fake.calls[0].argv,
			contextArgv("diff", "--no-color", "--no-ext-diff", "--unified=10", "abc123^", "abc123"))
		assertArgv(t, fake.calls[1].argv,
			contextArgv("show", "--no-color", "--no-ext-diff", "--unified=10",
				"--root", "--patch", "--format=", "abc123"))
	})

	t.Run("file staged and work", func(t *testing.T) {
		fake := &fakeRunner{}
		repo := New(fake, "", "/w")
		repo.ContextLines = 10
		if _, err := repo.FileDiff(context.Background(),
			Entry{X: "M", Y: "M", Path: "a.go"}); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 2 {
			t.Fatalf("calls = %d, want staged then work", len(fake.calls))
		}
		assertArgv(t, fake.calls[0].argv,
			contextArgv("diff", "--cached", "--no-color", "--no-ext-diff", "--unified=10", "--", "a.go"))
		assertArgv(t, fake.calls[1].argv,
			contextArgv("diff", "--no-color", "--no-ext-diff", "--unified=10", "--", "a.go"))
	})

	t.Run("file untracked", func(t *testing.T) {
		fake := &fakeRunner{}
		repo := New(fake, "", "/w")
		repo.ContextLines = 10
		if _, err := repo.FileDiff(context.Background(),
			Entry{X: "?", Y: "?", Path: "notes.txt"}); err != nil {
			t.Fatal(err)
		}
		assertArgv(t, fake.calls[0].argv,
			contextArgv("diff", "--no-color", "--no-ext-diff", "--no-index", "--unified=10",
				"--", "/dev/null", "notes.txt"))
	})

	t.Run("worktree and its untracked files", func(t *testing.T) {
		fake := &fakeRunner{fn: func(argv []string) (Result, error) {
			switch {
			case slices.Contains(argv, "status"):
				return Result{Stdout: "## main\x00?? new.txt\x00"}, nil
			case slices.Contains(argv, "--no-index"):
				return Result{Stdout: untrackedPatch, Code: 1}, nil
			default:
				return Result{}, nil
			}
		}}
		repo := New(fake, "", "/w")
		repo.ContextLines = 10
		if _, err := repo.WorktreeDiff(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 4 {
			t.Fatalf("calls = %d, want staged, work, status, untracked", len(fake.calls))
		}
		assertArgv(t, fake.calls[0].argv,
			contextArgv("diff", "--cached", "--no-color", "--no-ext-diff", "--unified=10"))
		assertArgv(t, fake.calls[1].argv,
			contextArgv("diff", "--no-color", "--no-ext-diff", "--unified=10"))
		assertArgv(t, fake.calls[3].argv,
			contextArgv("diff", "--no-color", "--no-ext-diff", "--no-index", "--unified=10",
				"--", "/dev/null", "new.txt"))
	})
}

// Zero keeps git's own default, so every argv that worked before the
// selector existed stays byte for byte the same.
func TestContextLinesZeroKeepsGitDefault(t *testing.T) {
	fake := &fakeRunner{}
	repo := New(fake, "", "/w")
	if _, err := repo.Diff(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertArgv(t, fake.calls[0].argv, contextArgv("diff", "--no-color"))
	for _, arg := range fake.calls[0].argv {
		if strings.HasPrefix(arg, "--unified") {
			t.Errorf("argv = %q, want no unified flag for the default", fake.calls[0].argv)
		}
	}
}

// The stat view is a summary, not a patch: a context height never changes it.
func TestContextLinesLeaveDiffStatAlone(t *testing.T) {
	fake := &fakeRunner{}
	repo := New(fake, "", "/w")
	repo.ContextLines = 100
	if _, err := repo.DiffStat(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertArgv(t, fake.calls[0].argv, contextArgv("diff", "--stat", "--no-color"))
}
