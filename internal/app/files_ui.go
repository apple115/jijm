package app

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// filesIconButton is the inspector's quiet glyph control: a 26px square,
// smaller than the window's main controls, so a header row stays calm.
func filesIconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	return filesIconButtonReason(c, ic, label, tip, "", disabled, fn)
}

// filesIconButtonReason is filesIconButton with the reason the control is
// unavailable now. A disabled button hides its own tooltip, so the tip
// lives on an enabled wrapper around it and the reason joins it while the
// button is dimmed.
func filesIconButtonReason(c *ui.Context, ic *ui.SVG, label, tip, reason string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	shown := tip
	if disabled && reason != "" {
		shown = tip + "：" + reason
	}
	var row ui.Element
	row = ui.Row(c).AlignItems(ui.Center).Shrink(0).Tooltip(shown).Children(func() {
		b := ui.ButtonBase(c).Width(26).Height(26).Radius(6).Label(label).Children(func() {
			ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
		})
		if disabled {
			b.Disabled(true).Opacity(0.35)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !disabled {
			fn()
		}
	})
	return row
}

// filesListAppearance tints a chosen row with the accent's soft wash rather
// than a solid fill, as the calm artboard selects files. The row's own text
// and glyphs take the real accent.
func filesListAppearance(t *ui.Theme) *ui.Theme {
	// The list's chosen row is the selected step of paper, as everywhere
	// else: no tint, no hue.
	soft := *t
	soft.Accent = t.SurfacePressed
	soft.AccentText = t.Text
	return &soft
}

// filesSizeLabel is a file's size in the design's compact steps: bytes up
// to a kilobyte, then one decimal below ten and whole numbers above it.
func filesSizeLabel(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	value, unit := float64(size)/1024, 0
	units := []string{"K", "M", "G", "T"}
	for value >= 1024 && unit < len(units)-1 {
		value, unit = value/1024, unit+1
	}
	// The design keeps one decimal until a size reaches three digits, so
	// 6.0K and 18.5K stay exact while 128K drops the empty fraction.
	if value < 100 {
		return strconv.FormatFloat(value, 'f', 1, 64) + units[unit]
	}
	return strconv.FormatFloat(value, 'f', 0, 64) + units[unit]
}

// filesRow draws one row of a directory listing, as the design does: a
// leading glyph (a chevron for a folder, an arrow for "..", a faint page
// for a file), the name, and a file's size at the right edge. Folders sit
// under no second head; files follow the one quiet caption. A chosen row is
// the selected step of paper, as every other list's choice is.
func filesRow(c *ui.Context, row filesListRow, selected bool, t *ui.Theme) {
	if row.caption {
		// The caption is a section head: it stays put while the files below
		// scroll under it, so it paints the panel's own surface.
		ui.Row(c).FillWidth().Height(24).AlignItems(ui.Center).Label("files section caption").
			Padding(0, 10).Background(inspectorSurface(t)).Children(func() {
			ui.Text(c, row.name).FontSize(textSize(textInterface, -2)).FontWeight(600).
				TextColor(inkTertiaryColor(t)).SingleLine()
		})
		return
	}
	ic := iconFile
	iconColor := t.TextMuted.Mix(t.Background, 0.7)
	nameColor := t.TextMuted
	glyphSize := float32(11)
	height := float32(24)
	switch {
	case row.up:
		ic, glyphSize, height = iconArrowLeft, 11, 26
	case row.dir:
		ic, glyphSize, height = iconChevronRight, 11, 26
	}
	if selected {
		nameColor = t.Text
	}
	ui.Row(c).FillWidth().Height(height).AlignItems(ui.Center).Label("path entry " + row.name).Children(func() {
		ui.Row(c).Grow(1).FillHeight().Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, ic).FontSize(glyphSize).TextColor(iconColor).Shrink(0)
			ui.Text(c, row.name).FontSize(textSize(textInterface, 0)).SingleLine().TextColor(nameColor).
				Grow(1).MinWidth(0)
			if !row.dir && !row.up {
				ui.Text(c, filesSizeLabel(row.size)).Font("monospace").
					FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).Shrink(0)
			}
		})
	})
}

// filesCrumb is one breadcrumb segment: a directory that navigates, the
// current page's name, or the leading ellipsis of a long path.
type filesCrumb struct {
	label    string
	dir      string
	root     bool
	current  bool
	ellipsis bool
}

// filesCrumbs names the current path from the target root down. Every
// directory segment carries the path it navigates to; the last segment is
// the page itself and does not navigate. Paths longer than four segments
// keep their tail and lead with an ellipsis.
func (a *App) filesCrumbs() []filesCrumb {
	target := a.files.req.target
	if target.root == "" {
		return nil
	}
	root := filepath.Clean(target.root)
	rel := filesRelativePath(root, a.filesCurrentPath())
	var parts []string
	if rel != "" && rel != "." {
		parts = strings.Split(filepath.ToSlash(rel), "/")
	}
	crumbs := make([]filesCrumb, 0, len(parts)+1)
	base := filepath.Base(root)
	if base != "." && base != "" && base != string(filepath.Separator) {
		crumbs = append(crumbs, filesCrumb{label: base, dir: root, root: true})
	}
	for i, part := range parts {
		crumbs = append(crumbs, filesCrumb{
			label: part,
			dir:   filepath.Join(root, filepath.Join(parts[:i+1]...)),
		})
	}
	if len(crumbs) == 0 {
		crumbs = append(crumbs, filesCrumb{label: base, dir: root})
	}
	crumbs[len(crumbs)-1].current = true
	if len(crumbs) > 4 {
		crumbs = append([]filesCrumb{{label: "…", ellipsis: true}}, crumbs[len(crumbs)-3:]...)
	}
	return crumbs
}

// filesBreadcrumb titles the page the design's one word, then names the
// current directory under it once the person has left the target root. The
// title itself goes back to the target root, and every step below it
// navigates to its directory, so a deep folder is one click from the top;
// hovering a segment washes it.
func (a *App) filesBreadcrumb(c *ui.Context) {
	t := c.Theme()
	full := a.filesCurrentPath()
	target := a.files.req.target
	root := filepath.Clean(target.root)
	rel := ""
	if target.root != "" {
		rel = filesRelativePath(root, full)
	}
	atRoot := target.root == "" || rel == "" || rel == "."
	crumbs := a.filesCrumbs()
	ui.Row(c).Grow(1).MinWidth(0).Gap(2).AlignItems(ui.Center).Clip().
		Tooltip(full).Label("files breadcrumb").Children(func() {
		titleText := func() {
			ui.Text(c, "文件").FontSize(textSize(textInterface, 0)).FontWeight(600).
				TextColor(t.Text).Shrink(0)
		}
		if atRoot {
			ui.Row(c).Padding(1, 3).Children(titleText).Tooltip(full)
		} else {
			b := ui.ButtonBase(c).Padding(1, 3).Radius(4).Label("files crumb " + root).
				Tooltip(root).Children(titleText)
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				a.beginFilesRequest(target, root, "")
			}
		}
		for _, crumb := range crumbs {
			if crumb.root {
				// The title names the target root; only the steps below it
				// are worth the header's room.
				continue
			}
			ui.Text(c, "/").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Shrink(0)
			if crumb.current {
				ui.Text(c, crumb.label).FontSize(textSize(textInterface, 0)).SingleLine().TextColor(t.Text).
					FontWeight(500).Shrink(0).Tooltip(full)
				continue
			}
			if crumb.ellipsis {
				ui.Text(c, crumb.label).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
					Shrink(0).Tooltip(full)
				continue
			}
			dir := crumb.dir
			b := ui.ButtonBase(c).Padding(1, 3).Radius(4).Label("files crumb " + dir).
				Tooltip(dir).Children(func() {
				ui.Text(c, crumb.label).FontSize(textSize(textInterface, 0)).SingleLine().
					TextColor(t.TextMuted).Shrink(0)
			})
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				a.beginFilesRequest(a.files.req.target, dir, "")
			}
		}
	})
}

// filesLineOffsets returns the byte range of a 1-based line in text whose
// lines end in \n, as the editor's selections count. A line past the end
// selects the end of the text.
func filesLineOffsets(text string, line int) (int, int) {
	start := 0
	for n := 1; n < line; n++ {
		i := strings.IndexByte(text[start:], '\n')
		if i < 0 {
			return len(text), len(text)
		}
		start += i + 1
	}
	end := strings.IndexByte(text[start:], '\n')
	if end < 0 {
		end = len(text) - start
	}
	return start, start + end
}

// filesLF normalizes line endings for comparisons and editor offsets.
func filesLF(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

// filesEditorText is the document as the buffer holds it, with the line
// ending the file had.
func filesEditorText(st *editor.State) string {
	text := st.Buffer.String()
	if st.Buffer.LineEnding() == "\r\n" {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return text
}

// filesEditorTheme is the restrained code palette of the artboard: purple
// keywords, blue types and calls, green strings, amber numbers, and gray
// comments on a near-white page. The dark appearance keeps the editor's
// default code colors over the raised surface.
func filesEditorTheme(t *ui.Theme) *editor.Theme {
	ct := editor.DefaultTheme(t)
	if t.Dark {
		ct.Background = t.Surface
		ct.LineNumber = t.TextMuted.Alpha(0.6)
		return ct
	}
	ct.Background = ui.Hex("#fefefd")
	ct.Text = ui.Hex("#3a3a3e")
	ct.LineNumber = ui.Hex("#b3b3b8")
	ct.ActiveLineNumber = t.Text
	ct.Cursor = t.Accent
	ct.Selection = t.Accent.Alpha(0.18)
	ct.InactiveSelection = t.Accent.Alpha(0.09)
	ct.MatchingBracket = t.Accent.Alpha(0.45)
	token := func(k editor.TokenKind, hex string) { ct.Tokens[k].Color = ui.Hex(hex) }
	// Only what the artboard tints is tinted: keywords, calls, strings,
	// numbers, and comments. Operands, operators and type names stay text
	// colored, so a file reads quietly rather than as a rainbow.
	token(editor.TokenKeyword, "#7b4bbd")
	token(editor.TokenOperator, "#3a3a3e")
	token(editor.TokenType, "#3a3a3e")
	token(editor.TokenFunction, "#3f5f9e")
	token(editor.TokenProperty, "#3a3a3e")
	token(editor.TokenConstant, "#3a3a3e")
	token(editor.TokenAttribute, "#3a3a3e")
	token(editor.TokenNumber, "#a86200")
	token(editor.TokenEscape, "#a86200")
	token(editor.TokenString, "#1a7f43")
	token(editor.TokenTag, "#1a7f43")
	token(editor.TokenComment, "#90909a")
	token(editor.TokenMeta, "#7b4bbd")
	return ct
}

// filesLanguage names the document's language for the status line.
func filesLanguage(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "Go"
	case ".js", ".mjs", ".cjs":
		return "JavaScript"
	case ".ts", ".tsx":
		return "TypeScript"
	case ".jsx":
		return "React"
	case ".py":
		return "Python"
	case ".rs":
		return "Rust"
	case ".md", ".markdown":
		return "Markdown"
	case ".json":
		return "JSON"
	case ".yaml", ".yml":
		return "YAML"
	case ".toml":
		return "TOML"
	case ".sh", ".bash", ".zsh":
		return "Shell"
	case ".html", ".htm":
		return "HTML"
	case ".css":
		return "CSS"
	case ".sql":
		return "SQL"
	case ".c", ".h":
		return "C"
	case ".cc", ".cpp", ".hpp":
		return "C++"
	case ".java":
		return "Java"
	case ".rb":
		return "Ruby"
	case ".swift":
		return "Swift"
	case ".kt", ".kts":
		return "Kotlin"
	case "":
		return "文本"
	}
	return strings.ToUpper(strings.TrimPrefix(filepath.Ext(path), "."))
}

// filesLineCount is how many lines a document has, counting a last line
// that does not end in a newline.
func filesLineCount(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// filesStatusBar is the editor's quiet footing: language, encoding, line
// ending, and how many lines the document has.
func filesStatusBar(c *ui.Context, path, text string) {
	t := c.Theme()
	ending := "LF"
	if strings.Contains(text, "\r\n") {
		ending = "CRLF"
	}
	ui.Row(c).Height(24).FillWidth().Padding(0, 12).Gap(10).AlignItems(ui.Center).
		BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Label("files status").Children(func() {
		for _, label := range []string{filesLanguage(path), "UTF-8", ending} {
			ui.Text(c, label).Font("monospace").FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).Shrink(0)
		}
		ui.Spacer(c)
		ui.Text(c, fmt.Sprintf("%d 行", filesLineCount(text))).Font("monospace").
			FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).Shrink(0)
	})
}
