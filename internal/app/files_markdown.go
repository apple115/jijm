package app

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// filesMarkdownPath reports whether path names a Markdown document, by
// extension and without regard to case.
func filesMarkdownPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// filesMarkdownView shows a Markdown document the way a reader sees it:
// selectable, scrollable, with the body font and monospaced code. It reads
// the draft text it is given, so unsaved edits show here too.
func (a *App) filesMarkdownView(c *ui.Context, path, text string) {
	w := &a.files.workspace
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Label("files markdown view").Children(func() {
		ui.Column(c).FillWidth().Padding(14, 18).Children(func() {
			box := ui.Column(c).FillWidth()
			o := &markdown.Options{Theme: &markdown.Theme{
				FontSize: textSize(textBody, 0),
				CodeFont: "monospace",
				CodeSize: markdownCodeSize(textSize(textBody, 0)),
			}}
			o.Theme.Font = a.fontFamily(fontBody)
			o.Anchor = w.markdownAnchor
			o.AnchorVersion = w.markdownAnchorVersion
			o.OnLink = func(dest string) { a.filesMarkdownLink(c, dest, path) }
			box.Children(func() { markdown.View(c, text, o) })
		})
	})
}

// filesMarkdownLink routes a preview's links: a heading scrolls within the
// document, a relative file opens in the Files panel when it stays inside
// the browsing root, and an http, https or mailto address goes to the
// system. Anything else, including an absolute path, does nothing.
func (a *App) filesMarkdownLink(c *ui.Context, dest, source string) {
	w := &a.files.workspace
	if strings.HasPrefix(dest, "#") {
		w.markdownAnchor = dest
		w.markdownAnchorVersion++
		return
	}
	if ref, ok := chatFileDestination(dest); ok {
		a.openFilesMarkdownRef(ref, source)
		return
	}
	if ui.SafeToOpen(dest) {
		c.OpenURL(dest)
	}
}

// openFilesMarkdownRef resolves a relative file reference against the
// Markdown document's own directory and opens it as a navigation, so a
// dirty draft keeps its save, discard or cancel choice.
func (a *App) openFilesMarkdownRef(ref chatFileRef, source string) {
	if ref.Path == "" || filepath.IsAbs(ref.Path) || strings.HasPrefix(ref.Path, "~") || source == "" {
		return
	}
	target := a.files.req.target
	if target.Root == "" {
		return
	}
	path := filepath.Join(filepath.Dir(source), filepath.FromSlash(ref.Path))
	if !filesInside(target.Root, path) {
		return
	}
	if ref.Dir {
		a.beginFilesRequest(target, path, "")
		return
	}
	req := filesRequest{target: target, file: path, line: ref.Line, anchor: ref.Anchor}
	if target == a.files.req.target && a.chatFileBindingValid(a.files.req.link) {
		req.link = a.files.req.link
	}
	req.git = a.filesGitBinding(target)
	a.beginFilesNavigation(req)
}
