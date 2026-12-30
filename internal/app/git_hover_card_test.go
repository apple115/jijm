package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

func gitHoverCommits() []git.Commit {
	now := time.Now().Unix()
	return []git.Commit{
		{Hash: "1111111111111111111111111111111111111111", Short: "1111111", Subject: "Merge branch 'feature'", Author: "Ada", Email: "ada@example.test", Time: now - 60, Parents: "2222222222222222222222222222222222222222 3333333333333333333333333333333333333333", Refs: "HEAD -> main, origin/main"},
		{Hash: "2222222222222222222222222222222222222222", Short: "2222222", Subject: "fix search", Author: "Lin", Email: "lin@example.test", Time: now - 120, Parents: "4444444444444444444444444444444444444444", Refs: "hotfix/search-narrow"},
		{Hash: "3333333333333333333333333333333333333333", Short: "3333333", Subject: "release prep", Author: "Ada", Email: "ada@example.test", Time: now - 180, Parents: "4444444444444444444444444444444444444444", Refs: "tag: v0.14.2"},
		{Hash: "4444444444444444444444444444444444444444", Short: "4444444", Subject: "base topology", Author: "Ada", Email: "ada@example.test", Time: now - 240, Parents: "5555555555555555555555555555555555555555"},
		{Hash: "5555555555555555555555555555555555555555", Short: "5555555", Subject: "initial commit", Author: "Ada", Email: "ada@example.test", Time: now - 300},
	}
}

func setupGitHover(t *testing.T, commits []git.Commit) (*App, *ui.Tester) {
	t.Helper()
	a, tt, _ := composerChatFixture(t)
	a.git.req = gitRequest{seq: 1, runID: "project:p1", cwd: "/code/jijm"}
	a.git.open = true
	a.inspector.tab = inspectorGit
	a.git.historyTab = true
	a.git.selectedCommit = commits[1]
	a.git.data = gitData{
		Status:   git.Status{Branch: "main"},
		Branches: []git.Branch{{Name: "main", Current: true}, {Name: "hotfix/search-narrow"}, {Name: "release/0.15"}},
		Log:      git.Log{Commits: commits},
	}
	a.publishUI()
	tt.Frame()
	return a, tt
}

func TestGitTreeCommitHoverCardCarriesOmittedDetails(t *testing.T) {
	commits := gitHoverCommits()
	_, tt := setupGitHover(t, commits)
	if err := tt.Click("git tab tree"); err != nil {
		t.Fatalf("click tree tab: %v", err)
	}
	tt.Frame()

	if tt.HasText("作者: Ada <ada@example.test>") {
		t.Fatalf("the hover card showed before hovering: %q", tt.Texts())
	}
	if err := tt.Hover("git tree commit " + commits[0].Hash); err != nil {
		t.Fatalf("hovering the tree row: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	hashes := 0
	for _, text := range tt.Texts() {
		if text == commits[0].Hash {
			hashes++
		}
	}
	if hashes != 1 {
		t.Fatalf("the full hash appears %d times as text; want the hover card only: %q", hashes, tt.Texts())
	}
	for _, want := range []string{
		"作者: Ada <ada@example.test>",
		"节点: 合并提交", "父提交: 2222222、3333333", "HEAD → main、origin/main",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the hover card is missing %q: %q", want, tt.Texts())
		}
	}
	if rect, ok := tt.Find(commits[0].Hash); ok && rect.H > 24 {
		t.Fatalf("the hash wrapped to more than one line (height %v)", rect.H)
	}
	if got := tt.Clipboard(); got != "" {
		t.Fatalf("clipboard = %q before clicking the hash", got)
	}
	if err := tt.Click("copy git hash"); err != nil {
		t.Fatalf("clicking the hash in the hover card: %v", err)
	}
	if got := tt.Clipboard(); got != commits[0].Hash {
		t.Fatalf("clipboard = %q, want the full hash %q", got, commits[0].Hash)
	}

	if err := tt.Hover("git tree commit " + commits[4].Hash); err != nil {
		t.Fatalf("hovering the root tree row: %v", err)
	}
	tt.Advance(750 * time.Millisecond)
	tt.Frame()
	for _, want := range []string{"节点: 根提交", "父提交: 无（根提交）"} {
		if !tt.HasText(want) {
			t.Fatalf("the root hover card is missing %q: %q", want, tt.Texts())
		}
	}
}

func TestGitLogCommitHoverCardReplacesBlackTooltip(t *testing.T) {
	commits := gitHoverCommits()
	_, tt := setupGitHover(t, commits)

	if tt.HasText("作者: Ada <ada@example.test>") {
		t.Fatalf("the hover card showed before hovering: %q", tt.Texts())
	}
	if err := tt.Hover("commit " + commits[0].Hash); err != nil {
		t.Fatalf("hovering the commit row: %v", err)
	}
	tt.Advance(750 * time.Millisecond)
	tt.Frame()
	hashes := 0
	for _, text := range tt.Texts() {
		if text == commits[0].Hash {
			hashes++
		}
	}
	if hashes != 1 {
		t.Fatalf("the full hash appears %d times as text; want the hover card only: %q", hashes, tt.Texts())
	}
	for _, want := range []string{
		"作者: Ada <ada@example.test>",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the hover card is missing %q: %q", want, tt.Texts())
		}
	}
	titles := 0
	for _, text := range tt.Texts() {
		if text == commits[0].Subject {
			titles++
		}
	}
	if titles != 2 {
		t.Fatalf("the subject appears %d times; want the row and the hover card only (no black tooltip): %q", titles, tt.Texts())
	}
}
