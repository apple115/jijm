package app

import (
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
