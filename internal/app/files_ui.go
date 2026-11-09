package app

import (
	"fmt"
	"path/filepath"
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
	soft := *t
	soft.Accent = t.Accent.Alpha(0.11)
	soft.AccentText = t.Text
	return &soft
}

// filesRow draws one row of a directory listing: a folder or file glyph and
// the entry's name. A chosen row is washed in the accent, drawn with the
// accent's bar at its edge, and names the entry in the accent.
func filesRow(c *ui.Context, row filesListRow, selected bool, t *ui.Theme) {
	ic := iconFile
	iconColor := t.TextMuted
	nameColor := t.Text
	weight := 0
	mono := false
	switch {
	case row.up:
		ic, nameColor, mono = iconFolder, t.TextMuted, true
	case row.dir:
		ic = iconFolder
	}
	if selected {
		iconColor, nameColor, weight = t.Accent, t.Accent, 500
	}
	ui.Row(c).FillWidth().Height(32).AlignItems(ui.Center).Label("path entry " + row.name).Children(func() {
		if selected {
			ui.Box(c).Width(2).FillHeight().Background(t.Accent).Shrink(0)
		}
		ui.Row(c).Grow(1).FillHeight().Padding(0, 8).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, ic).FontSize(13).TextColor(iconColor).Shrink(0)
			name := ui.Text(c, row.name).FontSize(13).SingleLine().TextColor(nameColor).
				Grow(1).MinWidth(0)
			if mono {
				name.Font("monospace").FontSize(12)
			}
			if weight != 0 {
				name.FontWeight(weight)
			}
		})
	})
}

// filesDirLabel names a directory in the navigation head: its path under the
// target root, or the root's own name at the top.
func filesDirLabel(root, dir string) string {
	rel := filesRelativePath(root, dir)
	if rel == "" || rel == "." {
		base := filepath.Base(filepath.Clean(root))
		if base == "." || base == string(filepath.Separator) {
			return root
		}
		return base
	}
	return rel
}

// filesNavHead titles the directory listing with where it is and how many
// entries it holds.
func filesNavHead(c *ui.Context, root, dir string, count int) {
	t := c.Theme()
	ui.Row(c).Height(24).FillWidth().Padding(0, 8).Gap(6).AlignItems(ui.Center).
		Label("files directory head").Children(func() {
		ui.Text(c, filesDirLabel(root, dir)).FontSize(11).FontWeight(600).
			TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0).Tooltip(dir)
		ui.Text(c, fmt.Sprintf("%d", count)).Font("monospace").FontSize(11).
			TextColor(t.TextMuted).Shrink(0)
	})
}

// filesBreadcrumb draws the current path as quiet segments, the last one
// darker: jijm / internal / app / ui_style.go. Paths longer than four
// segments keep their tail and lead with an ellipsis.
func filesBreadcrumb(c *ui.Context, root, rel, full string) {
	t := c.Theme()
	base := filepath.Base(filepath.Clean(root))
	if rel == "" || rel == "." {
		rel = base
	} else if base != "." && base != "" && base != string(filepath.Separator) {
		rel = base + "/" + rel
	}
	segments := strings.Split(filepath.ToSlash(rel), "/")
	if len(segments) > 4 {
		segments = append([]string{"…"}, segments[len(segments)-3:]...)
	}
	ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Clip().
		Tooltip(full).Label("files breadcrumb").Children(func() {
		for i, seg := range segments {
			if i > 0 {
				ui.Text(c, "/").FontSize(11).TextColor(t.TextMuted).Shrink(0)
			}
			text := ui.Text(c, seg).FontSize(12).SingleLine().Shrink(0)
			if i == len(segments)-1 {
				text.TextColor(t.Text).FontWeight(500)
			} else {
				text.TextColor(t.TextMuted)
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
			ui.Text(c, label).Font("monospace").FontSize(11).TextColor(t.TextMuted).Shrink(0)
		}
		ui.Spacer(c)
		ui.Text(c, fmt.Sprintf("%d 行", filesLineCount(text))).Font("monospace").
			FontSize(11).TextColor(t.TextMuted).Shrink(0)
	})
}
