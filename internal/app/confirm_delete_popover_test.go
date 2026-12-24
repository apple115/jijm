package app

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The delete confirmation anchors on the row that asked for it: no centered
// dialog, and the popover opens beside that row instead of mid-screen.
func TestConfirmDeleteAnchorsBesideChatRow(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "anchor alpha", "anchor beta")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	base := time.UnixMilli(1_763_400_000_000)
	for i, c := range chats {
		c.meta.ProjectID = "p1"
		c.meta.Updated = base.Add(time.Duration(i) * time.Minute).UnixMilli()
	}
	a.selectedProjectID = "p1"
	a.workbenchPage = pageChat
	a.sidebarWidth = workbenchRailWidth
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()

	rowName := "chat row " + chats[1].meta.ID
	if err := tt.RightClick(rowName); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.confirmDialog.open || a.confirmDialog.anchor != confirmAnchorChatRow {
		t.Fatalf("confirmation %+v, want the chat-row anchored popover", a.confirmDialog)
	}
	if node, ok := tt.AccessByRole(ui.RoleDialog, ""); ok {
		t.Fatalf("anchored confirmation also built the centered dialog: %+v", node.Bounds)
	}
	row, ok := tt.Find(rowName)
	if !ok {
		t.Fatalf("chat row %q missing", rowName)
	}
	panel, ok := tt.Find("confirm delete popover")
	if !ok {
		t.Fatalf("confirm popover missing beside the row: %q", tt.Texts())
	}
	rb, pb := row, panel
	if pb.X < rb.X+rb.W-1 {
		t.Fatalf("popover x %.1f opens left of the row's right edge %.1f", pb.X, rb.X+rb.W)
	}
	if pb.Y >= rb.Y+rb.H || pb.Y+pb.H <= rb.Y {
		t.Fatalf("popover y %.1f..%.1f does not overlap the row y %.1f..%.1f", pb.Y, pb.Y+pb.H, rb.Y, rb.Y+rb.H)
	}

	if os.Getenv("JIJM_SHOTS") == "1" {
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatal("cannot locate the test source")
		}
		dir := filepath.Join(filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..")), "build", "delete-dialog-shots")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "anchored.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.chats) != 1 || a.chats[0].meta.ID != chats[0].meta.ID {
		t.Fatalf("chats after anchored delete %+v", a.chats)
	}
}
