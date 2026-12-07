package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// filesMarkdownReply is the Files helper's answer for a text read.
func filesMarkdownReply(text, revision string) string {
	payload, _ := json.Marshal(map[string]any{
		"text": text, "size": len(text), "revision": revision,
	})
	return string(payload)
}

// openFilesMarkdown opens a Markdown document through the panel's own
// navigation, so the default view mode is the one an open really gets.
func openFilesMarkdown(t *testing.T, name, text, revision string, line int) (*App, *ui.Tester) {
	t.Helper()
	a := filesPanelApp(nil)
	a.files.rpc = &fakeFilesRPC{execRes: okExec(filesMarkdownReply(text, revision))}
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	a.beginFilesNavigation(filesRequest{
		target: a.files.req.target,
		file:   "/srv/app/" + name,
		line:   line,
	})
	select {
	case fn := <-posted:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("Markdown file read did not complete")
	}
	tt := ui.NewTester(a.View, float32(1280), float32(800))
	tt.Frame()
	return a, tt
}

// clickFilesMarkdownLink clicks the text at its leading edge. A paragraph
// holding only a link has the same label as the link itself, and Find
// returns the paragraph first; its center can lie past the link's text.
func clickFilesMarkdownLink(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("link %q missing: %q", label, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: r.X + 10, Y: r.Y + r.H/2})
}

// filesMarkdownDocumentApp is a Files panel showing one Markdown document
// in memory, without a read behind it.
func filesMarkdownDocumentApp(text, original, revision string) *App {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles
	target := filesTarget{Key: "project:md", Root: "/srv/workspace"}
	path := "/srv/workspace/README.md"
	a.files.req = filesRequest{target: target, file: path}
	a.files.data = filesData{file: path, text: original, size: len(original), revision: revision}
	a.files.workspace.document = filesDocument{
		target: target, path: path, original: original, text: text, revision: revision,
	}
	return a
}

// Every extension check follows the same rule, including the ones mixed
// with other characters that only look like Markdown.
func TestFilesMarkdownPathDetection(t *testing.T) {
	for path, want := range map[string]bool{
		"/a/README.md": true, "/a/README.MD": true, "/a/NOTES.Markdown": true,
		"/a/README": false, "/a/README.md.txt": false, "/a/README.markdown.go": false, "": false,
	} {
		if got := filesMarkdownPath(path); got != want {
			t.Errorf("filesMarkdownPath(%q) = %v, want %v", path, got, want)
		}
	}
}
