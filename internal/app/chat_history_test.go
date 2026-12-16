package app

import (
	"testing"
	"time"

	"jijm/internal/git"
)

const chatHistoryPatch = `diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -1 +1 @@
-old
+new
diff --git a/b.go b/b.go
--- a/b.go
+++ b/b.go
@@ -1 +1 @@
-before
+after
`

func TestChatHistoryExpandsFilesThenDiffInline(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	now := time.Now().Unix()
	first := git.Commit{Hash: "1111111111111111111111111111111111111111", Short: "1111111", Subject: "first commit", Author: "Ada", Time: now}
	second := git.Commit{Hash: "2222222222222222222222222222222222222222", Short: "2222222", Subject: "second commit", Author: "Ada", Time: now - 60}
	a.git.req = gitRequest{seq: 1, runID: "project:p1", cwd: "/code/jijm"}
	a.git.open = true
	a.inspector.tab = inspectorGit
	a.git.data = gitData{
		Status: git.Status{Branch: "main"},
		Log:    git.Log{Commits: []git.Commit{first, second}},
	}
	a.publishUI()
	tt.Frame()

	if err := tt.Click("git tab history"); err != nil {
		t.Fatalf("click history tab: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != "" || a.git.selectedCommitFile != 0 {
		t.Fatalf("history opened expanded: %q / %d", a.git.selectedCommit.Hash, a.git.selectedCommitFile)
	}
	if _, ok := tt.Find("git commit files"); ok {
		t.Fatal("history opened with a commit expanded")
	}
	if _, ok := tt.Find("chat git diff"); ok {
		t.Fatal("history still uses the old bottom diff pane")
	}

	if err := tt.Click("commit " + first.Hash); err != nil {
		t.Fatalf("click first commit: %v", err)
	}
	if a.git.selectedCommit.Hash != first.Hash || a.git.selectedCommitFile != 0 {
		t.Fatalf("commit selection = %q / %d", a.git.selectedCommit.Hash, a.git.selectedCommitFile)
	}
	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: chatHistoryPatch}, "")
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("git commit files"); !ok {
		t.Fatal("commit did not expand its file list")
	}
	if _, ok := tt.Find("git commit file a.go"); !ok {
		t.Fatal("missing first file row")
	}
	if _, ok := tt.Find("git commit file b.go"); !ok {
		t.Fatal("missing second file row")
	}
	if _, ok := tt.Find("git commit diff a.go"); ok {
		t.Fatal("file diff opened before clicking the file")
	}

	if err := tt.Click("git commit file a.go"); err != nil {
		t.Fatalf("click first file: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommitFile != 1 {
		t.Fatalf("selected commit file = %d, want 1", a.git.selectedCommitFile)
	}
	if _, ok := tt.Find("git commit diff a.go"); !ok {
		t.Fatal("file patch did not open under its row")
	}
	if _, ok := tt.Find("git commit diff b.go"); ok {
		t.Fatal("another file's patch opened too")
	}

	if err := tt.Click("git commit file a.go"); err != nil {
		t.Fatalf("click first file again: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommitFile != 0 {
		t.Fatalf("file did not collapse: %d", a.git.selectedCommitFile)
	}
	if _, ok := tt.Find("git commit diff a.go"); ok {
		t.Fatal("collapsed file kept its patch")
	}

	if err := tt.Click("git commit file b.go"); err != nil {
		t.Fatalf("click second file: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommitFile != 2 {
		t.Fatalf("selected commit file = %d, want 2", a.git.selectedCommitFile)
	}
	if err := tt.Click("commit " + second.Hash); err != nil {
		t.Fatalf("click second commit: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != second.Hash || a.git.selectedCommitFile != 0 {
		t.Fatalf("switching commit kept file selection: %q / %d", a.git.selectedCommit.Hash, a.git.selectedCommitFile)
	}
	if _, ok := tt.Find("git commit diff b.go"); ok {
		t.Fatal("old commit's file patch stayed open")
	}
	if err := tt.Click("commit " + second.Hash); err != nil {
		t.Fatalf("click second commit again: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != "" || a.git.selectedCommitFile != 0 {
		t.Fatalf("second click did not collapse commit: %q / %d", a.git.selectedCommit.Hash, a.git.selectedCommitFile)
	}
	if _, ok := tt.Find("git commit files"); ok {
		t.Fatal("collapsed commit kept its file list")
	}
}
