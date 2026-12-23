package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func TestSidebarChatDeleteRespectsReduceMotion(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta", "gamma")
	base := time.UnixMilli(1_763_400_000_000)
	for i, c := range chats {
		c.meta.Updated = base.Add(time.Duration(len(chats)-i) * time.Minute).UnixMilli()
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	betaBefore, _ := tt.Find("chat row beta")
	a.requestDeleteChat(chats[1].meta.ID)
	a.confirmDelete()
	tt.Frame()
	finishPendingChatDeletes(a)
	tt.Frame()

	gammaAfter, _ := tt.Find("chat row gamma")
	if gammaAfter.Y != betaBefore.Y {
		t.Fatalf("ReduceMotion gamma Y = %v, want immediate %v", gammaAfter.Y, betaBefore.Y)
	}
}

// Archiving from the sidebar moves the remaining rows up in place: only the
// archived row collapses, while the rows around it keep their elements and
// glide to their new slots instead of replaying their entrance.
func TestSidebarArchiveMovesSiblingsWithoutReentering(t *testing.T) {
	a, tt := workbenchFixture(t)
	for i := 1; i <= 3; i++ {
		c := newChatState(fmt.Sprintf("archive sidebar %d", i), "p1")
		c.meta.ID = fmt.Sprintf("eeee000%d", i)
		a.chats = append(a.chats, c)
	}
	a.publishUI()
	openProjectRail(t, tt)
	tt.Advance(time.Second)
	tt.Frame()

	row := func(id string) ui.Rect {
		t.Helper()
		r, ok := tt.Find("chat row " + id)
		if !ok {
			t.Fatalf("missing chat row %s: %q", id, tt.Texts())
		}
		return r
	}
	target := a.chats[2]
	keep := a.chats[3]
	targetBefore := row(target.meta.ID)
	keepBefore := row(keep.meta.ID)
	if keepBefore.Y <= targetBefore.Y {
		t.Fatalf("fixture order target=%v keep=%v", targetBefore, keepBefore)
	}

	a.archiveChatFromSidebar(target)
	tt.Frame()
	keepStart := row(keep.meta.ID)
	if keepStart.Y != keepBefore.Y {
		t.Fatalf("archiving re-entered the remaining row at Y=%v, want its old Y=%v", keepStart.Y, keepBefore.Y)
	}

	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	keepMid := row(keep.meta.ID)
	if keepMid.Y >= keepBefore.Y || keepMid.Y <= targetBefore.Y {
		t.Fatalf("remaining row did not glide toward the gap: old=%v mid=%v target=%v",
			keepBefore.Y, keepMid.Y, targetBefore.Y)
	}

	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if keepEnd := row(keep.meta.ID); keepEnd.Y != targetBefore.Y {
		t.Fatalf("remaining row settled at Y=%v, want %v", keepEnd.Y, targetBefore.Y)
	}
}

// A new chat pushes the existing rows down in place: only the new row enters,
// while the rows already listed keep their elements and glide to their slots.
func TestSidebarNewChatSlidesExistingRowsWithoutReentering(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host"}
	for i := 1; i <= 3; i++ {
		c := newChatState(fmt.Sprintf("new chat sidebar %d", i), "p1")
		c.meta.ID = fmt.Sprintf("eeee010%d", i)
		c.meta.ProjectID = "p1"
		a.chats = append(a.chats, c)
	}
	a.publishUI()
	openProjectRail(t, tt)
	tt.Advance(time.Second)
	tt.Frame()

	row := func(id string) ui.Rect {
		t.Helper()
		r, ok := tt.Find("chat row " + id)
		if !ok {
			t.Fatalf("missing chat row %s: %q", id, tt.Texts())
		}
		return r
	}
	old := a.chats[2]
	before := row(old.meta.ID)

	a.newChat()
	a.publishUI()
	tt.Frame()
	if got := row(old.meta.ID); got.Y != before.Y {
		t.Fatalf("new chat re-entered the existing row at Y=%v, want its old Y=%v", got.Y, before.Y)
	}

	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	mid := row(old.meta.ID)
	if mid.Y <= before.Y {
		t.Fatalf("existing row did not glide down: old=%v mid=%v", before.Y, mid.Y)
	}

	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	end := row(old.meta.ID)
	if end.Y <= mid.Y {
		t.Fatalf("existing row did not settle below: mid=%v end=%v", mid.Y, end.Y)
	}
	created := a.chats[len(a.chats)-1]
	if fresh := row(created.meta.ID); fresh.Y >= before.Y {
		t.Fatalf("new row %v is not above the pushed row %v", fresh, before)
	}
}

func TestArchiveRestoreAnimatesExitAndSiblingSlide(t *testing.T) {
	f := newArchiveFixture(t)
	extra := newChatState("更早的归档", f.done.meta.ProjectID)
	extra.meta.ID = "dddd0002"
	f.app.chats = append(f.app.chats, extra)
	if _, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.setChatArchived(extra, true, archiveTestTime.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.app.openArchive()
	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()

	firstBefore, ok := tt.Find("archive row " + f.done.meta.ID)
	if !ok {
		t.Fatalf("first archive row missing: %q", tt.Texts())
	}
	secondBefore, ok := tt.Find("archive row " + extra.meta.ID)
	if !ok {
		t.Fatalf("second archive row missing: %q", tt.Texts())
	}

	if err := tt.Click("archive restore " + f.done.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	secondStart, _ := tt.Find("archive row " + extra.meta.ID)
	if secondStart.Y <= firstBefore.Y || secondStart.Y >= secondBefore.Y {
		t.Fatalf("restored sibling at %v at t=0, want between %v and %v", secondStart.Y, firstBefore.Y, secondBefore.Y)
	}

	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	secondMid, _ := tt.Find("archive row " + extra.meta.ID)
	if secondMid.Y <= firstBefore.Y || secondMid.Y >= secondBefore.Y {
		t.Fatalf("mid-exit archive row Y = %v, want between %v and %v",
			secondMid.Y, firstBefore.Y, secondBefore.Y)
	}

	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	secondEnd, _ := tt.Find("archive row " + extra.meta.ID)
	if secondEnd.Y != firstBefore.Y {
		t.Fatalf("settled archive row Y = %v, want %v", secondEnd.Y, firstBefore.Y)
	}
}

func TestDraftImageChipRemoveAnimatesSiblingSlide(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	path1 := writeImage(t, "first.png", pngBytes(t))
	path2 := writeImage(t, "second.png", pngBytes(t))
	a.addImagePaths([]string{path1, path2})
	if len(c.images) != 2 {
		t.Fatalf("expected 2 draft images, got %d", len(c.images))
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()

	firstBefore, ok := tt.Find("attachment 1 first.webp")
	if !ok {
		t.Fatalf("first chip missing: %q", tt.Texts())
	}
	secondBefore, ok := tt.Find("attachment 2 second.webp")
	if !ok {
		t.Fatalf("second chip missing: %q", tt.Texts())
	}
	if secondBefore.X <= firstBefore.X {
		t.Fatalf("second chip %+v is not right of first %+v", secondBefore, firstBefore)
	}

	if err := tt.Click("remove image attachment 1 first.webp"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Note: after removal, index 0 is second.webp so its label becomes "attachment 1 second.webp".
	secondStart, ok := tt.Find("attachment 1 second.webp")
	if !ok {
		t.Fatalf("remaining chip missing: %q", tt.Texts())
	}
	if secondStart.X <= firstBefore.X || secondStart.X >= secondBefore.X {
		t.Fatalf("remaining chip at X=%v at t=0, want between %v and %v", secondStart.X, firstBefore.X, secondBefore.X)
	}

	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	secondMid, _ := tt.Find("attachment 1 second.webp")
	if secondMid.X <= firstBefore.X || secondMid.X >= secondBefore.X {
		t.Fatalf("mid-exit chip X = %v, want strictly between %v and %v",
			secondMid.X, firstBefore.X, secondBefore.X)
	}

	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	secondEnd, _ := tt.Find("attachment 1 second.webp")
	if secondEnd.X != firstBefore.X {
		t.Fatalf("settled chip X = %v, want %v", secondEnd.X, firstBefore.X)
	}
}
