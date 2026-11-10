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
	tt := ui.NewTester(a.View, 1280, 800)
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
	tt.ClickAt(r.X+10, r.Y+r.H/2)
}

// filesMarkdownDocumentApp is a Files panel showing one Markdown document
// in memory, without a read behind it.
func filesMarkdownDocumentApp(text, original, revision string) *App {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.inspector.width = 640
	target := filesTarget{key: "project:md", root: "/srv/workspace"}
	path := "/srv/workspace/README.md"
	a.files.req = filesRequest{target: target, file: path}
	a.files.data = filesData{file: path, text: original, size: len(original), revision: revision}
	a.files.workspace.document = filesDocument{
		target: target, path: path, original: original, text: text, revision: revision,
	}
	return a
}

// A Markdown document opens rendered, not as source, and its extension is
// matched without regard to case. An embedded image keeps its description
// as text instead of loading bytes.
func TestFilesMarkdownOpensRenderedByDefault(t *testing.T) {
	const text = "# 设计文档\n\n正文段落。\n\n![架构图](diagram.png)\n"
	for _, name := range []string{"README.md", "GUIDE.MARKDOWN"} {
		t.Run(name, func(t *testing.T) {
			_, tt := openFilesMarkdown(t, name, text, "rev-1", 0)
			if !tt.HasText("files markdown view") {
				t.Fatalf("Markdown opened as source: %q", tt.Texts())
			}
			if tt.HasText("files editor") {
				t.Fatalf("Markdown opened in the code editor: %q", tt.Texts())
			}
			if !tt.HasText("设计文档") {
				t.Fatalf("rendered heading missing: %q", tt.Texts())
			}
			if !tt.HasText("架构图") {
				t.Fatalf("image description missing: %q", tt.Texts())
			}
			if !tt.HasText("files markdown source") {
				t.Fatalf("source toggle missing: %q", tt.Texts())
			}
		})
	}
}

// The document bar's glyph turns a Markdown preview into its source and
// back, each with the other view's tip.
func TestFilesMarkdownToggleBetweenPreviewAndSource(t *testing.T) {
	const text = "# 标题\n\n正文\n"
	a := filesMarkdownDocumentApp(text, text, "rev-1")
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if !tt.HasText("files markdown view") || tt.HasText("files editor") {
		t.Fatalf("did not start in the preview: %q", tt.Texts())
	}
	if err := tt.Click("files markdown source"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.files.workspace.markdownSource {
		t.Fatal("source toggle did not take")
	}
	if !tt.HasText("files editor") || tt.HasText("files markdown view") {
		t.Fatalf("source not shown: %q", tt.Texts())
	}
	if !tt.HasText("files markdown preview") {
		t.Fatalf("preview toggle missing in source: %q", tt.Texts())
	}
	if err := tt.Click("files markdown preview"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.workspace.markdownSource {
		t.Fatal("preview toggle did not take")
	}
	if !tt.HasText("files markdown view") || tt.HasText("files editor") {
		t.Fatalf("preview not restored: %q", tt.Texts())
	}
}

// Files without a Markdown extension keep the editor and no toggle.
func TestFilesNonMarkdownHasNoPreviewToggle(t *testing.T) {
	a := filesWorkspaceFixture() // main.go
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if !tt.HasText("files editor") {
		t.Fatalf("code file lost its editor: %q", tt.Texts())
	}
	for _, unwanted := range []string{"files markdown view", "files markdown source", "files markdown preview"} {
		if tt.HasText(unwanted) {
			t.Fatalf("code file shows %q: %q", unwanted, tt.Texts())
		}
	}
}

// A request with a line, as a chat path:line link makes, opens the source
// so the existing jump still reaches the editor.
func TestFilesMarkdownLineRequestStartsInSource(t *testing.T) {
	const text = "# 标题\n\n第二行\n\n第三行\n"
	a, tt := openFilesMarkdown(t, "README.md", text, "rev-1", 3)
	if !tt.HasText("files editor") {
		t.Fatalf("line request did not show source: %q", tt.Texts())
	}
	if tt.HasText("files markdown view") {
		t.Fatalf("line request opened the preview: %q", tt.Texts())
	}
	if a.files.workspace.jumpLine != 0 {
		t.Fatalf("line jump not consumed: %d", a.files.workspace.jumpLine)
	}
	if !tt.HasText("files markdown preview") {
		t.Fatalf("preview toggle missing in source: %q", tt.Texts())
	}
}

// The preview renders the draft buffer, so unsaved Markdown is visible
// before it is written to disk.
func TestFilesMarkdownPreviewShowsUnsavedDraft(t *testing.T) {
	a := filesMarkdownDocumentApp("# 草稿标题\n\n草稿正文\n", "# 已保存标题\n", "rev-1")
	if !a.files.workspace.dirty() {
		t.Fatal("fixture is not dirty")
	}
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if !tt.HasText("files markdown view") {
		t.Fatalf("draft did not open in the preview: %q", tt.Texts())
	}
	if !tt.HasText("草稿标题") || !tt.HasText("草稿正文") {
		t.Fatalf("draft missing from the preview: %q", tt.Texts())
	}
	if tt.HasText("已保存标题") {
		t.Fatalf("preview shows the saved text instead of the draft: %q", tt.Texts())
	}
}

// A relative link opens inside the browsing root; links that are absolute
// or resolve outside it do nothing.
func TestFilesMarkdownRelativeLinkOpensInsideTheRootOnly(t *testing.T) {
	const text = "# 链接\n\n" +
		"[目标](docs/guide.md)\n\n" +
		"[越界](../outside.md)\n\n" +
		"[绝对](/etc/passwd)\n\n" +
		"[绝对内](/srv/workspace/docs/guide.md)\n"
	a := filesMarkdownDocumentApp(text, text, "rev-1")
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	clickFilesMarkdownLink(t, tt, "越界")
	if a.files.req.file != "/srv/workspace/README.md" {
		t.Fatalf("outside link navigated: %+v", a.files.req)
	}
	clickFilesMarkdownLink(t, tt, "绝对")
	if a.files.req.file != "/srv/workspace/README.md" {
		t.Fatalf("absolute link navigated: %+v", a.files.req)
	}
	clickFilesMarkdownLink(t, tt, "绝对内")
	if a.files.req.file != "/srv/workspace/README.md" {
		t.Fatalf("absolute in-root link navigated: %+v", a.files.req)
	}
	clickFilesMarkdownLink(t, tt, "目标")
	if a.files.req.file != "/srv/workspace/docs/guide.md" {
		t.Fatalf("relative link did not open the target: %+v", a.files.req)
	}
}

// A relative link's #Lxx line rides along, and a line request defaults to
// the source.
func TestFilesMarkdownRelativeLinkCarriesItsLine(t *testing.T) {
	const text = "# 链接\n\n[带行](docs/guide.md#L12)\n"
	a := filesMarkdownDocumentApp(text, text, "rev-1")
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	clickFilesMarkdownLink(t, tt, "带行")
	if a.files.req.file != "/srv/workspace/docs/guide.md" || a.files.req.line != 12 {
		t.Fatalf("request = %+v", a.files.req)
	}
	if !a.files.workspace.markdownSource || a.files.workspace.jumpLine != 12 {
		t.Fatalf("line link mode = source %v jump %d", a.files.workspace.markdownSource, a.files.workspace.jumpLine)
	}
}

// A relative link taken while the draft is dirty waits behind the same
// save, discard or cancel choice as any other navigation.
func TestFilesMarkdownLinkRespectsTheDirtyDraft(t *testing.T) {
	const saved = "# 原文\n\n[目标](docs/guide.md)\n"
	a := filesMarkdownDocumentApp(saved+"\n草稿\n", saved, "rev-1")
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	clickFilesMarkdownLink(t, tt, "目标")
	if a.files.workspace.next == nil {
		t.Fatal("dirty link navigation was not held")
	}
	if a.files.workspace.next.file != "/srv/workspace/docs/guide.md" {
		t.Fatalf("held request = %+v", a.files.workspace.next)
	}
	if a.files.req.file != "/srv/workspace/README.md" || !a.files.workspace.dirty() {
		t.Fatalf("dirty draft was replaced: req=%+v", a.files.req)
	}
}

// A read-only Markdown preview also renders by default, and its toggle
// still reaches the read-only source.
func TestFilesMarkdownReadOnlyPreviewRendersAndCanShowSource(t *testing.T) {
	const text = "# 只读标题\n\n只读正文\n"
	a := filesMarkdownDocumentApp(text, text, "")
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if !tt.HasText("files markdown view") {
		t.Fatalf("read-only Markdown did not render: %q", tt.Texts())
	}
	if tt.HasText("files preview") {
		t.Fatalf("read-only Markdown opened as source: %q", tt.Texts())
	}
	if !tt.HasText("files markdown source") {
		t.Fatalf("read-only source toggle missing: %q", tt.Texts())
	}
	if err := tt.Click("files markdown source"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("files preview") || tt.HasText("files markdown view") {
		t.Fatalf("read-only source not shown: %q", tt.Texts())
	}
	// The source of a read-only document stays read-only.
	if err := tt.Click("files preview"); err != nil {
		t.Fatal(err)
	}
	tt.Type("edited")
	tt.Frame()
	if a.files.workspace.dirty() {
		t.Fatal("read-only source accepted edits")
	}
}

// Web links go to the system opener; heading links stay in the document.
func TestFilesMarkdownWebAndHeadingLinks(t *testing.T) {
	text := "[网页](https://example.test/docs) [邮件](mailto:a@b.test)\n\n" +
		"前往 [目标](#设计要点)\n\n## 设计要点\n\n结尾\n"
	a := filesMarkdownDocumentApp(text, text, "rev-1")
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	clickFilesMarkdownLink(t, tt, "网页")
	clickFilesMarkdownLink(t, tt, "邮件")
	got := tt.OpenedURLs()
	if len(got) != 2 || got[0] != "https://example.test/docs" || got[1] != "mailto:a@b.test" {
		t.Fatalf("opened URLs = %v", got)
	}
	clickFilesMarkdownLink(t, tt, "目标")
	if a.files.workspace.markdownAnchor != "#设计要点" || a.files.workspace.markdownAnchorVersion == 0 {
		t.Fatalf("heading link not recorded: anchor=%q version=%d",
			a.files.workspace.markdownAnchor, a.files.workspace.markdownAnchorVersion)
	}
	if len(tt.OpenedURLs()) != 2 {
		t.Fatalf("heading link went to the system: %v", tt.OpenedURLs())
	}
}

// An empty read-only Markdown file keeps the empty state instead of a
// blank rendered page.
func TestFilesMarkdownEmptyStaysEmpty(t *testing.T) {
	a := filesMarkdownDocumentApp("", "", "")
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if !tt.HasText("空文件") || tt.HasText("files markdown view") {
		t.Fatalf("empty Markdown = %q", tt.Texts())
	}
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
