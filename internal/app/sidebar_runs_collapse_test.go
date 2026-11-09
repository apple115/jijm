package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// runsCollapseFixture has three runs, one of them selected and one
// blocked, so the header's counts and the expanded list both show.
func runsCollapseFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.runs = []Run{
		{ID: "run-1", Terminal: "t1", Name: "fix-auth", State: "live", Status: "working"},
		{ID: "run-2", Terminal: "t2", Name: "review-perms", State: "live", Status: "blocked"},
		{ID: "run-3", Terminal: "t3", Name: "lint", State: "live", Status: "done"},
	}
	a.selectedRun = "run-2"
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	return a, tt
}

// The Runs section starts folded: the header and its counts draw, the run
// rows do not, and the selection projection is empty.
func TestRunsSectionStartsCollapsed(t *testing.T) {
	a, tt := runsCollapseFixture(t)

	if a.sidebarView().runsOpen {
		t.Fatal("the Runs section starts open")
	}
	if len(a.runsShown) != 0 || a.selectedShownIdx != -1 {
		t.Fatalf("collapsed projection: shown %d index %d", len(a.runsShown), a.selectedShownIdx)
	}
	for _, name := range []string{"fix-auth", "review-perms", "lint"} {
		if tt.HasText("run row " + name) {
			t.Fatalf("collapsed Runs section still draws %q: %q", name, tt.Texts())
		}
	}
	if _, ok := tt.Find("runs section"); !ok {
		t.Fatalf("runs header icon missing: %q", tt.Texts())
	}
	if !tt.HasText("运行") {
		t.Fatalf("runs header label missing: %q", tt.Texts())
	}
	if !tt.HasText("3") {
		t.Fatalf("runs header total missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("blocked runs count"); !ok {
		t.Fatalf("runs header blocked count missing: %q", tt.Texts())
	}
	header := requireSidebarRect(t, tt, "runs section row")
	if header.H != sidebarRowHeight {
		t.Fatalf("runs header height = %v, want %v", header.H, sidebarRowHeight)
	}
}

// The header is the toggle: hover paints it and explains the click, one
// click opens the rows, another folds them again without a chevron.
func TestRunsSectionHeaderToggles(t *testing.T) {
	a, tt := runsCollapseFixture(t)
	header := requireSidebarRect(t, tt, "runs section row")

	before := sidebarPixel(tt, header)
	tt.Move(header.X+header.W/2, header.Y+header.H/2)
	tt.Frame()
	if after := sidebarPixel(tt, header); after == before {
		t.Fatal("the runs header has no hover background")
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("点击展开运行") {
		t.Fatalf("collapsed header tooltip missing: %q", tt.Texts())
	}

	if err := tt.Click("runs section row"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.sidebarView().runsOpen {
		t.Fatal("clicking the header did not open the Runs section")
	}
	wantIdx := -1
	for i := range a.runsShown {
		if a.runsShown[i].ID == a.selectedRun {
			wantIdx = i
		}
	}
	if len(a.runsShown) != 3 || a.selectedShownIdx != wantIdx || wantIdx < 0 {
		t.Fatalf("open projection: shown %d index %d want %d", len(a.runsShown),
			a.selectedShownIdx, wantIdx)
	}
	if !tt.HasText("run row fix-auth") || !tt.HasText("run row review-perms") {
		t.Fatalf("opening the section did not draw its rows: %q", tt.Texts())
	}
	// Move off the header first, so its changed tooltip is a fresh hover
	// rather than the collapsed one still showing.
	tt.Move(5, 5)
	tt.Frame()
	tt.Move(header.X+header.W/2, header.Y+header.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("点击折叠运行") {
		t.Fatalf("open header tooltip missing: %q", tt.Texts())
	}

	if err := tt.Click("runs section row"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sidebarView().runsOpen {
		t.Fatal("clicking the header did not fold the Runs section")
	}
	if len(a.runsShown) != 0 || a.selectedShownIdx != -1 || tt.HasText("run row fix-auth") {
		t.Fatalf("folding left runs behind: shown %d index %d", len(a.runsShown), a.selectedShownIdx)
	}
	for _, label := range []string{"runs section chevron", "expand runs", "collapse runs"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("the runs header gained %q", label)
		}
	}
}

// A search forces the matching runs into view without changing the
// person's own choice; clearing the query returns to that choice.
func TestRunsSectionFilterForcesExpansion(t *testing.T) {
	a, tt := runsCollapseFixture(t)

	a.sidebarFilter = "fix"
	tt.Frame()
	if !tt.HasText("run row fix-auth") {
		t.Fatalf("the filter did not open the matching run: %q", tt.Texts())
	}
	if tt.HasText("run row review-perms") || len(a.runsShown) != 1 {
		t.Fatalf("the filter leaked other runs: shown %d %q", len(a.runsShown), tt.Texts())
	}
	if a.sidebarView().runsOpen {
		t.Fatal("the filter changed the person's fold choice")
	}

	// Clearing the query folds it again because the person never opened it.
	a.sidebarFilter = ""
	tt.Frame()
	if len(a.runsShown) != 0 || tt.HasText("run row fix-auth") {
		t.Fatal("clearing the filter kept the forced rows")
	}

	// Opening it during a search makes that the choice the cleared view
	// returns to.
	a.sidebarFilter = "fix"
	tt.Frame()
	if err := tt.Click("runs section row"); err != nil {
		t.Fatal(err)
	}
	a.sidebarFilter = ""
	tt.Frame()
	if !a.sidebarView().runsOpen || len(a.runsShown) != 3 {
		t.Fatalf("the search-time click was not kept: open=%v shown=%d",
			a.sidebarView().runsOpen, len(a.runsShown))
	}
}

// A folded Runs section contributes no rows to the filter's arrow keys;
// opening it restores them and the selected-row projection.
func TestRunsSectionCollapsedNavigationSkipsRuns(t *testing.T) {
	a, tt := runsCollapseFixture(t)
	state := a.sidebarView()
	for _, item := range state.nav {
		if item.runID != "" {
			t.Fatalf("collapsed Runs section put %q in navigation", item.runID)
		}
	}

	if err := tt.Click("runs section row"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	state = a.sidebarView()
	found := map[string]bool{}
	for _, item := range state.nav {
		if item.runID != "" {
			found[item.runID] = true
		}
	}
	for _, id := range []string{"run-1", "run-2", "run-3"} {
		if !found[id] {
			t.Fatalf("open Runs section navigation is missing %q: %+v", id, state.nav)
		}
	}
	wantIdx := -1
	for i := range a.runsShown {
		if a.runsShown[i].ID == a.selectedRun {
			wantIdx = i
		}
	}
	if wantIdx < 0 || a.selectedShownIdx != wantIdx {
		t.Fatalf("open Runs section selected index = %d, want %d", a.selectedShownIdx, wantIdx)
	}
}
