package app

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/host"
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

// TestRemoteGitWriteCrossesTheHost is the Git write contract: staging,
// committing and switching a branch send git.write ops naming the chat's
// project, the panel's repository and the one operation, and a refusal the
// host puts in its result stays in the dialog's notice.
func TestRemoteGitWriteCrossesTheHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch:  "host-main",
		Entries: []remote.GitEntry{{X: "M", Y: " ", Path: "src/app.go"}},
	})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadGit()
	})
	f.waitGit("the host's status", func(a *App) bool {
		return a.git.data.Status.Branch == "host-main"
	})
	waitIdle := func(what string) {
		t.Helper()
		waitFor(t, what, 10*time.Second, func() bool {
			var busy, switching bool
			f.ui.do(t, func() {
				busy = f.app.git.write.busy
				switching = f.app.git.branchSwitching
			})
			return !busy && !switching
		})
	}

	f.ui.do(t, func() { f.app.stageGitPath("src/app.go") })
	waitIdle("the host's git.write reply")
	writes := f.backend.writeRequests()
	if len(writes) != 1 {
		var writeErr string
		var canWrite, remoteChat bool
		var targetOK bool
		f.ui.do(t, func() {
			writeErr = f.app.git.write.err
			canWrite = f.app.gitCanWrite()
			remoteChat = f.app.chatIsRemote(f.app.active())
			_, targetOK = f.app.gitTarget()
		})
		t.Fatalf("git.write calls = %+v, want the one stage (err=%q canWrite=%v remote=%v target=%v)",
			writes, writeErr, canWrite, remoteChat, targetOK)
	}
	if call := writes[0]; call.ProjectID != remoteGitFilesProjectID || call.Repo != "" ||
		call.Op.Kind != host.WriteStage || call.Op.Path != "src/app.go" {
		t.Fatalf("git.write = %+v, want a stage of src/app.go in the chat's project", call)
	}

	f.ui.do(t, func() {
		f.app.git.commitOpen = true
		f.app.git.commitMessage = "remote commit"
		f.app.submitGitCommit()
	})
	waitIdle("the host's commit reply")
	writes = f.backend.writeRequests()
	if len(writes) != 2 || writes[1].Op.Kind != host.WriteCommit || writes[1].Op.Message != "remote commit" {
		t.Fatalf("git.write calls = %+v, want the commit after the stage", writes)
	}

	// The host's own refusal travels in WriteResult.Error, not as a wire
	// error, and lands in the commit dialog's notice.
	f.ui.do(t, func() {
		f.app.git.commitOpen = true
		f.app.git.commitMessage = "refuse: empty index"
		f.app.submitGitCommit()
	})
	waitIdle("the host's refused commit")
	var commitErr string
	f.ui.do(t, func() { commitErr = f.app.git.commitErr })
	if !strings.Contains(commitErr, "nothing to commit") {
		t.Fatalf("commit error = %q, want git's refusal as the host reported it", commitErr)
	}

	f.ui.do(t, func() { f.app.switchGitBranch("dev") })
	waitIdle("the host's branch switch")
	writes = f.backend.writeRequests()
	if len(writes) != 4 || writes[3].Op.Kind != host.WriteSwitchBranch || writes[3].Op.Name != "dev" {
		t.Fatalf("git.write calls = %+v, want the branch switch last", writes)
	}
}

// errConflictTest is the host's save refusal text for the failure test.
var errConflictTest = &filesSaveConflictError{}

type filesSaveConflictError struct{}

func (*filesSaveConflictError) Error() string {
	return "外部修改冲突：原文件已变化，请保留草稿或丢弃后重新打开"
}
