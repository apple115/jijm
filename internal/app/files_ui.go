package app

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	jui "jijm/internal/ui"
)

// filesIconButton is the inspector's quiet glyph control: a 26px square,
// smaller than the window's main controls, so a header row stays calm.
func filesIconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	return filesIconButtonReason(ic, label, tip, "", disabled, fn)
}

// filesIconButtonReason is filesIconButton with the reason the control is
// unavailable now. A disabled button hides its own tooltip, so the tip
// lives on an enabled wrapper around it and the reason joins it while the
// button is dimmed.
func filesIconButtonReason(ic *ui.SVG, label, tip, reason string, disabled bool, fn func()) ui.Element {
	shown := tip
	if disabled && reason != "" {
		shown = tip + "：" + reason
	}
	var row ui.Element
	row = ui.Row().Style(s.Align(s.Center), s.NoShrink(true)).Tooltip(shown).Children(func() {
		hovered := ui.NewSignal(false)
		b := ui.ButtonBase().Style(s.Width(26), s.Height(26), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).Label(label)
		b.OnHover(func(in bool) { hovered.Set(in) })
		b.Children(func() {
			jui.HoverIcon(ic, 13, hovered)
		})
		if disabled {
			b.Disabled(true).Style(ui.LiveOpacity(0.35))
		}
		b.OnClick(func() {
			if !disabled {
				fn()
			}
		})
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
func filesRow(row filesListRow, selected func() bool, t *ui.Theme) {
	if row.caption {
		// The caption is a section head: it stays put while the files below
		// scroll under it, so it paints the panel's own surface.
		ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Padding(0, jui.Space12), s.Background(jui.InspectorSurface(t))).Label("files section caption").
			Children(func() {
				ui.Text(row.name).Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(600), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
			})
		return
	}
	ic := jui.IconFile
	iconColor := t.TextMuted.Mix(t.Background, 0.7)
	glyphSize := float32(11)
	height := float32(24)
	switch {
	case row.up:
		ic, glyphSize, height = jui.IconArrowLeft, 11, 26
	case row.dir:
		ic, glyphSize, height = jui.IconChevronRight, 11, 26
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(height), s.Align(s.Center)).Label("path entry " + row.name).Children(func() {
		ui.Row().Style(s.Grow(1), s.Height(s.Fill), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(ic).Style(s.FontSize(glyphSize), s.TextColor(iconColor), s.NoShrink(true))
			ui.Text(row.name).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true), s.TextColor(func() s.Color {
				if selected() {
					return t.Text
				}
				return t.TextMuted
			}), s.Grow(1), s.MinWidth(0))
			if !row.dir && !row.up {
				ui.Text(filesSizeLabel(row.size)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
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
	ct.Background = s.Hex("#FFFFFF")
	ct.Text = s.Hex("#3a3a3e")
	ct.LineNumber = s.Hex("#b3b3b8")
	ct.ActiveLineNumber = t.Text
	ct.Cursor = t.Accent
	ct.Selection = t.Accent.Alpha(0.18)
	ct.InactiveSelection = t.Accent.Alpha(0.09)
	ct.MatchingBracket = t.Accent.Alpha(0.45)
	token := func(k editor.TokenKind, hex string) { ct.Tokens[k].Color = s.Hex(hex) }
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
func (a *App) filesStatusBar(path, text func() string) {
	language := sel(a, func() string { return filesLanguage(path()) })
	ending := sel(a, func() string {
		if strings.Contains(text(), "\r\n") {
			return "CRLF"
		}
		return "LF"
	})
	lines := sel(a, func() int { return filesLineCount(text()) })
	ui.Row().Style(s.Height(24), s.Width(s.Fill), s.Padding(0, jui.Space12), s.Gap(jui.Space12), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0.5, 0, 0, 0)).Label("files status").Children(func() {
		ui.Text(language).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text("UTF-8").Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(ending).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Spacer()
		ui.Textf("%d 行", lines).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
			TextMuted), s.NoShrink(true))
	})
}
