package app

import (
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
	jui "jijm/internal/ui"
)

func TestWorkbenchSeparatesGitAndGitHub(t *testing.T) {
	a, tt := workbenchFixture(t)
	tt.Frame()

	if err := tt.Click("rail github"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.workbenchPage != pageGitHub {
		t.Fatalf("page = %v, want pageGitHub", a.workbenchPage)
	}
	if _, ok := tt.Find("workbench github page"); !ok {
		t.Fatalf("GitHub page missing workbench github page")
	}

	if err := tt.Click("rail git"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.workbenchPage != pageGit {
		t.Fatalf("page = %v, want pageGit", a.workbenchPage)
	}
	if _, ok := tt.Find("workbench git page"); !ok {
		t.Fatalf("Git page missing workbench git page")
	}
}

func TestWorkbenchGitSplitWrapFindAndViewed(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.workbenchPage = pageGit
	a.git.open = true
	a.git.historyTab = false
	a.git.data = gitData{
		Status: git.Status{
			Branch: "main",
			Entries: []git.Entry{
				{Path: "main.go", X: " ", Y: "M"},
				{Path: "go.sum", X: " ", Y: "M"},
			},
		},
	}
	sections, err := buildGitDiffSections(git.FileDiff{
		Work: git.Diff{Text: `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -1,2 +1,2 @@
-oldLine := 1
+newLine := 2
` + "\n" + `diff --git a/go.sum b/go.sum
--- a/go.sum
+++ b/go.sum
@@ -1 +1 @@
-a v1
+a v2
`},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.git.sections = sections
	a.git.allChanges = true
	tt.Frame()

	if a.git.sections[0].state.Layout != editor.DiffUnified {
		t.Fatalf("initial layout = %v, want DiffUnified", a.git.sections[0].state.Layout)
	}
	if !a.git.sections[0].state.Wrap {
		t.Fatalf("initial wrap = false, want true")
	}

	if err := tt.Click("git diff split"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.sections[0].state.Layout != editor.DiffSplit {
		t.Fatalf("after split click layout = %v, want DiffSplit", a.git.sections[0].state.Layout)
	}

	if err := tt.Click("toggle diff wrap"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.sections[0].state.Wrap {
		t.Fatalf("after wrap toggle Wrap = true, want false")
	}

	if err := tt.Click("toggle diff find"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("git diff find bar"); !ok {
		t.Fatalf("find bar did not open")
	}

	if err := tt.Click("toggle viewed main.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.isGitViewed("main.go") {
		t.Fatalf("main.go should be marked viewed")
	}
	if v, total := a.gitViewedCounts(); v != 1 || total != 2 {
		t.Fatalf("viewed counts = %d/%d, want 1/2", v, total)
	}
}

func TestWorkbenchGitReviewCommentsCopyMarkdown(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.workbenchPage = pageGit
	a.git.open = true
	a.git.historyTab = false
	a.git.data = gitData{
		Status: git.Status{
			Branch:  "main",
			Entries: []git.Entry{{Path: "app.go", X: " ", Y: "M"}},
		},
	}
	sections, err := buildGitDiffSections(git.FileDiff{
		Work: git.Diff{Text: `diff --git a/app.go b/app.go
--- a/app.go
+++ b/app.go
@@ -1,2 +1,2 @@
-return false
+return true
`},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.git.sections = sections
	a.git.selectedPath = "app.go"
	tt.Frame()

	a.openGitCommentDraft("app.go", a.git.sections[0].state, editor.DiffLineRange{
		Side:  editor.DiffNew,
		Start: 0,
		End:   0,
	})
	a.git.commentDraft.text = "Handle error before returning true"
	a.submitGitCommentDraft()
	tt.Frame()

	if len(a.git.comments) != 1 {
		t.Fatalf("comments = %d, want 1", len(a.git.comments))
	}
	if err := tt.Click("copy git comments"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	got := tt.Clipboard()
	if !strings.Contains(got, "# Address these Review Comments") ||
		!strings.Contains(got, "`app.go`") ||
		!strings.Contains(got, "Handle error before returning true") {
		t.Fatalf("unexpected clipboard markdown:\n%s", got)
	}
}

func TestGitFiltersAndTheme(t *testing.T) {
	a := &App{}
	entries := []git.Entry{
		{Path: "internal/app/git_godiff.go"},
		{Path: "README.md"},
	}
	a.git.fileFilter = "godiff"
	got := a.filteredGitEntries(entries)
	if len(got) != 1 || got[0].Path != "internal/app/git_godiff.go" {
		t.Fatalf("filtered entries = %+v", got)
	}

	commits := []git.Commit{
		{Short: "abc1234", Subject: "feat: split github", Author: "alice"},
		{Short: "def5678", Subject: "fix: typo", Author: "bob"},
	}
	a.git.historyFilter = "github"
	gotCommits := a.filteredGitCommits(commits)
	if len(gotCommits) != 1 || gotCommits[0].Short != "abc1234" {
		t.Fatalf("filtered commits = %+v", gotCommits)
	}

	light := gitDiffTheme(jui.AppAppearance(&ui.Theme{}))
	dark := gitDiffTheme(jui.AppAppearance(&ui.Theme{Dark: true}))
	if light.Added != s.Hex(jui.JadeApple) || light.Deleted != s.Hex(jui.CrimsonMuji) {
		t.Fatalf("light diff theme colors mismatch: %+v", light)
	}
	if dark.Background == light.Background {
		t.Fatalf("dark and light diff backgrounds should differ")
	}
}

func TestWorkbenchGitFullTextsEnableExpandableSeparatorsAndHideContextDropdown(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.workbenchPage = pageGit
	a.git.open = true
	a.git.historyTab = false
	a.git.data = gitData{
		Status: git.Status{
			Branch:  "main",
			Entries: []git.Entry{{Path: "long.go", X: " ", Y: "M"}},
		},
	}
	var oldLines, newLines []string
	for i := 0; i < 40; i++ {
		line := "line"
		oldLines = append(oldLines, line)
		if i == 20 {
			newLines = append(newLines, "changed")
		} else {
			newLines = append(newLines, line)
		}
	}
	sections, err := buildGitDiffSections(git.FileDiff{
		Work: git.Diff{Text: `diff --git a/long.go b/long.go
--- a/long.go
+++ b/long.go
@@ -18,5 +18,5 @@
 line
 line
-line
+changed
 line
`},
	})
	if err != nil {
		t.Fatal(err)
	}
	applyGitFullSectionTexts(sections, map[string]gitSectionFullText{
		"working tree: long.go\x00long.go": {
			oldText: strings.Join(oldLines, "\n"),
			newText: strings.Join(newLines, "\n"),
		},
	})
	a.git.sections = sections
	a.git.selectedPath = "long.go"
	tt.Frame()

	if tt.HasText("上下文 3") {
		t.Fatalf("workbench Git page should not show 上下文 3 dropdown")
	}
	if a.git.sections[0].state.ContextLines != 3 || a.git.sections[0].state.ExpansionLines != 100 {
		t.Fatalf("unexpected context/expansion = %d/%d", a.git.sections[0].state.ContextLines, a.git.sections[0].state.ExpansionLines)
	}
}

func TestGitRailHidesWorktreesAndBranchClickSwitchesWorktree(t *testing.T) {
	a, _ := workbenchFixture(t)
	base, ok := a.gitBaseTarget()
	if !ok {
		t.Fatal("missing gitBaseTarget")
	}
	a.git.open = true
	a.git.req = base
	a.git.data = gitData{
		Status: git.Status{Branch: "master"},
		Worktrees: []git.Worktree{
			{Path: base.cwd, Branch: "master"},
			{Path: base.cwd + "/wt/goccy-bench", Branch: "feat/bench"},
			{Path: base.cwd + "/.worktrees/cron-schedules", Branch: "feat/cron-schedules"},
		},
		Branches: []git.Branch{
			{Name: "master", Current: true},
			{Name: "feat/cron-schedules"},
		},
	}
	a.git.repositories = gitRepositories{
		base:  base,
		paths: []string{base.cwd, base.cwd + "/wt/goccy-bench"},
	}

	if repos := a.gitRailRepositories(); len(repos) != 0 {
		t.Fatalf("gitRailRepositories = %v, want nil when extra paths are worktrees", repos)
	}

	a.switchGitBranch("feat/cron-schedules")
	if a.git.worktreePath != base.cwd+"/.worktrees/cron-schedules" {
		t.Fatalf("worktreePath = %q, want %q", a.git.worktreePath, base.cwd+"/.worktrees/cron-schedules")
	}
}

func TestWorkbenchRailShowsNestedFoldableWorktrees(t *testing.T) {
	a, tt := workbenchFixture(t)
	base, ok := a.gitBaseTarget()
	if !ok {
		t.Fatal("missing gitBaseTarget")
	}
	a.git.req = base
	wtPath := base.cwd + "/.worktrees/cron-schedules"
	a.git.data = gitData{
		Status: git.Status{Branch: "master"},
		Worktrees: []git.Worktree{
			{Path: base.cwd, Branch: "master"},
			{Path: wtPath, Branch: "feat/cron-schedules"},
		},
	}
	a.git.repositories = gitRepositories{
		base:     base,
		paths:    []string{base.cwd},
		selected: base.cwd,
	}
	a.workbenchPage = pageGit
	tt.Frame()

	if _, ok := tt.Find("rail worktree tree"); !ok {
		t.Fatalf("missing nested worktree tree")
	}
	mainRow, ok := tt.Find("rail worktree " + base.cwd)
	if !ok {
		t.Fatalf("missing main worktree row %q", base.cwd)
	}
	linkedRow, ok := tt.Find("rail worktree " + wtPath)
	if !ok {
		t.Fatalf("missing worktree row %q", wtPath)
	}
	selectedFill := jui.SidebarSelectedFill(jui.LightAppearance)
	if px := tt.Image().RGBAAt(int(mainRow.X+mainRow.W-6), int(mainRow.Y+mainRow.H/2)); !sidebarSameColor(px, selectedFill) {
		t.Fatalf("main worktree row = %v, want the selected fill %v", px, selectedFill)
	}
	if px := tt.Image().RGBAAt(int(linkedRow.X+linkedRow.W-6), int(linkedRow.Y+linkedRow.H/2)); sidebarSameColor(px, selectedFill) {
		t.Fatalf("linked worktree row is selected before choosing it: %v", px)
	}
	a.git.req.cwd = wtPath
	tt.Frame()
	mainRow, _ = tt.Find("rail worktree " + base.cwd)
	linkedRow, _ = tt.Find("rail worktree " + wtPath)
	if px := tt.Image().RGBAAt(int(linkedRow.X+linkedRow.W-6), int(linkedRow.Y+linkedRow.H/2)); !sidebarSameColor(px, selectedFill) {
		t.Fatalf("current linked worktree row = %v, want the selected fill %v", px, selectedFill)
	}
	if px := tt.Image().RGBAAt(int(mainRow.X+mainRow.W-6), int(mainRow.Y+mainRow.H/2)); sidebarSameColor(px, selectedFill) {
		t.Fatalf("main worktree row still selected while another is current: %v", px)
	}
	a.git.req.cwd = base.cwd
	tt.Frame()
	if err := tt.Click("rail worktrees fold"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("rail worktree tree"); ok {
		t.Fatalf("worktree tree should be hidden when folded")
	}
	if err := tt.Click("rail worktrees fold"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("rail worktree " + wtPath); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.workbenchPage != pageGit || a.git.worktreePath != wtPath {
		t.Fatalf("page=%v worktreePath=%q, want pageGit/%q", a.workbenchPage, a.git.worktreePath, wtPath)
	}
}
