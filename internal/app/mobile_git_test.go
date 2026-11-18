package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

func appGitRepos(a *App, projectID string) (remote.GitReposResult, error) {
	return a.Host().Git().Repos(context.Background(), host.ProjectRef{ProjectID: projectID})
}

func appGitStatus(a *App, projectID string, limit int) (remote.GitStatusResult, error) {
	return a.Host().Git().Status(context.Background(), host.ProjectRef{ProjectID: projectID}, "", limit)
}

func appGitStatusRepo(a *App, projectID, repo string, limit int) (remote.GitStatusResult, error) {
	return a.Host().Git().Status(context.Background(), host.ProjectRef{ProjectID: projectID}, repo, limit)
}

func appGitDiff(a *App, projectID string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	return a.Host().Git().FileDiff(context.Background(), host.ProjectRef{ProjectID: projectID}, "", entry, 0)
}

func appGitDiffRepo(a *App, projectID, repo string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	return a.Host().Git().FileDiff(context.Background(), host.ProjectRef{ProjectID: projectID}, repo, entry, 0)
}

func appGitCommit(a *App, projectID, repo, hash string, contextLines int) (remote.GitCommitResult, error) {
	res, err := a.Host().Git().CommitDiff(context.Background(), host.ProjectRef{ProjectID: projectID}, repo, hash, contextLines)
	if err != nil {
		return remote.GitCommitResult{}, err
	}
	return remote.GitCommitResult{
		ProjectID: projectID,
		Hash:      hash,
		Patch:     remote.GitText{Text: res.Text, Truncated: res.Truncated, Note: res.Note},
		Error:     res.Error,
	}, nil
}

// scriptedExecClient answers machine.exec by inspecting the argv, so one
// test can cover a whole Git read.
type scriptedExecClient struct {
	fn func(spec hc.ExecSpec) hc.ExecResult
	// errFn, when set, can fail a command the way a machine.exec spawn
	// failure does: hc reports it as an error instead of an exit code.
	errFn func(spec hc.ExecSpec) error
	specs []hc.ExecSpec
}

func (f *scriptedExecClient) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.specs = append(f.specs, spec)
	if f.errFn != nil {
		if err := f.errFn(spec); err != nil {
			return hc.ExecResult{}, err
		}
	}
	return f.fn(spec), nil
}

func testCode(n int32) *int32 { return &n }

func execOK(stdout string) hc.ExecResult {
	return hc.ExecResult{Stdout: stdout, Code: testCode(0)}
}

// remoteGitTestApp builds an App with one local project and the test seam
// for machine.exec; submit runs inline because there is no window.
func remoteGitTestApp(t *testing.T) *App {
	t.Helper()
	a := New("")
	a.post = func(fn func()) { fn() }
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "local", Path: "/work"}}
	return a
}

func TestMobileGitStatusProjection(t *testing.T) {
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return execOK("## main...origin/main [ahead 2, behind 1]\x00 M a.go\x00A  b.go\x00?? c.txt\x00")
		case strings.Contains(line, " diff --stat "):
			return execOK(" a.go | 2 ++\n b.go | 1 +\n 2 files changed, 3 insertions(+)\n")
		case strings.Contains(line, " log "):
			return execOK("abc1234\x1fabc\x1fAda\x1f1700000000\x1ffix auth\n")
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected " + line}
		}
	}}
	a.execOverride = exec

	result, err := appGitStatus(a, "proj-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.ProjectID != "proj-1" || result.Branch != "main" || result.Upstream != "origin/main" {
		t.Fatalf("status = %+v", result)
	}
	if result.Ahead != 2 || result.Behind != 1 || result.Changed != 2 || result.Untracked != 1 {
		t.Fatalf("counts = %+v", result)
	}
	wantEntries := []remote.GitEntry{
		{X: " ", Y: "M", Path: "a.go"},
		{X: "A", Y: " ", Path: "b.go"},
		{X: "?", Y: "?", Path: "c.txt"},
	}
	if len(result.Entries) != len(wantEntries) {
		t.Fatalf("entries = %+v", result.Entries)
	}
	for i, want := range wantEntries {
		if result.Entries[i] != want {
			t.Fatalf("entry %d = %+v, want %+v", i, result.Entries[i], want)
		}
	}
	if result.Stat.Text == "" || result.Stat.Truncated {
		t.Fatalf("stat = %+v", result.Stat)
	}
	if len(result.Log) != 1 {
		t.Fatalf("log = %+v", result.Log)
	}
	commit := result.Log[0]
	if commit.Hash != "abc1234" || commit.Short != "abc" || commit.Author != "Ada" ||
		commit.Subject != "fix auth" || commit.TimeMS != 1700000000000 {
		t.Fatalf("commit = %+v", commit)
	}
	if result.Error != "" {
		t.Fatalf("error = %q", result.Error)
	}

	if len(exec.specs) == 0 {
		t.Fatal("no command ran")
	}
	// A local project reaches hc as the empty address, not "local".
	if exec.specs[0].On != "" || exec.specs[0].Cwd != "/work" {
		t.Fatalf("status spec = %+v", exec.specs[0])
	}
}

func TestMobileGitStatusRemoteMachine(t *testing.T) {
	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-2", Name: "box", Machine: "box", Path: "/srv/box"}}
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK("")
	}}
	a.execOverride = exec

	if _, err := appGitStatus(a, "proj-2", 0); err != nil {
		t.Fatal(err)
	}
	if exec.specs[0].On != "box" || exec.specs[0].Cwd != "/srv/box" {
		t.Fatalf("status spec = %+v", exec.specs[0])
	}
}

func TestMobileGitStatusKeepsFirstError(t *testing.T) {
	a := remoteGitTestApp(t)
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return execOK("## main\x00")
		case strings.Contains(line, " diff --stat "):
			return hc.ExecResult{Code: testCode(128), Stderr: "fatal: diff failed\n"}
		case strings.Contains(line, " log "):
			return execOK("abc\x1fabc\x1fAda\x1f1700000000\x1ffix auth\n")
		default:
			return hc.ExecResult{Code: testCode(1)}
		}
	}}

	result, err := appGitStatus(a, "proj-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if result.Error != "fatal: diff failed" {
		t.Fatalf("error = %q", result.Error)
	}
	if result.Branch != "main" || len(result.Log) != 1 {
		t.Fatalf("other sections did not fill: %+v", result)
	}
	if result.Stat.Text != "" || result.Stat.Truncated {
		t.Fatalf("failed diffstat was installed: %+v", result.Stat)
	}
}

func TestMobileGitDiffProjection(t *testing.T) {
	a := remoteGitTestApp(t)
	patch := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n"
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK(patch)
	}}

	result, err := appGitDiff(a, "proj-1", remote.GitEntry{X: " ", Y: "M", Path: "a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != "a.go" || result.Untracked || result.Error != "" {
		t.Fatalf("diff = %+v", result)
	}
	if result.Work.Text != patch || result.Staged.Text != "" {
		t.Fatalf("sections = %+v", result)
	}
}

func TestMobileGitDiffUntracked(t *testing.T) {
	a := remoteGitTestApp(t)
	patch := "diff --git a/new.go b/new.go\nnew file mode 100644\n--- /dev/null\n+++ b/new.go\n@@ -0,0 +1 @@\n+package x\n"
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		// --no-index exits 1 when the files differ; that is not an error.
		return hc.ExecResult{Stdout: patch, Code: testCode(1)}
	}}

	result, err := appGitDiff(a, "proj-1", remote.GitEntry{X: "?", Y: "?", Path: "new.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Untracked || result.Path != "new.go" {
		t.Fatalf("diff = %+v", result)
	}
	if result.Staged.Text != patch || result.Work.Text != "" || result.Error != "" {
		t.Fatalf("sections = %+v", result)
	}
}

// TestMobileGitReposContainerDiscovery covers the host's git.repos: a
// project that is not itself a repository lists the repositories inside it,
// sorted, with the project path as Root.
func TestMobileGitReposContainerDiscovery(t *testing.T) {
	a := remoteGitTestApp(t)
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		if spec.Argv[0] == "git" {
			switch filepath.Clean(spec.Cwd) {
			case "/work/repoA", "/work/repoB":
				return execOK(spec.Cwd + "\n")
			}
			return hc.ExecResult{Code: testCode(128), Stderr: "fatal: not a git repository\n"}
		}
		switch filepath.Clean(spec.Cwd) {
		case "/work":
			return execOK("repoA/\nrepoB/\nREADME.md\n")
		case "/work/repoA", "/work/repoB":
			return execOK(".git\n")
		}
		return execOK("")
	}}

	result, err := appGitRepos(a, "proj-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.ProjectID != "proj-1" || result.Root != "/work" || result.Error != "" || result.Limited {
		t.Fatalf("repos = %+v", result)
	}
	if len(result.Paths) != 2 || result.Paths[0] != "/work/repoA" || result.Paths[1] != "/work/repoB" {
		t.Fatalf("paths = %+v, want the sorted container roots", result.Paths)
	}

	if _, err := appGitRepos(a, "missing"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("missing project err = %v, want ErrUnknownProject", err)
	}
	a.execOverride = nil
	if _, err := appGitRepos(a, "proj-1"); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("no-client err = %v, want ErrNotReady", err)
	}
}

// TestMobileGitReposSkipsRepositoryAboveRoot covers a project that is a
// subdirectory of a repository: discovery finds the parent toplevel, but that
// is not a target for this project. Reporting no repositories keeps the old
// status read at the project path.
func TestMobileGitReposSkipsRepositoryAboveRoot(t *testing.T) {
	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "sub", Machine: "local", Path: "/work/sub"}}
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		if spec.Argv[0] == "git" {
			// Git walks up from the project path to the parent repository.
			return execOK("/work\n")
		}
		return execOK("")
	}}

	result, err := appGitRepos(a, "proj-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Root != "/work/sub" {
		t.Fatalf("root = %q, want the project path", result.Root)
	}
	if len(result.Paths) != 0 {
		t.Fatalf("paths = %+v, want no repository above the project root", result.Paths)
	}
}

// TestMobileGitReposResolvesSymlinkedRoot covers a project reached through a
// symlink: Git reports physical paths, so discovery and validation must name
// the resolved root or every repository looks outside the project.
func TestMobileGitReposResolvesSymlinkedRoot(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "link", Machine: "local", Path: link}}
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		switch {
		case spec.Argv[0] == "git" && strings.Contains(strings.Join(spec.Argv, " "), "rev-parse"):
			return execOK(spec.Cwd + "\n")
		case spec.Argv[0] == "git":
			return execOK("## main\x00")
		default:
			return execOK(".git\n")
		}
	}}

	physical, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	repos, err := appGitRepos(a, "proj-1")
	if err != nil {
		t.Fatal(err)
	}
	if repos.Root != physical || len(repos.Paths) != 1 || repos.Paths[0] != physical {
		t.Fatalf("repos = %+v, want the resolved root %q", repos, physical)
	}
	if _, err := appGitStatusRepo(a, "proj-1", physical, 0); err != nil {
		t.Fatalf("status through the symlinked project: %v", err)
	}
}

// TestMobileGitRepoValidationRejectsOutsideRoot pins the host's boundary: a
// repo must be absolute and under the project root, and the host must not
// even run git for a path that escapes.
func TestMobileGitRepoValidationRejectsOutsideRoot(t *testing.T) {
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK(spec.Cwd + "\n")
	}}
	a.execOverride = exec
	entry := remote.GitEntry{X: " ", Y: "M", Path: "a.go"}

	for _, repo := range []string{"/elsewhere/repo", "../repo", "/work/../elsewhere", "repoA"} {
		if _, err := appGitStatusRepo(a, "proj-1", repo, 0); !errors.Is(err, remote.ErrGitRepoInvalid) {
			t.Fatalf("status repo %q err = %v, want ErrGitRepoInvalid", repo, err)
		}
		if _, err := appGitDiffRepo(a, "proj-1", repo, entry); !errors.Is(err, remote.ErrGitRepoInvalid) {
			t.Fatalf("diff repo %q err = %v, want ErrGitRepoInvalid", repo, err)
		}
	}
	if len(exec.specs) != 0 {
		t.Fatalf("validation ran git for a rejected path: %+v", exec.specs)
	}
}

// TestMobileGitRepoValidationRejectsNonToplevel refuses a directory inside a
// repository: Git's toplevel must be the requested path itself.
func TestMobileGitRepoValidationRejectsNonToplevel(t *testing.T) {
	a := remoteGitTestApp(t)
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK("/work/repoA\n")
	}}

	_, err := appGitStatusRepo(a, "proj-1", "/work/repoA/sub", 0)
	if !errors.Is(err, remote.ErrGitRepoInvalid) {
		t.Fatalf("subdirectory err = %v, want ErrGitRepoInvalid", err)
	}
	_, err = appGitDiffRepo(a, "proj-1", "/work/repoA/sub", remote.GitEntry{Path: "a.go"})
	if !errors.Is(err, remote.ErrGitRepoInvalid) {
		t.Fatalf("diff subdirectory err = %v, want ErrGitRepoInvalid", err)
	}
}

// TestMobileGitRepoStatusAndDiffUseRepo proves a validated repository is the
// working directory for the whole read, and that the project root validation
// runs on the same machine.
func TestMobileGitRepoStatusAndDiffUseRepo(t *testing.T) {
	a := remoteGitTestApp(t)
	patch := "diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-old\n+new\n"
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case strings.Contains(line, "rev-parse"):
			return execOK(spec.Cwd + "\n")
		case strings.Contains(line, " status "):
			return execOK("## repo-branch\x00 M b.go\x00")
		case strings.Contains(line, " diff --stat "):
			return execOK(" b.go | 2 +-\n")
		case strings.Contains(line, " log "):
			return execOK("abc1234\x1fabc\x1fAda\x1f1700000000\x1ffix\n")
		default:
			return execOK(patch)
		}
	}}
	a.execOverride = exec

	status, err := appGitStatusRepo(a, "proj-1", "/work/repoB", 0)
	if err != nil {
		t.Fatal(err)
	}
	if status.Branch != "repo-branch" || len(status.Entries) != 1 {
		t.Fatalf("status = %+v", status)
	}
	for _, spec := range exec.specs {
		if spec.Cwd != "/work/repoB" {
			t.Fatalf("git ran outside the chosen repository: %+v", spec)
		}
	}

	exec.specs = nil
	diff, err := appGitDiffRepo(a, "proj-1", "/work/repoB", remote.GitEntry{X: " ", Y: "M", Path: "b.go"})
	if err != nil {
		t.Fatal(err)
	}
	if diff.Path != "b.go" || diff.Work.Text != patch || diff.Error != "" {
		t.Fatalf("diff = %+v", diff)
	}
	for _, spec := range exec.specs {
		if spec.Cwd != "/work/repoB" {
			t.Fatalf("diff ran outside the chosen repository: %+v", spec)
		}
	}
}

func TestMobileGitUnknownProjectAndNoClient(t *testing.T) {
	a := remoteGitTestApp(t)
	if _, err := appGitStatus(a, "missing", 0); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("status err = %v, want ErrUnknownProject", err)
	}
	if _, err := appGitDiff(a, "missing", remote.GitEntry{Path: "a.go"}); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("diff err = %v, want ErrUnknownProject", err)
	}
	if _, err := appGitCommit(a, "missing", "", "abc1234", 0); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("commit err = %v, want ErrUnknownProject", err)
	}

	a.execOverride = nil
	a.hc = nil
	if _, err := appGitStatus(a, "proj-1", 0); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("no-client err = %v, want ErrNotReady", err)
	}
}

// TestMobileGitStatusLogLimit proves the history page the client asks for
// reaches repo.Log: an omitted limit keeps the panel's first page, and a
// larger one is clamped to the panel's cap.
func TestMobileGitStatusLogLimit(t *testing.T) {
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK("")
	}}
	a.execOverride = exec

	logLimit := func() string {
		t.Helper()
		for _, spec := range exec.specs {
			for i, arg := range spec.Argv {
				if arg == "log" && i+2 < len(spec.Argv) && spec.Argv[i+1] == "-n" {
					return spec.Argv[i+2]
				}
			}
		}
		t.Fatalf("no log command ran: %+v", exec.specs)
		return ""
	}

	for _, test := range []struct {
		name  string
		limit int
		want  string
	}{
		{"omitted", 0, "20"},
		{"one page", gitLogLimit, "20"},
		{"two pages", 2 * gitLogLimit, "40"},
		{"past the cap", gitLogMax + 50, "200"},
	} {
		exec.specs = nil
		if _, err := appGitStatus(a, "proj-1", test.limit); err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if got := logLimit(); got != test.want {
			t.Fatalf("%s: log -n %s, want %s", test.name, got, test.want)
		}
	}
}

// TestMobileGitCommitProjection covers git.commit: a valid repository is
// validated and then read with the client's context height, and the patch
// keeps the same projection git.diff uses.
func TestMobileGitCommitProjection(t *testing.T) {
	a := remoteGitTestApp(t)
	patch := "diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-old\n+new\n"
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		if strings.Contains(line, "rev-parse") {
			return execOK(spec.Cwd + "\n")
		}
		return execOK(patch)
	}}
	a.execOverride = exec

	result, err := appGitCommit(a, "proj-1", "/work/repoB", "abc1234", 10)
	if err != nil {
		t.Fatal(err)
	}
	if result.ProjectID != "proj-1" || result.Hash != "abc1234" || result.Error != "" {
		t.Fatalf("commit = %+v", result)
	}
	if result.Patch.Text != patch || result.Patch.Truncated || result.Patch.Note != "" {
		t.Fatalf("patch = %+v", result.Patch)
	}
	var sawUnified bool
	for _, spec := range exec.specs {
		if spec.Cwd != "/work/repoB" {
			t.Fatalf("commit ran outside the chosen repository: %+v", spec)
		}
		if strings.Contains(strings.Join(spec.Argv, " "), "--unified=10") {
			sawUnified = true
		}
	}
	if !sawUnified {
		t.Fatalf("commit did not use the requested context: %+v", exec.specs)
	}

	// The project root is the target when the client names no repository.
	exec.specs = nil
	if _, err := appGitCommit(a, "proj-1", "", "abc1234", 0); err != nil {
		t.Fatal(err)
	}
	for _, spec := range exec.specs {
		if spec.Cwd != "/work" {
			t.Fatalf("commit ran outside the project root: %+v", spec)
		}
		if strings.Contains(strings.Join(spec.Argv, " "), "--unified") {
			t.Fatalf("zero context still passed --unified: %+v", spec)
		}
	}
}

// TestMobileGitCommitRejectsInvalidRepo pins git.commit's boundary: the same
// validation git.status and git.diff use, before any commit is read.
func TestMobileGitCommitRejectsInvalidRepo(t *testing.T) {
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK(spec.Cwd + "\n")
	}}
	a.execOverride = exec

	for _, repo := range []string{"/elsewhere/repo", "../repo", "/work/../elsewhere", "repoA"} {
		if _, err := appGitCommit(a, "proj-1", repo, "abc1234", 0); !errors.Is(err, remote.ErrGitRepoInvalid) {
			t.Fatalf("commit repo %q err = %v, want ErrGitRepoInvalid", repo, err)
		}
	}
	if len(exec.specs) != 0 {
		t.Fatalf("validation ran git for a rejected path: %+v", exec.specs)
	}
}
