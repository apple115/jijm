package app

import (
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSidebarSelectionHighlightSlidesBetweenChats(t *testing.T) {
	a, tt := workbenchFixture(t)
	first := a.active()
	other := newChatState("第二条会话", "bbbb0002")
	other.meta.ProjectID = "p1"
	a.chats = append(a.chats, other)
	a.publishUI()
	openProjectRail(t, tt)
	// Let the rows' entrance and the pill's first placement settle before
	// comparing settled positions.
	tt.Advance(time.Second)
	tt.Frame()

	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s: %q", label, tt.Texts())
		}
		return r
	}
	closeTo := func(got, want ui.Rect) bool {
		const eps float32 = 0.6
		return math.Abs(float64(got.X-want.X)) <= float64(eps) &&
			math.Abs(float64(got.Y-want.Y)) <= float64(eps) &&
			math.Abs(float64(got.W-want.W)) <= float64(eps) &&
			math.Abs(float64(got.H-want.H)) <= float64(eps)
	}

	hid := "list highlight history"
	startRow := find("chat row " + first.meta.ID)
	start := find(hid)
	if !closeTo(start, startRow) {
		t.Fatalf("initial highlight %+v does not cover active row %+v", start, startRow)
	}
	targetRow := find("chat row " + other.meta.ID)
	if targetRow.Y == startRow.Y {
		t.Fatal("fixture rows share one Y")
	}

	if err := tt.Click("chat row " + other.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	tt.Frame()

	mid := find(hid)
	if !tt.HasText("chat row " + other.meta.ID) {
		t.Fatalf("target row missing: %q", tt.Texts())
	}
	targetNow := find("chat row " + other.meta.ID)
	lo, hi := startRow.Y, targetNow.Y
	if lo > hi {
		lo, hi = hi, lo
	}
	if !(mid.Y > lo && mid.Y < hi) {
		t.Fatalf("highlight should be in transit between rows: start=%v mid=%v target=%v", startRow.Y, mid.Y, targetNow.Y)
	}

	tt.Advance(time.Second)
	tt.Frame()
	final := find(hid)
	targetFinal := find("chat row " + other.meta.ID)
	if !closeTo(final, targetFinal) {
		t.Fatalf("settled highlight %+v does not cover target row %+v", final, targetFinal)
	}
}

// Folding the active chat's project takes its row out of the list. The
// highlight must fade with the row instead of keeping its old rectangle:
// after the fold reflows the list, that rectangle sits on whatever
// covered the spot (a project header, say), not on a selected row.
func TestSidebarHighlightHidesWhenActiveRowFoldedAway(t *testing.T) {
	a, tt := workbenchFixture(t)
	openProjectRail(t, tt)
	tt.Advance(time.Second)
	tt.Frame()

	pill, ok := tt.Find("list highlight history")
	if !ok {
		t.Fatalf("highlight missing before folding: %q", tt.Texts())
	}
	// Sample a strip inside the pill's top-right, clear of the row's text:
	// pill fill there, dock colour once the pill is gone.
	sample := func() color.RGBA {
		img := tt.Image()
		scale := float32(img.Bounds().Dx()) / 1512
		return img.RGBAAt(int((pill.X+pill.W-24)*scale), int((pill.Y+4)*scale))
	}
	if got := sample(); got.R < 250 {
		t.Fatalf("highlight does not cover its row before folding: %+v", got)
	}

	if err := tt.Click("project toggle p1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("chat row " + a.active().meta.ID) {
		t.Fatalf("folding kept the active row drawn: %q", tt.Texts())
	}
	tt.Advance(time.Second)
	tt.Frame()
	if got := sample(); got.R >= 250 {
		t.Fatalf("highlight still paints over the folded spot at %+v: %+v", pill, got)
	}

	// Unfolding brings the row back, and the highlight settles on it again.
	if err := tt.Click("project toggle p1"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.Frame()
	row, ok := tt.Find("chat row " + a.active().meta.ID)
	if !ok {
		t.Fatalf("active row missing after unfolding: %q", tt.Texts())
	}
	back, ok := tt.Find("list highlight history")
	if !ok {
		t.Fatalf("highlight missing after unfolding: %q", tt.Texts())
	}
	const eps = 0.6
	if math.Abs(float64(back.Y-row.Y)) > eps || math.Abs(float64(back.H-row.H)) > eps {
		t.Fatalf("highlight %+v does not cover active row %+v after unfolding", back, row)
	}
}
