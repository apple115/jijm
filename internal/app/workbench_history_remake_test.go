package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

func workbenchHistoryFixture(t *testing.T) (*App, *ui.Tester) {
	a := gitWideFixture()
	a.setWorkbenchPage(pageGit)
	base, _ := a.gitBaseTarget()
	a.git.req = gitRequest{seq: 1, runID: base.runID, on: base.on, cwd: base.cwd}
	a.git.data.Status.Entries = []git.Entry{{Path: "main.go", X: " ", Y: "M"}}
	a.git.data.Log.Commits = []git.Commit{
		{Hash: "1111111111111111111111111111111111111111", Short: "1111111", Subject: "first commit", Time: 100},
		{Hash: "2222222222222222222222222222222222222222", Short: "2222222", Subject: "second commit", Time: 50},
	}
	a.git.historyTab = true
	a.git.historyFilterOpen = true
	tt := ui.NewTester(a.View, float32(1600), float32(900))
	tt.Frame()
	if len(a.git.data.Log.Commits) != 2 {
		t.Fatalf("fixture commits lost: %d", len(a.git.data.Log.Commits))
	}
	return a, tt
}

func TestWorkbenchHistoryFilterKeepsListWhenACommitSetUnchanged(t *testing.T) {
	_, tt := workbenchHistoryFixture(t)
	if err := tt.Click("git history filter"); err != nil {
		t.Fatalf("click filter: %v", err)
	}
	tt.Frame()
	mark := len(tt.Remakes())
	tt.Type("i")
	tt.Frame()
	if remakes := tt.Remakes()[mark:]; len(remakes) != 0 {
		t.Fatalf("first type remade %v", remakes)
	}
	mark = len(tt.Remakes())
	tt.Type("t")
	tt.Frame()
	if remakes := tt.Remakes()[mark:]; len(remakes) != 0 {
		t.Fatalf("typing same-visible-set filter remade %v", remakes)
	}
}

func TestWorkbenchHistorySelectionKeepsList(t *testing.T) {
	_, tt := workbenchHistoryFixture(t)
	mark := len(tt.Remakes())
	if err := tt.Click("commit 1111111111111111111111111111111111111111"); err != nil {
		t.Fatalf("click commit: %v", err)
	}
	tt.Frame()
	if remakes := tt.Remakes()[mark:]; len(remakes) != 0 {
		t.Fatalf("selecting commit remade %v", remakes)
	}
}
