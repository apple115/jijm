package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fileChangesRunner struct{ root string }

func (r fileChangesRunner) Exec(ctx context.Context, on, cwd string, argv []string) (Result, error) {
	if on != "" || cwd != r.root || len(argv) == 0 || argv[0] != "git" {
		panic("outside temporary fixture")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	res := Result{Stdout: string(out)}
	if e, ok := err.(*exec.ExitError); ok {
		res.Code = e.ExitCode()
		res.Stderr = string(e.Stderr)
		return res, nil
	}
	return res, err
}

func TestFileChangesRealNumstat(t *testing.T) {
	root := t.TempDir()
	gitCmd := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gitCmd("init", "--quiet")
	// Seed only the temporary index/tree, without creating a commit.
	write("a [x] space.go", "old\nkeep\n")
	write("a x space.go", "separate\n")
	write("deleted.go", "gone\nsecond\n")
	gitCmd("add", "--", "a [x] space.go", "a x space.go", "deleted.go")
	cmd := exec.Command("git", "write-tree")
	cmd.Dir = root
	tree, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	// A tree reference works as HEAD for these read-only diffs; no commit is needed.
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte(strings.TrimSpace(string(tree))+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	write("a [x] space.go", "new\nkeep\nadded\n")
	gitCmd("add", "--", "a [x] space.go")
	write("a [x] space.go", "new\nkeep\nadded\nworking\n")
	write("a x space.go", "unrelated\nmore\nlines\n")
	gitCmd("rm", "--quiet", "--", "deleted.go")
	write("untracked space.go", "one\ntwo\n")
	write("binary.bin", "a\x00b")
	repo := New(fileChangesRunner{root}, "", root)
	for _, tc := range []struct {
		path     string
		add, del int
		count    bool
	}{{"a [x] space.go", 3, 1, true}, {"untracked space.go", 2, 0, true}, {"deleted.go", 0, 2, true}, {"binary.bin", 0, 0, false}} {
		got, err := repo.FileChanges(context.Background(), tc.path)
		if err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if got.Counted != tc.count || (tc.count && (got.Added != tc.add || got.Deleted != tc.del)) {
			t.Fatalf("%s = %+v", tc.path, got)
		}
		if got.Diff.Staged.Text == "" && got.Diff.Work.Text == "" {
			t.Fatalf("no patch for %s", tc.path)
		}
	}
	bytes, _ := os.ReadFile(filepath.Join(root, "a [x] space.go"))
	if string(bytes) != "new\nkeep\nadded\nworking\n" {
		t.Fatal("read-only provider modified file")
	}
}

func TestFileChangesRemoteLiteralAndTruncation(t *testing.T) {
	for _, cut := range []bool{false, true} {
		f := &fakeRunner{fn: func(args []string) (Result, error) {
			if slices.Contains(args, "ls-files") {
				return Result{Stdout: "name[x].go\x00"}, nil
			}
			if slices.Contains(args, "--numstat") {
				return Result{Stdout: "2\t1\tname[x].go\x00", Truncated: cut}, nil
			}
			return Result{Stdout: "patch", Truncated: true}, nil
		}}
		got, err := New(f, "remote-box", "/srv/project").FileChanges(context.Background(), "name[x].go")
		if err != nil || got.Counted == cut || (!cut && (got.Added != 4 || got.Deleted != 2)) {
			t.Fatalf("count %+v %v", got, err)
		}
		for _, call := range f.calls {
			if call.on != "remote-box" || call.cwd != "/srv/project" || call.argv[len(call.argv)-1] != ":(literal)name[x].go" {
				t.Fatalf("route %+v", call)
			}
		}
	}
	for _, bad := range []string{"4\t2\tcut", "-\t-\tbinary\x00", "words", "1\t2\t\x00onlyone\x00"} {
		if _, _, ok := fileNumstat(bad, false); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}
