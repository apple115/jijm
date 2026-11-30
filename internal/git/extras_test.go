package git

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

func TestStashesLogSearchAndStashOps(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	localGit(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, "root.txt", "root\n")
	localGit(t, dir, "add", "root.txt")
	localGit(t, dir, "commit", "-qm", "root commit")
	writeFile(t, dir, "a.txt", "a\n")
	localGit(t, dir, "add", "a.txt")
	localGit(t, dir, "commit", "-qm", "add a")
	short := localGit(t, dir, "rev-parse", "--short", "HEAD")

	writeFile(t, dir, "a.txt", "a2\n")
	localGit(t, dir, "stash", "push", "-qm", "work in progress")

	repo := New(execRunner{}, "", dir)
	ctx := context.Background()

	stashes, err := repo.Stashes(ctx)
	if err != nil {
		t.Fatalf("Stashes: %v", err)
	}
	if len(stashes) != 1 {
		t.Fatalf("stashes = %+v, want one", stashes)
	}
	if stashes[0].Ref != "stash@{0}" || !strings.Contains(stashes[0].Message, "work in progress") || stashes[0].Time <= 0 {
		t.Fatalf("stash = %+v", stashes[0])
	}

	bySubject, err := repo.LogSearch(ctx, LogQuery{Text: "add a"})
	if err != nil {
		t.Fatalf("LogSearch subject: %v", err)
	}
	if len(bySubject.Commits) != 1 || bySubject.Commits[0].Subject != "add a" || !strings.HasPrefix(bySubject.Commits[0].Hash, short) {
		t.Fatalf("subject search = %+v", bySubject.Commits)
	}

	byAuthor, err := repo.LogSearch(ctx, LogQuery{Author: "Test"})
	if err != nil {
		t.Fatalf("LogSearch author: %v", err)
	}
	if len(byAuthor.Commits) < 2 {
		t.Fatalf("author search = %+v, want both commits", byAuthor.Commits)
	}
	for _, c := range byAuthor.Commits {
		if c.Author != "Test" {
			t.Fatalf("author search included %q", c.Author)
		}
	}

	bySHA, err := repo.LogSearch(ctx, LogQuery{Text: short})
	if err != nil {
		t.Fatalf("LogSearch sha: %v", err)
	}
	if len(bySHA.Commits) != 1 || bySHA.Commits[0].Subject != "add a" {
		t.Fatalf("sha search = %+v", bySHA.Commits)
	}

	limited, err := repo.LogSearch(ctx, LogQuery{Author: "Test", Limit: 1})
	if err != nil {
		t.Fatalf("LogSearch limit: %v", err)
	}
	if len(limited.Commits) != 1 {
		t.Fatalf("limited search = %d commits, want 1", len(limited.Commits))
	}

	if err := repo.StashApply(ctx, "stash@{0}"); err != nil {
		t.Fatalf("StashApply: %v", err)
	}
	if got := readFile(t, dir, "a.txt"); got != "a2\n" {
		t.Fatalf("applied a.txt = %q", got)
	}
	if list := localGit(t, dir, "stash", "list"); list == "" {
		t.Fatal("apply dropped the stash")
	}
	if err := repo.StashDrop(ctx, "stash@{0}"); err != nil {
		t.Fatalf("StashDrop: %v", err)
	}
	if list := localGit(t, dir, "stash", "list"); list != "" {
		t.Fatalf("stash list after drop = %q", list)
	}

	localGit(t, dir, "checkout", "--", "a.txt")
	writeFile(t, dir, "a.txt", "a3\n")
	localGit(t, dir, "stash", "push", "-qm", "pop me")
	if err := repo.StashPop(ctx, "stash@{0}"); err != nil {
		t.Fatalf("StashPop: %v", err)
	}
	if got := readFile(t, dir, "a.txt"); got != "a3\n" {
		t.Fatalf("popped a.txt = %q", got)
	}
	if list := localGit(t, dir, "stash", "list"); list != "" {
		t.Fatalf("stash list after pop = %q", list)
	}
}

func TestCherryPickAndCreateBranchAt(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	localGit(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, "a.txt", "base\n")
	localGit(t, dir, "add", "a.txt")
	localGit(t, dir, "commit", "-qm", "base")
	root := localGit(t, dir, "rev-parse", "HEAD")

	localGit(t, dir, "checkout", "-qb", "feature")
	writeFile(t, dir, "a.txt", "feature\n")
	localGit(t, dir, "add", "a.txt")
	localGit(t, dir, "commit", "-qm", "feature change")
	conflicting := localGit(t, dir, "rev-parse", "HEAD")

	localGit(t, dir, "checkout", "-q", "main")
	writeFile(t, dir, "a.txt", "main\n")
	localGit(t, dir, "add", "a.txt")
	localGit(t, dir, "commit", "-qm", "main change")

	repo := New(execRunner{}, "", dir)
	ctx := context.Background()

	if err := repo.CherryPick(ctx, conflicting); err == nil {
		t.Fatal("conflicting cherry-pick succeeded")
	}
	if err := repo.CherryPickAbort(ctx); err != nil {
		t.Fatalf("CherryPickAbort: %v", err)
	}
	if status := localGit(t, dir, "status", "--porcelain"); status != "" {
		t.Fatalf("worktree after abort = %q", status)
	}

	localGit(t, dir, "checkout", "-qb", "feature2")
	writeFile(t, dir, "b.txt", "b\n")
	localGit(t, dir, "add", "b.txt")
	localGit(t, dir, "commit", "-qm", "feature two")
	clean := localGit(t, dir, "rev-parse", "HEAD")
	localGit(t, dir, "checkout", "-q", "main")

	if err := repo.CherryPick(ctx, clean); err != nil {
		t.Fatalf("CherryPick: %v", err)
	}
	if got := readFile(t, dir, "b.txt"); got != "b\n" {
		t.Fatalf("b.txt = %q", got)
	}
	if subject := localGit(t, dir, "log", "-1", "--format=%s"); subject != "feature two" {
		t.Fatalf("HEAD subject = %q", subject)
	}

	if err := repo.CreateBranchAt(ctx, "from-root", root); err != nil {
		t.Fatalf("CreateBranchAt: %v", err)
	}
	if branch := localGit(t, dir, "branch", "--show-current"); branch != "from-root" {
		t.Fatalf("branch = %q", branch)
	}
	if head := localGit(t, dir, "rev-parse", "HEAD"); head != root {
		t.Fatalf("HEAD = %s, want %s", head, root)
	}
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	out, err := os.ReadFile(dir + "/" + name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(out)
}

func TestLogSearchTreatsTextLiterally(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	localGit(t, dir, "init", "-q", "-b", "main")
	for _, subject := range []string{"base", "[WIP] notes", "v1.2.3", "v1x2x3"} {
		writeFile(t, dir, "f.txt", subject+"\n")
		localGit(t, dir, "add", "f.txt")
		localGit(t, dir, "commit", "-qm", subject)
	}
	repo := New(execRunner{}, "", dir)
	ctx := context.Background()

	literal, err := repo.LogSearch(ctx, LogQuery{Text: "v1.2.3"})
	if err != nil {
		t.Fatalf("literal search: %v", err)
	}
	if len(literal.Commits) != 1 || literal.Commits[0].Subject != "v1.2.3" {
		t.Fatalf("literal search = %+v", literal.Commits)
	}
	if _, err := repo.LogSearch(ctx, LogQuery{Text: "["}); err != nil {
		t.Fatalf("unbalanced bracket errored: %v", err)
	}
}
