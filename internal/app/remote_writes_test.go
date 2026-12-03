package app

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/remote"
)

// TestRemoteFilesSaveCrossesTheHost is the Files write contract: an editable
// remote document saves through files.save with the chat's project, the
// project-relative path and the revision the read carried, and the reply's new
// revision becomes the document's own.
func TestRemoteFilesSaveCrossesTheHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "README.md", Path: "README.md"},
	}})
	f.backend.setFilesRead("README.md", remote.FilesReadResult{
		Path: "README.md", Size: 7, Text: "# hello", Revision: "rev-1",
	})
	f.online()

	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadFiles()
	})
	f.waitFiles("the host's root listing", func(a *App) bool {
		return len(a.files.data.entries) == 1 && !a.files.loading
	})
	f.ui.do(t, func() { f.app.openFilesFile("README.md") })
	f.waitFiles("the host's file", func(a *App) bool {
		return a.files.data.file != "" && a.files.data.text == "# hello" && !a.files.loading
	})

	// The read's revision is what makes the document editable at all.
	f.ui.do(t, func() { f.app.files.workspace.document.text = "# hello\nmore\n" })
	f.ui.do(t, func() { f.app.saveFilesDocument() })
	waitFor(t, "the host's files.save reply", 10*time.Second, func() bool {
		var saving bool
		f.ui.do(t, func() { saving = f.app.files.workspace.saving })
		return !saving
	})

	saves := f.backend.saveRequests()
	if len(saves) != 1 {
		t.Fatalf("files.save calls = %+v, want one", saves)
	}
	if call := saves[0]; call.ProjectID != remoteGitFilesProjectID ||
		call.Path != "README.md" || call.Text != "# hello\nmore\n" || call.Revision != "rev-1" {
		t.Fatalf("files.save = %+v, want the chat's project, the relative path and the read's revision", call)
	}
	var revision, original, saveErr string
	var dirty bool
	f.ui.do(t, func() {
		revision = f.app.files.workspace.document.revision
		original = f.app.files.workspace.document.original
		dirty = f.app.files.workspace.dirty()
		saveErr = f.app.files.workspace.saveErr
	})
	if revision != "host-rev-1-saved" {
		t.Fatalf("document revision = %q, want the host's reply", revision)
	}
	if original != "# hello\nmore\n" || dirty || saveErr != "" {
		t.Fatalf("document original=%q dirty=%v saveErr=%q, want the saved text and no pending edit", original, dirty, saveErr)
	}
}

// TestRemoteFilesSaveShowsTheHostsRefusal pins the failure side: the host's
// own conflict text reaches the workspace, and the draft stays open.
func TestRemoteFilesSaveShowsTheHostsRefusal(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "README.md", Path: "README.md"},
	}})
	f.backend.setFilesRead("README.md", remote.FilesReadResult{
		Path: "README.md", Size: 7, Text: "# hello", Revision: "rev-1",
	})
	f.backend.setFilesSaveError(errConflictTest)
	f.online()

	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadFiles()
	})
	f.waitFiles("the host's root listing", func(a *App) bool {
		return len(a.files.data.entries) == 1 && !a.files.loading
	})
	f.ui.do(t, func() { f.app.openFilesFile("README.md") })
	f.waitFiles("the host's file", func(a *App) bool {
		return a.files.data.file != "" && a.files.data.text == "# hello" && !a.files.loading
	})
	f.ui.do(t, func() { f.app.files.workspace.document.text = "# changed\n" })
	f.ui.do(t, func() { f.app.saveFilesDocument() })
	waitFor(t, "the host's files.save refusal", 10*time.Second, func() bool {
		var saving bool
		f.ui.do(t, func() { saving = f.app.files.workspace.saving })
		return !saving
	})
	var saveErr string
	var dirty bool
	f.ui.do(t, func() {
		saveErr = f.app.files.workspace.saveErr
		dirty = f.app.files.workspace.dirty()
	})
	if !strings.Contains(saveErr, "外部修改冲突") {
		t.Fatalf("save error = %q, want the host's conflict text", saveErr)
	}
	if !dirty {
		t.Fatal("the draft was dropped by a refused save")
	}
}

// errConflictTest is the host's save refusal text for the failure test.
var errConflictTest = &filesSaveConflictError{}

type filesSaveConflictError struct{}

func (*filesSaveConflictError) Error() string {
	return "外部修改冲突：原文件已变化，请保留草稿或丢弃后重新打开"
}
