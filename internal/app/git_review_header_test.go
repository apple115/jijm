package app

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

// TestGitReviewActionBelongsToHeader pins the review entry point to the
// panel header, not a standalone row in the body: it shares the header
// band with the overflow, the body starts directly with the one-page
// workspace, and opening review hides the action in favor of the review
// view's own return to Git.
func TestGitReviewActionBelongsToHeader(t *testing.T) {
	a := gitWideFixture()
	base, _ := a.gitBaseTarget()
	// A single repository hides the body's repository picker, so the change
	// list starts the body. The long branch name must ellipsize, not push
	// the other header controls out of the pane.
	a.git.repositories = gitRepositories{base: base, paths: []string{base.cwd}, selected: base.cwd}
	branchText := "feature/" + strings.Repeat("long-branch-name-", 8)
	a.git.data.Status.Branch = branchText
	// The branch name is a drop-down once the branch list loaded; it must
	// ellipsize like the plain line did, not push the actions out.
	a.git.data.Branches = []git.Branch{
		{Name: branchText, Current: true, Upstream: "origin/" + branchText},
		{Name: "main"},
	}
	// A long current worktree name must ellipsize too, or it would push the
	// actions out of the pane.
	worktreePath := base.cwd + "/wt/" + strings.Repeat("very-long-worktree-", 4)
	a.git.data.Worktrees[1].Path = worktreePath
	a.git.req.cwd = worktreePath
	a.inspector.width = 389

	// The body alone draws no review action: the change list leads it.
	body := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(a.inspectorWidth(c)).FillHeight().Children(func() { a.gitPanelBody(c) })
	}, 1800, 760)
	body.Frame()
	if _, ok := body.Find("open git review"); ok {
		t.Fatalf("body still renders the review action: %v", body.Texts())
	}
	if _, ok := body.Find("3 changed"); !ok {
		t.Fatalf("body does not start with the change list: %v", body.Texts())
	}

	tt := reviewUITester(a, 389)
	tt.Frame()
	review, ok := tt.Find("open git review")
	if !ok {
		t.Fatalf("header review action missing: %v", tt.Texts())
	}
	overflow, ok := tt.Find("git overflow")
	if !ok {
		t.Fatalf("header overflow missing: %v", tt.Texts())
	}
	branch, ok := tt.Find(branchText)
	if !ok {
		t.Fatalf("branch text missing: %v", tt.Texts())
	}
	change, ok := tt.Find("3 changed")
	if !ok {
		t.Fatalf("change list missing: %v", tt.Texts())
	}

	// Review and the overflow sit in the header band, after the branch.
	reviewCenter := review.Y + review.H/2
	overflowCenter := overflow.Y + overflow.H/2
	if math.Abs(float64(reviewCenter-overflowCenter)) > 1 {
		t.Fatalf("header controls are not in one band: review=%+v overflow=%+v", review, overflow)
	}
	if review.X <= branch.X || review.X >= overflow.X {
		t.Fatalf("header order wrong: branch=%+v review=%+v overflow=%+v", branch, review, overflow)
	}

	// The header fits every control inside the pane; the branch ellipsizes.
	for name, r := range map[string]ui.Rect{
		"branch":   branch,
		"review":   review,
		"overflow": overflow,
	} {
		if r.W <= 0 || r.X < 0 || r.X+r.W > 389.5 {
			t.Fatalf("%s does not fit the 389 DIP header: %+v", name, r)
		}
	}
	if change.Y < review.Y+review.H {
		t.Fatalf("change list overlaps the header: review=%+v change=%+v", review, change)
	}

	// Refresh, close and the worktree targets keep their home in the
	// overflow instead of adding rows or icons to the header.
	if err := tt.Click("git overflow"); err != nil {
		t.Fatalf("open overflow: %v", err)
	}
	tt.Frame()
	refresh, ok := tt.Find("refresh git")
	if !ok {
		t.Fatalf("refresh action missing from the overflow: %v", tt.Texts())
	}
	closeButton, ok := tt.Find("close git")
	if !ok {
		t.Fatalf("close action missing from the overflow: %v", tt.Texts())
	}
	worktree, ok := tt.Find("worktree " + worktreePath)
	if !ok {
		t.Fatalf("worktree target missing from the overflow: %v", tt.Texts())
	}
	for name, r := range map[string]ui.Rect{"refresh": refresh, "close": closeButton, "worktree": worktree} {
		if r.W <= 0 || r.H <= 0 {
			t.Fatalf("overflow %s row is not rendered: %+v", name, r)
		}
	}
	// The long worktree path stays inside its row rather than widening the
	// menu past the pane.
	if worktree.W > 230.5 {
		t.Fatalf("overflow worktree row is wider than its menu: %+v", worktree)
	}

	// Opening review still works from the header; the header then hides the
	// action because the review view has its own return to Git.
	reviewClick(t, tt, "open git review")
	tt.Frame()
	if !a.git.review.open {
		t.Fatal("header action did not open review")
	}
	if _, ok := tt.Find("open git review"); ok {
		t.Fatal("review action stayed in the header while review is open")
	}
	if _, ok := tt.Find("close review"); !ok {
		t.Fatalf("review view has no return action: %v", tt.Texts())
	}
}

// TestGitReviewHeaderStartsSinglePage proves the one body also starts at
// the header, with no standalone review row in between, and no side-by-side
// workspace at a wide inspector.
func TestGitReviewHeaderStartsSinglePage(t *testing.T) {
	a := gitWideFixture()
	base, _ := a.gitBaseTarget()
	a.git.repositories = gitRepositories{base: base, paths: []string{base.cwd}, selected: base.cwd}
	tt := reviewUITester(a, 480)
	tt.Frame()

	if err := tt.Click("git overflow"); err != nil {
		t.Fatalf("open overflow: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("refresh git"); !ok {
		t.Fatalf("refresh action missing from the overflow: %v", tt.Texts())
	}
	if _, ok := tt.Find("open git review"); !ok {
		t.Fatalf("header review action missing: %v", tt.Texts())
	}
	workspace, ok := tt.Find("git workspace")
	if !ok {
		t.Fatalf("single-page workspace missing: %v", tt.Texts())
	}
	// The workspace starts at the header's own bottom edge.
	header, ok := tt.Find("git panel header")
	if !ok {
		t.Fatalf("git header missing: %v", tt.Texts())
	}
	headerBottom := header.Y + header.H
	if workspace.Y > headerBottom+1 {
		t.Fatalf("git body starts with a stray row: header bottom=%v workspace=%+v", headerBottom, workspace)
	}
	if _, ok := tt.Find("git navigation"); ok {
		t.Fatalf("wide workspace still splits into columns: %v", tt.Texts())
	}
	if _, ok := tt.Find("git detail"); ok {
		t.Fatalf("wide workspace still has a detail column: %v", tt.Texts())
	}
	if _, ok := tt.Find("git tabs"); ok {
		t.Fatalf("the separate tab row is still rendered: %v", tt.Texts())
	}
}
