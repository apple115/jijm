package app

import (
	"path/filepath"
	"testing"

	"jijm/internal/remote"
)

func TestRemoteFilesPanelBrowsesHostProject(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "src", Path: "src", Dir: true},
		{Name: "README.md", Path: "README.md"},
		{Name: "logo.bin", Path: "logo.bin", Size: 2048},
		{Name: "big.txt", Path: "big.txt", Size: 999999},
	}})
	f.backend.setFilesList("src", remote.FilesListResult{Path: "src", Entries: []remote.FileEntry{
		{Name: "main.go", Path: "src/main.go"},
	}})
	f.backend.setFilesRead("README.md", remote.FilesReadResult{
		Path: "README.md", Size: 7, Text: "# hello",
	})
	f.backend.setFilesRead("logo.bin", remote.FilesReadResult{
		Path: "logo.bin", Size: 2048, Binary: true,
	})
	f.backend.setFilesRead("big.txt", remote.FilesReadResult{
		Path: "big.txt", Size: 999999, Truncated: true, Text: "head of the file",
	})
	f.online()

	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadFiles()
	})
	f.waitFiles("the host's root listing", func(a *App) bool {
		return len(a.files.data.entries) == 4 && !a.files.loading
	})
	root := f.filesData()
	if names := remoteGitFilesEntryNames(root.entries); names != "src,README.md,big.txt,logo.bin" {
		t.Fatalf("root entries = %s, want the folders above the files in name order", names)
	}
	if !root.entries[0].Dir || root.entries[1].Dir || root.entries[2].Dir || root.entries[3].Dir {
		t.Fatalf("entries = %+v, want the wire dir flags", root.entries)
	}

	f.ui.do(t, func() { f.app.enterFilesDir("src") })
	f.waitFiles("the host's subdirectory", func(a *App) bool {
		return len(a.files.data.entries) == 1 && a.files.data.entries[0].Name == "main.go"
	})
	lists := f.backend.listRequests()
	if len(lists) != 2 || lists[0].ProjectID != remoteGitFilesProjectID ||
		lists[0].Dir != "" || lists[1].ProjectID != remoteGitFilesProjectID ||
		lists[1].Dir != "src" {
		t.Fatalf("files.list calls = %+v, want root then src for the chat's project", lists)
	}

	f.ui.do(t, func() { f.app.filesUp() })
	f.waitFiles("the project root again", func(a *App) bool {
		return len(a.files.data.entries) == 4
	})
	if lists := f.backend.listRequests(); lists[len(lists)-1].Dir != "" {
		t.Fatalf("last files.list = %+v, want the root", lists)
	}

	f.ui.do(t, func() { f.app.openFilesFile("README.md") })
	f.waitFiles("the host's text file", func(a *App) bool {
		return a.files.data.file != "" && !a.files.loading
	})
	text := f.filesData()
	if text.text != "# hello" || text.size != 7 || text.binary || text.truncated {
		t.Fatalf("text data = %+v, want the host's content", text)
	}
	if filepath.Base(text.file) != "README.md" {
		t.Fatalf("file = %q, want the opened name", text.file)
	}
	var readOnly bool
	f.ui.do(t, func() {
		readOnly = f.app.files.workspace.document.revision == "" &&
			!f.app.files.workspace.dirty()
	})
	if !readOnly {
		t.Fatal("a remote file opened as an editable document, want read-only")
	}

	f.ui.do(t, func() { f.app.openFilesFile("logo.bin") })
	f.waitFiles("the host's binary file", func(a *App) bool {
		return a.files.data.file != "" && !a.files.loading
	})
	binary := f.filesData()
	if !binary.binary || binary.size != 2048 || binary.text != "" {
		t.Fatalf("binary data = %+v, want the binary placeholder with the wire size", binary)
	}

	f.ui.do(t, func() { f.app.openFilesFile("big.txt") })
	f.waitFiles("the host's truncated file", func(a *App) bool {
		return a.files.data.file != "" && !a.files.loading
	})
	truncated := f.filesData()
	if !truncated.truncated || truncated.size != 999999 || truncated.text == "" {
		t.Fatalf("truncated data = %+v, want the head and the truncation flag", truncated)
	}

	reads := f.backend.readRequests()
	var paths []string
	for _, call := range reads {
		if call.ProjectID != remoteGitFilesProjectID {
			t.Fatalf("files.read = %+v, want the chat's project", call)
		}
		paths = append(paths, call.Path)
	}
	if got := remoteGitFilesJoin(paths); got != "README.md,logo.bin,big.txt" {
		t.Fatalf("files.read paths = %s, want project-relative paths", got)
	}
}

func remoteGitFilesEntryNames(entries []pathEntry) string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name
	}
	return remoteGitFilesJoin(names)
}

func remoteGitFilesJoin(values []string) string {
	out := ""
	for i, value := range values {
		if i > 0 {
			out += ","
		}
		out += value
	}
	return out
}
