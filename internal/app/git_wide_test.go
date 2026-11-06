package app

import (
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

func TestGitNavWidth(t *testing.T) {
	for _, tc := range []struct{ inspector, requested, want float32 }{
		{480, 0, 200},
		{615, 0, 246},
		{700, 0, 280},
		{980, 0, 320},
		{1543, 0, 320},
		{700, 100, 200},
		{700, 500, 420},
		{615, 400, 395},
		{480, 400, 260},
	} {
		if got := gitNavWidth(tc.inspector, tc.requested); math.Abs(float64(got-tc.want)) > 0.01 {
			t.Errorf("gitNavWidth(%v, %v) = %v, want %v", tc.inspector, tc.requested, got, tc.want)
		}
	}
}

func TestGitWideNavigationWidthFollowsInspector(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 380
	tt := ui.NewTester(a.View, 3000, 1600)
	for _, tc := range []struct {
		inspector  float32
		wide       bool
		wantNav    float32
		wantDetail float32
	}{
		{380, false, 0, 0},
		{480, true, 200, 274},
		{615, true, 246, 363},
		{700, true, 280, 414},
		{980, true, 320, 654},
		{1543, true, 320, 1217},
	} {
		a.inspector.width = tc.inspector
		tt.Frame()
		nav, wide := tt.Find("git navigation")
		if wide != tc.wide {
			t.Fatalf("inspector %v: wide=%v want %v", tc.inspector, wide, tc.wide)
		}
		if !tc.wide {
			if _, ok := tt.Find("git detail"); ok {
				t.Fatalf("inspector %v: narrow body has a wide detail column", tc.inspector)
			}
			if _, ok := tt.Find("git nav divider"); ok {
				t.Fatalf("inspector %v: narrow body has a nav divider", tc.inspector)
			}
			continue
		}
		detail, ok := tt.Find("git detail")
		if !ok {
			t.Fatalf("inspector %v: detail missing", tc.inspector)
		}
		if math.Abs(float64(nav.W-tc.wantNav)) > 0.6 {
			t.Errorf("inspector %v: nav width %v want %v", tc.inspector, nav.W, tc.wantNav)
		}
		if math.Abs(float64(detail.W-tc.wantDetail)) > 1 {
			t.Errorf("inspector %v: detail width %v want %v", tc.inspector, detail.W, tc.wantDetail)
		}
		divider, ok := tt.Find("git nav divider")
		if !ok {
			t.Fatalf("inspector %v: nav divider missing", tc.inspector)
		}
		if math.Abs(float64(divider.X-(nav.X+nav.W))) > 0.6 || math.Abs(float64(divider.W-gitNavDividerWidth)) > 0.6 {
			t.Errorf("inspector %v: divider %+v does not follow nav %+v", tc.inspector, divider, nav)
		}
		if _, ok := tt.Find("git detail empty"); !ok {
			t.Errorf("inspector %v: empty detail state missing", tc.inspector)
		}
	}
}

// The separator stays while the detail is empty, so the change list's
// header rule meets a vertical line instead of dead-ending, and dragging it
// moves the boundary within the allowed range.
func TestGitNavDividerDragAndClamp(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	nav, ok := tt.Find("git navigation")
	if !ok {
		t.Fatalf("navigation missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("git detail empty"); !ok {
		t.Fatalf("empty detail state missing: %v", tt.Texts())
	}
	divider, ok := tt.Find("git nav divider")
	if !ok {
		t.Fatalf("empty detail has no divider: %v", tt.Texts())
	}
	if math.Abs(float64(divider.X-(nav.X+nav.W))) > 0.6 {
		t.Errorf("divider x=%v does not touch nav right edge %v", divider.X, nav.X+nav.W)
	}
	drag := func(dx float32) float32 {
		t.Helper()
		r, ok := tt.Find("git nav divider")
		if !ok {
			t.Fatalf("divider missing before drag: %v", tt.Texts())
		}
		// Press the divider's left half, where its line is drawn.
		x, y := r.X+2, r.Y+r.H/2
		tt.Press(x, y)
		tt.Move(x+dx, y)
		tt.Frame()
		tt.Release(x+dx, y)
		tt.Frame()
		nav, ok := tt.Find("git navigation")
		if !ok {
			t.Fatalf("navigation missing after drag: %v", tt.Texts())
		}
		return nav.W
	}
	if got := drag(60); math.Abs(float64(got-340)) > 1 {
		t.Errorf("drag right: nav width %v want 340", got)
	}
	if got := drag(-500); math.Abs(float64(got-200)) > 1 {
		t.Errorf("drag left past minimum: nav width %v want 200", got)
	}
	if got := drag(500); math.Abs(float64(got-420)) > 1 {
		t.Errorf("drag right past maximum: nav width %v want 420", got)
	}
	if _, ok := tt.Find("git detail"); !ok {
		t.Fatalf("detail missing after drags: %v", tt.Texts())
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
	if _, ok := tt.Find("worktree"); !ok {
		t.Fatalf("worktree selector missing: %v", tt.Texts())
	}
	// A repository outside the worktree list keeps the picker.
	a.git.repositories.paths = append(a.git.repositories.paths, base.cwd+"/services/api")
	tt.Frame()
	if _, ok := tt.Find("git repository"); !ok {
		t.Fatalf("repository selector missing for a non-worktree target: %v", tt.Texts())
	}
}

// A single repository and worktree have nothing to switch to: the branch is
// named once in the header, and the empty diff pane stays icon-only.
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
		if _, ok := tt.Find("worktree"); ok {
			t.Errorf("width %v: single worktree selector rendered", width)
		}
		if n := countMain(); n != 1 {
			t.Errorf("width %v: branch label appears %d times: %v", width, n, tt.Texts())
		}
	}
	a.inspector.width = 700
	tt.Frame()
	if _, ok := tt.Find("git detail empty"); !ok {
		t.Fatal("empty detail state missing")
	}
}

func TestGitHistoryGraphRowsAreContinuous(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git history"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	rows := []string{"*   ", "|\\  ", "| * ", "* | ", "|/  ", "* "}
	var prev ui.Rect
	for i, text := range rows {
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("graph row %q missing: %v", text, tt.Texts())
		}
		if i > 0 {
			if math.Abs(float64(r.Y-(prev.Y+prev.H))) > 0.6 {
				t.Errorf("%q y=%v follows %q y=%v h=%v with a gap", text, r.Y, rows[i-1], prev.Y, prev.H)
			}
			if math.Abs(float64(r.H-prev.H)) > 0.1 {
				t.Errorf("%q height=%v, previous %q height=%v", text, r.H, rows[i-1], prev.H)
			}
		}
		prev = r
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
