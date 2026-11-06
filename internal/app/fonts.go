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

func (a *App) settingsFonts(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(10).Label("font settings").Children(func() {
		a.settingsFontRow(c, fontInterface, "界面字体", "interface font")
		a.settingsFontRow(c, fontBody, "正文字体", "body font")
		a.settingsFontRow(c, fontTerminal, "终端字体", "terminal font")
	})
}

func (a *App) settingsFontRow(c *ui.Context, target fontTarget, title, label string) {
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
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(12).Width(72).Shrink(0)
		if ui.Combobox(c, &choice, options).Label(label).Tooltip(title).
			FontSize(12).BorderWidth(0.5).MinWidth(0).Grow(1).Changed() {
			a.applySettingsFont(target, choice)
		}
		iconButton(c, iconRefresh, "reset "+label, "恢复系统默认", value == "", func() {
			a.applySettingsFont(target, "")
		})
	})
}
