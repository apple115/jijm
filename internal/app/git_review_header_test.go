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
// band with refresh and close, the body starts directly with the one-page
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
	refresh, ok := tt.Find("refresh git")
	if !ok {
		t.Fatalf("refresh action missing: %v", tt.Texts())
	}
	closeButton, ok := tt.Find("close git")
	if !ok {
		t.Fatalf("close action missing: %v", tt.Texts())
	}
	worktree, ok := tt.Find("worktree")
	if !ok {
		t.Fatalf("worktree selector missing: %v", tt.Texts())
	}
	branch, ok := tt.Find(branchText)
	if !ok {
		t.Fatalf("branch text missing: %v", tt.Texts())
	}
	change, ok := tt.Find("3 changed")
	if !ok {
		t.Fatalf("change list missing: %v", tt.Texts())
	}

	// The action sits in the header band, after the worktree selector and
	// before the icon buttons.
	reviewCenter := review.Y + review.H/2
	refreshCenter := refresh.Y + refresh.H/2
	if math.Abs(float64(reviewCenter-refreshCenter)) > 1 {
		t.Fatalf("review action is not in the header band: review=%+v refresh=%+v", review, refresh)
	}
	if review.X <= worktree.X || review.X >= refresh.X || refresh.X >= closeButton.X {
		t.Fatalf("header order wrong: worktree=%+v review=%+v refresh=%+v close=%+v", worktree, review, refresh, closeButton)
	}

	// At 389 DIP the header shows every control inside the pane, and the
	// branch text still has room; an ellipsis is fine.
	for name, r := range map[string]ui.Rect{
		"branch":   branch,
		"worktree": worktree,
		"review":   review,
		"refresh":  refresh,
		"close":    closeButton,
	} {
		if r.W <= 0 || r.X < 0 || r.X+r.W > 389.5 {
			t.Fatalf("%s does not fit the 389 DIP header: %+v", name, r)
		}
	}
	if change.Y < review.Y+review.H {
		t.Fatalf("change list overlaps the header: review=%+v change=%+v", review, change)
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

	if _, ok := tt.Find("refresh git"); !ok {
		t.Fatalf("refresh action missing: %v", tt.Texts())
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
	if _, ok := tt.Find("git tabs"); !ok {
		t.Fatalf("single-page tab bar missing: %v", tt.Texts())
	}
}
