package app

import (
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Empty preferences follow the system independently of the other two fonts.
type fontPreferences struct {
	Interface string `json:"interface,omitempty"`
	Body      string `json:"body,omitempty"`
	Terminal  string `json:"terminal,omitempty"`
}

type fontTarget uint8

const (
	fontInterface fontTarget = iota
	fontBody
	fontTerminal
	fontDefaultLabel = "系统默认"
)

func (f *fontPreferences) value(target fontTarget) *string {
	switch target {
	case fontInterface:
		return &f.Interface
	case fontBody:
		return &f.Body
	default:
		return &f.Terminal
	}
}

type fontCatalog struct {
	families  map[string]ui.FontFamily
	all, mono []string
}

// mygo asks the native text engine and caches installed fonts until restart.
// Keep the option slices too, so rendering never rebuilds the whole catalog.
var availableFonts = sync.OnceValue(func() fontCatalog {
	fonts := fontCatalog{
		families: make(map[string]ui.FontFamily),
		all:      []string{fontDefaultLabel},
		mono:     []string{fontDefaultLabel},
	}
	for _, family := range ui.FontFamilies() {
		fonts.families[family.Name] = family
		fonts.all = append(fonts.all, family.Name)
		if family.Monospaced {
			fonts.mono = append(fonts.mono, family.Name)
		}
	}
	return fonts
})

func resolvedFont(name string, target fontTarget) string {
	if name == "" || name == fontDefaultLabel {
		return ""
	}
	family, ok := availableFonts().families[name]
	if !ok || (target == fontTerminal && !family.Monospaced) {
		return ""
	}
	return family.Name
}

func (a *App) fontFamily(target fontTarget) string {
	if family := resolvedFont(*a.cfg.Fonts.value(target), target); family != "" {
		return family
	}
	if target == fontTerminal {
		return "monospace"
	}
	return "system-ui"
}

func (a *App) applySettingsFont(target fontTarget, choice string) {
	family := resolvedFont(choice, target)
	value := a.cfg.Fonts.value(target)
	if *value == family {
		return
	}
	*value = family
	queueSettings(func(s *settingsState) { *s.Fonts.value(target) = family })
	if target == fontTerminal {
		a.applyTerminalFont(a.shell.screen, &a.shell.fontFamily)
		a.applyTerminalFont(a.terminal.screen, &a.terminal.fontFamily)
		a.applyTerminalFont(a.terminalWorkspace.second.screen, &a.terminalWorkspace.second.fontFamily)
	}
}

// SetFont redraws the existing emulator. Calling it only for a new screen or
// family also leaves terminal zoom alone during ordinary frames.
func (a *App) applyTerminalFont(screen terminalScreen, applied *string) {
	if screen == nil {
		return
	}
	family := a.fontFamily(fontTerminal)
	if *applied == family {
		return
	}
	if screen, ok := screen.(interface{ SetFont(terminal.Font) }); ok {
		screen.SetFont(terminal.Font{Family: family, Size: 13})
		*applied = family
	}
}

func (a *App) settingsFonts(c *ui.Context, height float32) {
	// Samples need their own room. A short window keeps the selectors
	// above the fold and drops the previews rather than the controls.
	preview := height >= 500
	ui.Column(c).FillWidth().Gap(10).Label("font settings").Children(func() {
		a.settingsFontRow(c, fontInterface, "界面字体", "interface font", preview)
		a.settingsFontRow(c, fontBody, "正文字体", "body font", preview)
		a.settingsFontRow(c, fontTerminal, "终端字体", "terminal font", preview)
	})
}

func (a *App) settingsFontRow(c *ui.Context, target fontTarget, title, label string, preview bool) {
	t := c.Theme()
	fonts := availableFonts()
	options := fonts.all
	if target == fontTerminal {
		options = fonts.mono
	}
	value := *a.cfg.Fonts.value(target)
	choice := resolvedFont(value, target)
	if choice == "" {
		choice = fontDefaultLabel
	}
	ui.Column(c).FillWidth().Gap(4).Label(label + " row").Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(12).Width(72).Shrink(0)
			if ui.Combobox(c, &choice, options).Label(label).Tooltip(title).
				FontSize(12).BorderWidth(0.5).MinWidth(0).Grow(1).Changed() {
				a.applySettingsFont(target, choice)
			}
			settingsIconButton(c, iconRefresh, "reset "+label, "恢复系统默认", value == "", func() {
				a.applySettingsFont(target, "")
			})
		})
		// Choosing a font by name asks people to imagine it. The sample
		// shows the decision already made, in the font it applies to.
		if preview {
			// The inset matches the label column, so the box starts at the
			// select's left edge and still ends at the panel's content edge.
			ui.Column(c).FillWidth().Padding(0, 0, 0, 82).Children(func() {
				ui.Row(c).FillWidth().Height(34).Gap(8).AlignItems(ui.Center).
					Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Radius(6).Children(func() {
					ui.Text(c, fontSample(target)).FontSize(12).Font(a.fontFamily(target)).
						TextColor(t.Text).SingleLine().MinWidth(0).Grow(1).
						Padding(0, 10)
					ui.Text(c, "预览").FontSize(10).Font("monospace").TextColor(t.TextMuted).
						Shrink(0).Padding(0, 10, 0, 0)
				})
			})
		}
	})
}

func fontSample(target fontTarget) string {
	switch target {
	case fontInterface:
		return "Aa 0123 · 界面"
	case fontBody:
		return "正文预览：让聊天成为主角"
	default:
		return "$ hc server start · ok jijm/internal/app 1.42s"
	}
}
