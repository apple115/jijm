package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddDroppedPathsRoutesImagesAndFilesToDraft(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	imgPath := writeImage(t, "shot.png", pngBytes(t))
	pdfPath := filepath.Join(t.TempDir(), "报告.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4 dropped"), 0o600); err != nil {
		t.Fatal(err)
	}
	txtPath := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(txtPath, []byte("dropped notes"), 0o600); err != nil {
		t.Fatal(err)
	}

	a.addDroppedPaths([]string{pdfPath, imgPath, txtPath})

	if len(a.draftImages) != 1 || a.draftImages[0].MediaType != "image/webp" {
		t.Fatalf("draft images = %+v, notices = %+v", a.draftImages, a.notices)
	}
	if len(a.draftAttachments) != 2 || a.draftAttachments[0].Name != "报告.pdf" || a.draftAttachments[1].Name != "notes.txt" {
		t.Fatalf("draft attachments = %+v, notices = %+v", a.draftAttachments, a.notices)
	}
	if len(c.images) != 1 || len(c.attachments) != 2 {
		t.Fatalf("chat mirror images = %+v attachments = %+v", c.images, c.attachments)
	}
	if len(a.notices) != 0 {
		t.Fatalf("notices = %+v, want none", a.notices)
	}
}

func TestAddDroppedPathsRefusedInAside(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	c.btw.open = true
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("dropped notes"), 0o600); err != nil {
		t.Fatal(err)
	}

	a.addDroppedPaths([]string{path})

	if len(a.draftAttachments) != 0 || len(a.draftImages) != 0 {
		t.Fatalf("draft after aside drop = images %+v attachments %+v", a.draftImages, a.draftAttachments)
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "旁白") {
		t.Fatalf("notices = %+v", a.notices)
	}
}

func TestAddDroppedPathsRefusesDirectory(t *testing.T) {
	a := New("")
	activeChat(t, a)
	dir := filepath.Join(t.TempDir(), "folder")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	a.addDroppedPaths([]string{dir})

	if len(a.draftAttachments) != 0 || len(a.draftImages) != 0 {
		t.Fatalf("draft after directory drop = images %+v attachments %+v", a.draftImages, a.draftAttachments)
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "folder") {
		t.Fatalf("notices = %+v", a.notices)
	}
}
