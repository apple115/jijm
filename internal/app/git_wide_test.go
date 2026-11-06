package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/git"
)

func gitWideFixture() *App {
	a := gitAppWithEntries(
		git.Entry{X: "M", Y: " ", Path: "src/server.go"},
		git.Entry{X: " ", Y: "M", Path: "src/routes.go"},
		git.Entry{X: "?", Y: "?", Path: "README.md"},
	)
	gitFixtureProject(a)
	base, _ := a.gitBaseTarget()
	a.git.req = base
	a.git.repositories = gitRepositories{base: base, paths: []string{base.cwd, base.cwd + "/services/api", base.cwd + "/packages/ui"}, selected: base.cwd}
	a.git.data.Worktrees = []git.Worktree{{Path: base.cwd, Branch: "main", Main: true}, {Path: base.cwd + "/wt/topic", Branch: "topic"}}
	a.git.data.Status.Branch = "main"
	now := time.Now().Unix()
	// A recorded four-node merge graph, matching TestLogRealMergeGraphAndRawAuthor.
	a.git.data.Log = git.Log{Commits: []git.Commit{
		{Hash: "merge123456", Short: "merge12", Author: "Ada", Email: "12345+ada@example.test", Time: now - 60, Subject: "Merge topic", Parents: "left123 right123", Graph: "*   ", GraphAfter: "|\\  \n", Refs: "HEAD -> main"},
		{Hash: "right123", Short: "right12", Author: "Lin", Email: "lin@example.test", Time: now - 120, Subject: "Add routes", Parents: "root123", Graph: "| * "},
		{Hash: "left123", Short: "left123", Author: "Ada", Email: "12345+ada@example.test", Time: now - 180, Subject: "Update server", Parents: "root123", Graph: "* | ", GraphAfter: "|/  \n"},
		{Hash: "root123", Short: "root123", Author: "Ada", Email: "12345+ada@example.test", Time: now - 3600, Subject: "Initial commit", Graph: "* "},
	}}
	return a
}

func TestGitWideNarrowLayoutAndSelection(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	nav, ok := tt.Find("git navigation")
	if !ok {
		t.Fatalf("wide navigation missing: %v", tt.Texts())
	}
	detail, ok := tt.Find("git detail")
	if !ok || detail.X < nav.X+nav.W-1 {
		t.Fatalf("not separate columns: nav=%+v detail=%+v", nav, detail)
	}
	if err := tt.Click("src/routes.go"); err != nil {
		t.Fatal(err)
	}
	if a.git.selectedPath != "src/routes.go" {
		t.Fatal("change selection")
	}
	if err := tt.Click("git history"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("commit merge123456"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != "merge123456" || !tt.HasText(gitAuthor(a.git.selectedCommit)) {
		t.Fatalf("identity/selection missing: %v", tt.Texts())
	}
	a.inspector.width = 480
	tt.Frame()
	if _, ok := tt.Find("git wide workspace"); !ok {
		t.Fatal("480 must use shared wide layout")
	}
	a.inspector.width = 479
	tt.Frame()
	if _, ok := tt.Find("git wide workspace"); ok {
		t.Fatal("narrow still has wide layout")
	}
	if !tt.HasText("src/routes.go") || !tt.HasText("Merge topic") {
		t.Fatalf("narrow missing data: %v", tt.Texts())
	}
}

func TestGitRepositoryPickerChangesTarget(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	if err := tt.Click("git repository"); err != nil {
		t.Fatal(err)
	}
	want := a.git.repositories.paths[1]
	if err := tt.Click(want); err != nil {
		t.Fatalf("repository option: %v texts=%v", err, tt.Texts())
	}
	target, _ := a.gitTarget()
	if target.cwd != want {
		t.Fatalf("target %q want %q", target.cwd, want)
	}
}
