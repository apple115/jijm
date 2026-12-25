package host

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/model"
)

type localGitExecRunner struct{}

func (localGitExecRunner) Exec(ctx context.Context, on, cwd string, argv []string) (model.GitResult, error) {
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

func runHostTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestLocalGitFullTextsWorktreeAndCommit(t *testing.T) {
	dir := t.TempDir()
	runHostTestGit(t, dir, "init", "-q")
	var oldLines, midLines, newLines []string
	for i := 0; i < 40; i++ {
		line := "line"
		oldLines = append(oldLines, line)
		if i == 20 {
			midLines = append(midLines, "mid")
		} else {
			midLines = append(midLines, line)
		}
		if i == 21 {
			newLines = append(newLines, "new")
		} else {
			newLines = append(newLines, midLines[i])
		}
	}
	path := filepath.Join(dir, "long.go")
	if err := os.WriteFile(path, []byte(strings.Join(oldLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runHostTestGit(t, dir, "add", "long.go")
	runHostTestGit(t, dir, "commit", "-q", "-m", "one")
	if err := os.WriteFile(path, []byte(strings.Join(midLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runHostTestGit(t, dir, "add", "long.go")
	runHostTestGit(t, dir, "commit", "-q", "-m", "two")
	commit := runHostTestGit(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(path, []byte(strings.Join(newLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	local := NewLocalHost("local", localGitExecRunner{}, nil, Caps{})
	ref := ProjectRef{ProjectID: "p1", Cwd: dir}
	ctx := context.Background()

	commitRes, err := local.Git().FullTexts(ctx, ref, "", GitFullTextRequest{
		Commit:   commit,
		Sections: []GitFullTextSection{{Label: "long.go", Path: "long.go"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(commitRes.Sections) != 1 {
		t.Fatalf("commit sections = %+v", commitRes.Sections)
	}
	if got := commitRes.Sections[0]; got.OldText != strings.Join(oldLines, "\n")+"\n" ||
		got.NewText != strings.Join(midLines, "\n")+"\n" {
		t.Fatalf("commit full text mismatch: old=%d new=%d", len(got.OldText), len(got.NewText))
	}

	workRes, err := local.Git().FullTexts(ctx, ref, "", GitFullTextRequest{
		Sections: []GitFullTextSection{{Label: "working tree: long.go", Path: "long.go"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(workRes.Sections) != 1 {
		t.Fatalf("worktree sections = %+v", workRes.Sections)
	}
	if got := workRes.Sections[0]; got.OldText != strings.Join(midLines, "\n")+"\n" ||
		got.NewText != strings.Join(newLines, "\n")+"\n" {
		t.Fatalf("worktree full text mismatch: old=%d new=%d", len(got.OldText), len(got.NewText))
	}
}

func TestLocalGitFullTextsSkipsOversizedAndOverBudget(t *testing.T) {
	dir := t.TempDir()
	runHostTestGit(t, dir, "init", "-q")
	bigLine := strings.Repeat("a\n", GitFullTextMaxBytes/2)
	changedLine := "b\n" + strings.Repeat("a\n", GitFullTextMaxBytes/2-1)
	var sections []GitFullTextSection
	for i := 0; i < 17; i++ {
		name := "f" + string(rune('a'+i)) + ".go"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(bigLine), 0o644); err != nil {
			t.Fatal(err)
		}
		sections = append(sections, GitFullTextSection{Label: "working tree: " + name, Path: name})
	}
	hugePath := filepath.Join(dir, "huge.go")
	if err := os.WriteFile(hugePath, []byte(bigLine+"x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runHostTestGit(t, dir, "add", ".")
	runHostTestGit(t, dir, "commit", "-q", "-m", "init")
	for i := 0; i < 17; i++ {
		name := "f" + string(rune('a'+i)) + ".go"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(changedLine), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(hugePath, []byte("b\n"+strings.Repeat("a\n", GitFullTextMaxBytes/2-1)+"x"), 0o644); err != nil {
		t.Fatal(err)
	}

	local := NewLocalHost("local", localGitExecRunner{}, nil, Caps{})
	ref := ProjectRef{ProjectID: "p1", Cwd: dir}
	res, err := local.Git().FullTexts(context.Background(), ref, "", GitFullTextRequest{Sections: sections})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sections) != 0 {
		t.Fatalf("over-budget full texts = %d, want none", len(res.Sections))
	}
	huge, err := local.Git().FullTexts(context.Background(), ref, "", GitFullTextRequest{
		Sections: []GitFullTextSection{{Label: "working tree: huge.go", Path: "huge.go"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(huge.Sections) != 0 {
		t.Fatalf("oversized full texts = %d, want none", len(huge.Sections))
	}
}
