package app

import (
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	jui "jijm/internal/ui"
)

func filesMarkdownPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

func (a *App) filesMarkdownView(path string, text func() string) {
	w := &a.files.workspace
	source := sel(a, text)
	anchor := sel(a, func() string { return w.markdownAnchor })
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Label("files markdown view").Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space16, jui.Space20)).Children(func() {
			box := ui.Column().Style(s.Width(s.Fill))
			o := &markdown.Options{Theme: &markdown.Theme{
				FontSize: textSize(textBody, 0),
				CodeFont: "monospace",
				CodeSize: markdownCodeSize(textSize(textBody, 0)),
			}}
			o.Theme.Font = a.fontFamily(fontBody)
			o.Anchor = anchor.Get
			o.OnLink = func(dest string) { a.filesMarkdownLink(dest, path) }
			box.Children(func() {
				w.markdownView = markdown.View(source, o)
			})
		})
	})
}

func (a *App) filesMarkdownLink(dest, source string) {
	c := ui.Current()
	w := &a.files.workspace
	if strings.HasPrefix(dest, "#") {
		w.markdownAnchor = dest
		w.markdownAnchorVersion++
		if w.markdownView != nil {
			w.markdownView.ScrollToAnchor(dest)
		}
		a.publishUI()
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
