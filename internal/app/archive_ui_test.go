package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestArchivePageListsOnlyArchivedChatsAndRestores pins the page's job: the
// archived chat is a row, an ordinary chat is not, and 恢复 brings the chat
// back to the sidebar list.
func TestArchivePageListsOnlyArchivedChatsAndRestores(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	f.app.openArchive()
	tt := ui.NewTester(f.app.View, 1100, 720)
	tt.Frame()

	if _, ok := tt.Find("archive frame"); !ok {
		t.Fatalf("archive frame missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("archive row " + f.done.meta.ID); !ok {
		t.Fatalf("archived chat row missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("archive row " + f.running.meta.ID); ok {
		t.Fatalf("a visible chat is in the archive page: %q", tt.Texts())
	}
	if !tt.HasText("完成的会话") {
		t.Fatalf("archived title missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("archive restore " + f.done.meta.ID); !ok {
		t.Fatalf("restore action missing: %q", tt.Texts())
	}

	if err := tt.Click("archive restore " + f.done.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if chatArchived(f.done) {
		t.Fatal("恢复 did not clear the archive state")
	}
	if !tt.HasText("没有归档的对话") {
		t.Fatalf("empty state missing after restore: %q", tt.Texts())
	}

	// The page switches to Settings in one click; the chat header's gear is
	// not drawn while the archive page owns the column.
	if _, ok := tt.Find("open settings from archive"); !ok {
		t.Fatalf("settings entry missing from the archive header: %q", tt.Texts())
	}
	if err := tt.Click("open settings from archive"); err != nil {
		t.Fatal(err)
	}
	if !f.app.settingsOpen || f.app.archive.open {
		t.Fatalf("settings switch left settings=%v archive=%v", f.app.settingsOpen, f.app.archive.open)
	}
}

// TestArchivePageEmptyStateAndSearch covers the empty page and the query
// narrowing the list to matching archived chats.
func TestArchivePageEmptyStateAndSearch(t *testing.T) {
	f := newArchiveFixture(t)
	f.app.openArchive()
	tt := ui.NewTester(f.app.View, 1100, 720)
	tt.Frame()
	if !tt.HasText("没有归档的对话") {
		t.Fatalf("empty archive page missing its state: %q", tt.Texts())
	}

	extra := newChatState("旧的发布会话", "p1")
	extra.meta.ID = "dddd0002"
	f.app.chats = append(f.app.chats, extra)
	for _, chat := range []*chatState{f.done, extra} {
		if _, err := f.app.setChatArchived(chat, true, archiveTestTime); err != nil {
			t.Fatal(err)
		}
	}
	f.app.archive.query = "发布"
	tt.Frame()
	if _, ok := tt.Find("archive row " + extra.meta.ID); !ok {
		t.Fatalf("matching archived chat missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("archive row " + f.done.meta.ID); ok {
		t.Fatalf("non-matching archived chat still shown: %q", tt.Texts())
	}
}

// TestSidebarHidesArchivedChatsAndShowsArchiveEntry is the entry and the
// ordinary-list rule in one frame: the 归档 row sits in the sidebar, and the
// archived chat's own row is gone until it is restored.
func TestSidebarHidesArchivedChatsAndShowsArchiveEntry(t *testing.T) {
	f := newArchiveFixture(t)
	tt := ui.NewTester(f.app.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("archive entry"); !ok {
		t.Fatalf("archive entry missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row 完成的会话"); !ok {
		t.Fatalf("the chat is missing before archiving: %q", tt.Texts())
	}

	if _, err := f.app.setChatArchived(f.done, true, archiveTestTime); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat row 完成的会话"); ok {
		t.Fatalf("an archived chat still has a sidebar row: %q", tt.Texts())
	}
	if !tt.HasText("归档") {
		t.Fatalf("the archive entry lost its label: %q", tt.Texts())
	}

	if err := tt.Click("archive entry"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !f.app.archive.open {
		t.Fatal("the archive entry did not open the page")
	}
}
