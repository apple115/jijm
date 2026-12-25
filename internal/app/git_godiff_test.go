package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
	jui "jijm/internal/ui"
)

func TestWorkbenchOffersGitWithoutGitHub(t *testing.T) {
	a, tt := workbenchFixture(t)
	openProjectRail(t, tt)
	if _, ok := tt.Find("rail github"); ok {
		t.Fatal("GitHub still in rail")
	}
	for _, item := range a.commandPaletteItems() {
		if strings.Contains(item.title, "GitHub") {
			t.Fatal("GitHub still in command palette")
		}
	}

	a.setWorkbenchPage(pageGit)
	tt.Frame()
	if !a.gitToolsShown() {
		t.Fatalf("git tools not shown")
	}
	if _, ok := tt.Find("workbench git page"); !ok {
		t.Fatalf("Git page missing workbench git page")
	}
}

func TestWorkbenchGitSplitWrapFindAndViewed(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.setWorkbenchPage(pageGit)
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
	a.setWorkbenchPage(pageGit)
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
	a.setWorkbenchPage(pageGit)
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
	if !tt.HasText("17 unmodified lines") || !tt.HasText("16 unmodified lines") {
		t.Fatalf("Git diff is missing unmodified-line expanders: %q", tt.Texts())
	}
	if err := tt.Click("Expand 17 unmodified lines"); err != nil {
		t.Fatalf("click expand unmodified lines: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Expand 16 unmodified lines"); err != nil {
		t.Fatalf("click expand second unmodified lines: %v", err)
	}
	tt.Frame()
	if tt.HasText("unmodified lines") {
		t.Fatalf("unmodified-line expanders remained after expanding: %q", tt.Texts())
	}
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestLocalGitFullContextLoadsModifiedFile(t *testing.T) {
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-q")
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
	if err := os.WriteFile(filepath.Join(dir, "long.go"), []byte(strings.Join(oldLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, dir, "add", "long.go")
	runGitTest(t, dir, "commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "long.go"), []byte(strings.Join(newLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd := git.FileDiff{Work: git.Diff{Text: `diff --git a/long.go b/long.go
--- a/long.go
+++ b/long.go
@@ -18,5 +18,5 @@
 line
 line
-line
+changed
 line
`}}
	req := gitDiffRequest{runID: "project:p1", on: "local", cwd: dir}
	res := loadGitFullSectionTexts(context.Background(), dir, req, fd, git.Diff{})
	key := "working tree: long.go\x00long.go"
	ft, ok := res[key]
	if !ok || ft.oldText != strings.Join(oldLines, "\n")+"\n" || ft.newText != strings.Join(newLines, "\n")+"\n" {
		t.Fatalf("full text = %+v ok=%v", ft, ok)
	}
}

func TestLocalGitFullContextSkipsOverBudgetAndLargeFiles(t *testing.T) {
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-q")
	bigLine := strings.Repeat("a\n", gitFullTextMaxBytes/2)
	changedLine := "b\n" + strings.Repeat("a\n", gitFullTextMaxBytes/2-1)
	var patches []string
	for i := 0; i < 17; i++ {
		name := filepath.Join(dir, "f"+string(rune('a'+i))+".go")
		if err := os.WriteFile(name, []byte(bigLine), 0o644); err != nil {
			t.Fatal(err)
		}
		rel := filepath.Base(name)
		patches = append(patches, "diff --git a/"+rel+" b/"+rel+"\n--- a/"+rel+"\n+++ b/"+rel+"\n@@ -1 +1 @@\n-a\n+b\n")
	}
	hugePath := filepath.Join(dir, "huge.go")
	if err := os.WriteFile(hugePath, []byte(bigLine+"x"), 0o644); err != nil {
		t.Fatal(err)
	}
	patches = append(patches, "diff --git a/huge.go b/huge.go\n--- a/huge.go\n+++ b/huge.go\n@@ -1 +1 @@\n-a\n+b\n")
	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "-q", "-m", "init")
	for i := 0; i < 17; i++ {
		name := "f" + string(rune('a'+i)) + ".go"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(changedLine), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(hugePath, []byte("b\n"+strings.Repeat("a\n", gitFullTextMaxBytes/2-1)+"x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd := git.FileDiff{Work: git.Diff{Text: strings.Join(patches, "")}}
	req := gitDiffRequest{runID: "project:p1", on: "local", cwd: dir}
	res := loadGitFullSectionTexts(context.Background(), dir, req, fd, git.Diff{})
	if len(res) != 0 {
		t.Fatalf("over-budget load returned %d texts, want none", len(res))
	}
	hugeFD := git.FileDiff{Work: git.Diff{Text: patches[len(patches)-1]}}
	if huge := loadGitFullSectionTexts(context.Background(), dir, req, hugeFD, git.Diff{}); len(huge) != 0 {
		t.Fatalf("oversized file loaded %d texts, want none", len(huge))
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
