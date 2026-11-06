package git

import (
	"context"
	"strings"
	"testing"
)

func TestLogRealMergeGraphAndRawAuthor(t *testing.T) {
	dir := t.TempDir()
	localGit(t, dir, "init", "-b", "main")
	localGit(t, dir, "config", "user.name", "Ada Example")
	localGit(t, dir, "config", "user.email", "12345+ada@example.test")
	localGit(t, dir, "commit", "--allow-empty", "--author= Ada Example <12345+ada@example.test>", "-m", "root")
	localGit(t, dir, "checkout", "-b", "topic")
	localGit(t, dir, "commit", "--allow-empty", "--author= Ada Example <12345+ada@example.test>", "-m", "topic")
	localGit(t, dir, "checkout", "main")
	localGit(t, dir, "commit", "--allow-empty", "--author= Ada Example <12345+ada@example.test>", "-m", "main")
	localGit(t, dir, "-c", "user.name=Ada Example", "-c", "user.email=12345+ada@example.test", "merge", "--no-ff", "topic", "-m", "merge")
	repo := New(execRunner{}, "", dir)
	log, err := repo.Log(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(log.Commits) != 4 {
		t.Fatalf("commits: %+v", log)
	}
	merge := log.Commits[0]
	if merge.Subject != "merge" || len(strings.Fields(merge.Parents)) != 2 || !strings.Contains(merge.Graph, "*") || !strings.Contains(merge.GraphAfter, "\\") {
		t.Fatalf("merge graph: %+v", merge)
	}
	for _, commit := range log.Commits[1:] {
		if commit.Author != "Ada Example" || commit.Email != "12345+ada@example.test" {
			t.Fatalf("author: %+v", commit)
		}
	}
	raw, err := execRunner{}.Exec(context.Background(), "", dir, argv("log", "-n", "20", "--graph", "--topo-order", "--all", "--format=%x00%H"))
	if err != nil {
		t.Fatal(err)
	}
	var reconstructed strings.Builder
	for _, commit := range log.Commits {
		reconstructed.WriteString(commit.Graph + "\x00" + commit.Hash + "\n" + commit.GraphAfter)
	}
	if reconstructed.String() != raw.Stdout {
		t.Fatalf("graph changed:\n%q\nwant\n%q", reconstructed.String(), raw.Stdout)
	}
}

func TestLogGraphTruncationDropsIncompleteCommit(t *testing.T) {
	text := "* \x00abc\x1fa\x1fAda\x1f1700000000\x1fada@example.test\x1fparent\x1fHEAD -> main\x1fone\n|\\  \n| * \x00partial"
	commits, err := parseLog(text, true)
	if err != nil || len(commits) != 1 {
		t.Fatalf("%+v %v", commits, err)
	}
	if commits[0].Email != "ada@example.test" || commits[0].GraphAfter != "|\\  \n" {
		t.Fatalf("%+v", commits[0])
	}
}
