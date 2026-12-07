package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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

	firstBefore, ok := tt.Find("attachment 1 first.png")
	if !ok {
		t.Fatalf("first chip missing: %q", tt.Texts())
	}
	secondBefore, ok := tt.Find("attachment 2 second.png")
	if !ok {
		t.Fatalf("second chip missing: %q", tt.Texts())
	}
	if secondBefore.X <= firstBefore.X {
		t.Fatalf("second chip %+v is not right of first %+v", secondBefore, firstBefore)
	}

	if err := tt.Click("remove image attachment 1 first.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Note: after removal, index 0 is second.png so its label becomes "attachment 1 second.png".
	secondStart, ok := tt.Find("attachment 1 second.png")
	if !ok {
		t.Fatalf("remaining chip missing: %q", tt.Texts())
	}
	if secondStart.X <= firstBefore.X || secondStart.X >= secondBefore.X {
		t.Fatalf("remaining chip at X=%v at t=0, want between %v and %v", secondStart.X, firstBefore.X, secondBefore.X)
	}

	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	secondMid, _ := tt.Find("attachment 1 second.png")
	if secondMid.X <= firstBefore.X || secondMid.X >= secondBefore.X {
		t.Fatalf("mid-exit chip X = %v, want strictly between %v and %v",
			secondMid.X, firstBefore.X, secondBefore.X)
	}

	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	secondEnd, _ := tt.Find("attachment 1 second.png")
	if secondEnd.X != firstBefore.X {
		t.Fatalf("settled chip X = %v, want %v", secondEnd.X, firstBefore.X)
	}
}

func TestSettingsTerminalPresetDeleteAnimatesSiblingSlide(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	if err := a.upsertTerminalPreset(TerminalPreset{ID: "p-agy", Name: "agy", Command: "agy"}); err != nil {
		t.Fatal(err)
	}
	if err := a.upsertTerminalPreset(TerminalPreset{ID: "p-claude", Name: "claude", Command: "claude"}); err != nil {
		t.Fatal(err)
	}
	a.settingsOpen = true
	a.settingsForm.section = settingsSectionPaths
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()

	firstBefore, ok := tt.Find("terminal preset row agy")
	if !ok {
		t.Fatalf("first preset missing: %q", tt.Texts())
	}
	secondBefore, ok := tt.Find("terminal preset row claude")
	if !ok {
		t.Fatalf("second preset missing: %q", tt.Texts())
	}

	if err := tt.Click("delete terminal preset p-agy"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	secondStart, _ := tt.Find("terminal preset row claude")
	if secondStart.Y <= firstBefore.Y || secondStart.Y >= secondBefore.Y {
		t.Fatalf("preset at %v at t=0, want between %v and %v", secondStart.Y, firstBefore.Y, secondBefore.Y)
	}

	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	secondMid, _ := tt.Find("terminal preset row claude")
	if secondMid.Y <= firstBefore.Y || secondMid.Y >= secondBefore.Y {
		t.Fatalf("mid-exit preset Y = %v, want strictly between %v and %v",
			secondMid.Y, firstBefore.Y, secondBefore.Y)
	}

	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	secondEnd, _ := tt.Find("terminal preset row claude")
	if secondEnd.Y != firstBefore.Y {
		t.Fatalf("settled preset Y = %v, want %v", secondEnd.Y, firstBefore.Y)
	}
}
