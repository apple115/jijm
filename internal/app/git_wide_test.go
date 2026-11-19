package app

import (
	"fmt"
	"math"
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
	// One fixed local noon a day back keeps every row on the same calendar
	// day, so a day caption never splits the graph depending on the hour
	// the test runs at.
	day := time.Now().AddDate(0, 0, -1)
	noon := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, day.Location()).Unix()
	// A recorded four-node merge graph, matching TestLogRealMergeGraphAndRawAuthor.
	a.git.data.Log = git.Log{Commits: []git.Commit{
		{Hash: "merge123456", Short: "merge12", Author: "Ada", Email: "ada@example.test", Time: noon, Subject: "Merge topic", Parents: "left123 right123", Graph: "*   ", GraphAfter: "|\\  \n", Refs: "HEAD -> main"},
		{Hash: "right123", Short: "right12", Author: "Lin", Email: "lin@example.test", Time: noon - 60, Subject: "Add routes", Parents: "root123", Graph: "| * "},
		{Hash: "left123", Short: "left123", Author: "Ada", Email: "ada@example.test", Time: noon - 120, Subject: "Update server", Parents: "root123", Graph: "* | ", GraphAfter: "|/  \n"},
		{Hash: "root123", Short: "root123", Author: "Ada", Email: "ada@example.test", Time: noon - 180, Subject: "Initial commit", Graph: "* "},
	}}
	return a
}

// gitPageSplitLabels are the panes of the old two-column inspector. The one
// page has none of them at any width, in either tab.
var gitPageSplitLabels = []string{
	"git navigation", "git detail", "git detail empty", "git nav divider",
}

func gitAssertNoSplit(t *testing.T, tt *ui.Tester, where string) {
	t.Helper()
	for _, label := range gitPageSplitLabels {
		if _, ok := tt.Find(label); ok {
			t.Errorf("%s: %q still rendered", where, label)
		}
	}
}

// gitAssertFullWidth checks an element spans the page's content width: the
// body less the page's own horizontal padding, so nothing clips and no
// column is reserved beside it.
func gitAssertFullWidth(t *testing.T, body, r ui.Rect, where string) {
	t.Helper()
	const pad = 10
	if r.W <= 0 || math.Abs(float64(r.W-(body.W-2*pad))) > 1 {
		t.Errorf("%s: width %v, want the full content width %v (body %+v, rect %+v)",
			where, r.W, body.W-2*pad, body, r)
	}
	if r.X < body.X+pad-0.5 || r.X+r.W > body.X+body.W-pad+0.5 {
		t.Errorf("%s: %+v leaves the body's padding (body %+v)", where, r, body)
	}
}

func TestGitSinglePageAtEveryInspectorWidth(t *testing.T) {
	a := gitWideFixture()
	tt := ui.NewTester(a.View, 3000, 1600)
	for _, width := range []float32{280, 380, 479, 480, 615, 700, 980, 1543} {
		a.inspector.width = width
		tt.Frame()
		body, ok := tt.Find("git workspace")
		if !ok {
			t.Fatalf("width %v: single page body missing: %v", width, tt.Texts())
		}
		gitAssertNoSplit(t, tt, fmt.Sprintf("changes at %v", width))
		if _, ok := tt.Find("git tabs"); ok {
			t.Fatalf("width %v: the separate tab row is still rendered", width)
		}
		rail, ok := tt.Find("tool rail")
		if !ok {
			t.Fatalf("width %v: the tool rail is missing", width)
		}
		if math.Abs(float64(rail.W-toolRailWidth)) > 1 {
			t.Errorf("width %v: rail %v does not keep its %v DIP width", width, rail.W, toolRailWidth)
		}
		list, ok := tt.Find("git change list")
		if !ok {
			t.Fatalf("width %v: change list missing", width)
		}
		if math.Abs(float64(list.W-body.W)) > 1 {
			t.Errorf("width %v: change list %v does not span the body %v", width, list.W, body.W)
		}
	}
}

// The change page is one list at the body's full width: a row opens its
// patch directly under itself, and a second click closes it again.
func TestGitChangeRowExpandsInlineAtFullWidth(t *testing.T) {
	for _, width := range []float32{380, 700} {
		a := gitWideFixture()
		a.inspector.width = width
		tt := ui.NewTester(a.View, 1600, 900)
		tt.Frame()
		body, ok := tt.Find("git workspace")
		if !ok {
			t.Fatalf("width %v: body missing: %v", width, tt.Texts())
		}
		row, ok := tt.Find("git change row src/routes.go")
		if !ok {
			t.Fatalf("width %v: change row missing: %v", width, tt.Texts())
		}
		gitAssertFullWidth(t, body, row, "change row")
		if _, ok := tt.Find("git change diff src/routes.go"); ok {
			t.Fatalf("width %v: patch open before its row was clicked", width)
		}

		if err := tt.Click("git change row src/routes.go"); err != nil {
			t.Fatalf("width %v: row click: %v", width, err)
		}
		tt.Frame()
		if a.git.selectedPath != "src/routes.go" {
			t.Fatalf("width %v: selectedPath = %q", width, a.git.selectedPath)
		}
		patch, ok := tt.Find("git change diff src/routes.go")
		if !ok {
			t.Fatalf("width %v: inline patch missing: %v", width, tt.Texts())
		}
		gitAssertFullWidth(t, body, patch, "inline patch")
		row, ok = tt.Find("git change row src/routes.go")
		if !ok {
			t.Fatalf("width %v: row disappeared while open", width)
		}
		gitAssertFullWidth(t, body, row, "open change row")

		// Install a parsed patch: the viewer fills the same width as the row
		// it opened under, with no column reserved beside it.
		sections, err := buildGitDiffSections(git.FileDiff{
			Path: "src/routes.go", Work: git.Diff{Text: appDiffPatch},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.git.sections = sections
		tt.Frame()
		if !tt.HasText("@@ -1,2 +1,2 @@") {
			t.Fatalf("width %v: patch text missing: %v", width, tt.Texts())
		}
		if a.git.sections[0].state == nil || !a.git.sections[0].state.FitContent {
			t.Fatalf("width %v: inline viewer must fit its content", width)
		}
		patch, _ = tt.Find("git change diff src/routes.go")
		gitAssertFullWidth(t, body, patch, "inline patch with diff")

		if err := tt.Click("git change row src/routes.go"); err != nil {
			t.Fatalf("width %v: second row click: %v", width, err)
		}
		tt.Frame()
		if a.git.selectedPath != "" || a.git.sections != nil {
			t.Fatalf("width %v: row did not collapse: %q sections=%d",
				width, a.git.selectedPath, len(a.git.sections))
		}
		if _, ok := tt.Find("git change diff src/routes.go"); ok {
			t.Fatalf("width %v: patch stayed open after the second click", width)
		}
	}
}

// 全部改动 opens the whole working tree's patch in place, every file under
// its own mono header, and closes on a second click.
func TestGitAllChangesExpandsInline(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	body, _ := tt.Find("git workspace")
	if err := tt.Click("3 changed"); err != nil {
		t.Fatalf("all-changes row: %v", err)
	}
	tt.Frame()
	if !a.git.allChanges {
		t.Fatal("allChanges = false after the row click")
	}
	patch, ok := tt.Find("git change diff 全部改动")
	if !ok {
		t.Fatalf("inline all-changes patch missing: %v", tt.Texts())
	}
	gitAssertFullWidth(t, body, patch, "all-changes patch")
	sections, err := buildGitDiffSections(git.FileDiff{
		Staged: git.Diff{Text: appDiffPatch},
		UntrackedEntries: []git.UntrackedEntry{
			{Path: "notes.txt", Diff: git.Diff{Text: appUntrackedPatch}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.git.sections = sections
	tt.Frame()
	// Every section names its own file in mono, since the whole-tree patch
	// has no single title to shorten them against.
	for _, want := range []string{"staged: a.go", "untracked: notes.txt"} {
		if !tt.HasText(want) {
			t.Errorf("per-file section header %q missing: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("3 changed"); err != nil {
		t.Fatalf("second all-changes click: %v", err)
	}
	tt.Frame()
	if a.git.allChanges {
		t.Fatal("allChanges stayed true after the second click")
	}
	if _, ok := tt.Find("git change diff 全部改动"); ok {
		t.Fatal("all-changes patch stayed open")
	}
}

// History is one full-width commit list: a commit opens its patch inline
// under its own row, and the two selections stay exclusive.
func TestGitHistoryExpandsInlineWithoutSplit(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 380
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("rail history"); err != nil {
		t.Fatalf("history tab: %v", err)
	}
	tt.Frame()
	gitAssertNoSplit(t, tt, "history")
	body, ok := tt.Find("git workspace")
	if !ok {
		t.Fatalf("history body missing: %v", tt.Texts())
	}
	row, ok := tt.Find("commit merge123456")
	if !ok {
		t.Fatalf("commit row missing: %v", tt.Texts())
	}
	gitAssertFullWidth(t, body, row, "commit row")
	if _, ok := tt.Find("git commit diff merge123456"); ok {
		t.Fatal("commit patch open before its row was clicked")
	}

	if err := tt.Click("commit merge123456"); err != nil {
		t.Fatalf("commit click: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != "merge123456" {
		t.Fatalf("selectedCommit = %+v", a.git.selectedCommit)
	}
	patch, ok := tt.Find("git commit diff merge123456")
	if !ok {
		t.Fatalf("inline commit patch missing: %v", tt.Texts())
	}
	gitAssertFullWidth(t, body, patch, "commit patch")
	// The opened commit carries its author and absolute time above the diff.
	if !tt.HasText(gitAuthor(a.git.selectedCommit)) {
		t.Fatalf("commit author band missing: %v", tt.Texts())
	}
	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: appDiffPatch}, "")
	tt.Frame()
	if !tt.HasText("@@ -1,2 +1,2 @@") {
		t.Fatalf("commit patch text missing: %v", tt.Texts())
	}
	patch, _ = tt.Find("git commit diff merge123456")
	gitAssertFullWidth(t, body, patch, "commit patch with diff")

	// Selecting a file clears the commit, and the change page opens that
	// file's patch inline.
	if err := tt.Click("rail changes"); err != nil {
		t.Fatalf("changes tab: %v", err)
	}
	tt.Frame()
	if err := tt.Click("git change row src/server.go"); err != nil {
		t.Fatalf("change row click: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != "" {
		t.Errorf("selectedCommit = %+v, want it cleared by the file", a.git.selectedCommit)
	}
	if a.git.selectedPath != "src/server.go" {
		t.Errorf("selectedPath = %q", a.git.selectedPath)
	}

	// Selecting a commit clears the file in turn.
	if err := tt.Click("rail history"); err != nil {
		t.Fatalf("history tab again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("commit merge123456"); err != nil {
		t.Fatalf("commit click again: %v", err)
	}
	tt.Frame()
	if a.git.selectedPath != "" || a.git.selectedCommit.Hash != "merge123456" {
		t.Fatalf("selection = %q / %+v, want only the commit",
			a.git.selectedPath, a.git.selectedCommit)
	}

	// A second click on the open commit closes it.
	if err := tt.Click("commit merge123456"); err != nil {
		t.Fatalf("second commit click: %v", err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != "" {
		t.Fatalf("commit stayed selected: %+v", a.git.selectedCommit)
	}
	if _, ok := tt.Find("git commit diff merge123456"); ok {
		t.Fatal("commit patch stayed open after the second click")
	}
}

// At wide inspector widths the history page is still one column: no
// right-hand detail exists there either.
func TestGitHistoryWideStaysSingleColumn(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("rail history"); err != nil {
		t.Fatalf("history tab: %v", err)
	}
	tt.Frame()
	gitAssertNoSplit(t, tt, "wide history")
	body, ok := tt.Find("git workspace")
	if !ok {
		t.Fatalf("body missing: %v", tt.Texts())
	}
	list, ok := tt.Find("git commit list")
	if !ok {
		t.Fatalf("commit list missing: %v", tt.Texts())
	}
	if math.Abs(float64(list.W-body.W)) > 1 {
		t.Errorf("commit list %v does not span the body %v", list.W, body.W)
	}
}

// Every repository being a worktree of the current repository means the
// header's worktree selector already covers all targets, so the repository
// selector would only repeat the same name.
func TestGitWorktreeOnlyHidesRepositorySelector(t *testing.T) {
	a := gitWideFixture()
	base, _ := a.gitBaseTarget()
	a.git.repositories.paths = []string{base.cwd, base.cwd + "/wt/topic"}
	a.git.repositories.selected = base.cwd
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git repository"); ok {
		t.Errorf("repository selector repeats the worktree list: %v", tt.Texts())
	}
	openGitOverflow(t, tt)
	if _, ok := tt.Find("worktree " + base.cwd); !ok {
		t.Fatalf("worktree targets missing from the overflow: %v", tt.Texts())
	}
	// A repository outside the worktree list keeps the picker.
	a.git.repositories.paths = append(a.git.repositories.paths, base.cwd+"/services/api")
	tt.Frame()
	if _, ok := tt.Find("git repository"); !ok {
		t.Fatalf("repository selector missing for a non-worktree target: %v", tt.Texts())
	}
}

// A single repository and worktree have no switch target: the branch is
// named once in the header, the worktree selector still holds the create
// action, and the one page still fills the body.
func TestGitSingleTargetKeepsOneBranchLabel(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: "M", Y: " ", Path: "a.go"})
	gitFixtureProject(a)
	base, _ := a.gitBaseTarget()
	a.git.req = base
	a.git.repositories = gitRepositories{base: base, paths: []string{base.cwd}, selected: base.cwd}
	a.git.data.Worktrees = []git.Worktree{{Path: base.cwd, Branch: "main", Main: true}}
	a.git.data.Status.Branch = "main"
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 2000, 900)
	countMain := func() int {
		n := 0
		for _, text := range tt.Texts() {
			if text == "main" {
				n++
			}
		}
		return n
	}
	for _, width := range []float32{700, 380} {
		a.inspector.width = width
		tt.Frame()
		if _, ok := tt.Find("git repository"); ok {
			t.Errorf("width %v: single repository selector rendered", width)
		}
		if n := countMain(); n != 1 {
			t.Errorf("width %v: branch label appears %d times: %v", width, n, tt.Texts())
		}
		if _, ok := tt.Find("git workspace"); !ok {
			t.Errorf("width %v: single page body missing", width)
		}
		gitAssertNoSplit(t, tt, "single target")
	}
	// The overflow still holds the one worktree and the create entry point.
	openGitOverflow(t, tt)
	if _, ok := tt.Find("worktree " + base.cwd); !ok {
		t.Errorf("worktree target missing from the overflow: %v", tt.Texts())
	}
	if _, ok := tt.Find("new worktree"); !ok {
		t.Errorf("worktree create entry point missing from the overflow: %v", tt.Texts())
	}
}

func TestGitHistoryRowsAreContinuous(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("rail history"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Every commit is one row, and the rows touch: the tree is drawn from
	// each row's own edges, so adjacent rows are the only thing that keeps
	// a lane continuous down the page.
	var prev ui.Rect
	for i, hash := range []string{"commit merge123456", "commit right123", "commit left123", "commit root123"} {
		row, ok := tt.Find(hash)
		if !ok {
			t.Fatalf("row %q missing: %v", hash, tt.Texts())
		}
		if row.H != gitLogRowHeight {
			t.Errorf("%q height = %v, want %v", hash, row.H, gitLogRowHeight)
		}
		if i > 0 && math.Abs(float64(row.Y-(prev.Y+prev.H))) > 0.6 {
			t.Errorf("%q y=%v follows a row ending at %v", hash, row.Y, prev.Y+prev.H)
		}
		prev = row
	}
	// One gutter, one x: the tree cell sits one disclosure column in from
	// the row's left edge, and every row starts at the same x, so a lane
	// keeps its x from the top of the page to the bottom.
	cell, ok := tt.Find("git graph")
	if !ok || cell.W <= 0 {
		t.Fatalf("graph cell missing: %v", tt.Texts())
	}
	firstRow, _ := tt.Find("commit merge123456")
	if lead := cell.X - firstRow.X; math.Abs(float64(lead-(gitChevronWidth+gitLogRowGap+gitLogRowInset))) > 0.6 {
		t.Errorf("graph cell starts %v into the row, want the disclosure column", lead)
	}
	// The fixture merges two branches: two lanes, and the gutter is whole
	// lanes wide so every lane keeps one x.
	if lanes := cell.W / gitLaneWidth; lanes < 2 || lanes != float32(int(lanes)) {
		t.Errorf("graph gutter = %v, want whole lanes at %v", cell.W, gitLaneWidth)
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

// gitFourWorktreeFixture is this repository's own shape: the main checkout
// plus three linked worktrees, each on its own branch.
func gitFourWorktreeFixture() *App {
	a := gitWideFixture()
	base, _ := a.gitBaseTarget()
	a.git.data.Worktrees = []git.Worktree{
		{Path: base.cwd, Branch: "main", Main: true},
		{Path: base.cwd + "/wt/relay-go", Branch: "feat/relay-go"},
		{Path: base.cwd + "/wt/relay-ios", Branch: "feat/relay-ios"},
		{Path: base.cwd + "/wt/relay-worker", Branch: "feat/relay-worker"},
	}
	a.git.data.Status.Branch = "main"
	a.git.data.Branches = []git.Branch{
		{Name: "feat/relay-go"},
		{Name: "feat/relay-ios"},
		{Name: "feat/relay-worker"},
		{Name: "main", Current: true},
	}
	return a
}

// The overflow names every worktree with its folder glyph and branch, marks
// the current one, and each row carries the branch a switch would land on.
func TestGitWorktreeSelectorFourWorktreesSwitches(t *testing.T) {
	a := gitFourWorktreeFixture()
	base, _ := a.gitBaseTarget()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	for _, path := range []string{
		base.cwd, base.cwd + "/wt/relay-go", base.cwd + "/wt/relay-ios", base.cwd + "/wt/relay-worker",
	} {
		if _, ok := tt.Find("worktree " + path); ok {
			t.Fatalf("worktree %q is visible before the overflow opens", path)
		}
	}
	openGitOverflow(t, tt)
	for _, want := range []string{
		"worktree " + base.cwd,
		"worktree " + base.cwd + "/wt/relay-go",
		"worktree " + base.cwd + "/wt/relay-ios",
		"worktree " + base.cwd + "/wt/relay-worker",
		"feat/relay-go", "feat/relay-ios", "feat/relay-worker",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("worktree overflow row %q missing: %v", want, tt.Texts())
		}
	}
	current := 0
	for _, text := range tt.Texts() {
		if text == "current worktree" {
			current++
		}
	}
	if current != 1 {
		t.Errorf("current worktree is marked %d times, want once: %v", current, tt.Texts())
	}
	if err := tt.Click("worktree " + base.cwd + "/wt/relay-go"); err != nil {
		t.Fatalf("worktree row click: %v", err)
	}
	target, ok := a.gitTarget()
	if !ok || target.cwd != base.cwd+"/wt/relay-go" {
		t.Errorf("target = %+v ok = %v, want the relay-go worktree", target, ok)
	}
}
