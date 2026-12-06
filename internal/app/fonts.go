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
		a.applyTerminalFontSizes()
	}
}

// terminalFontState is what an emulator currently has. Both fields are
// compared, so a text-size change reapplies SetFont even when the family
// is unchanged.
type terminalFontState struct {
	family string
	size   float32
}

// SetFont redraws the existing emulator. Calling it only when the applied
// font actually differs also leaves terminal zoom alone during ordinary
// frames.
func (a *App) applyTerminalFont(screen terminalScreen, applied *terminalFontState) {
	if screen == nil {
		return
	}
	font := terminal.Font{Family: a.fontFamily(fontTerminal), Size: textSize(textTerminal, 0)}
	if *applied == (terminalFontState{family: font.Family, size: font.Size}) {
		return
	}
	if screen, ok := screen.(interface{ SetFont(terminal.Font) }); ok {
		screen.SetFont(font)
		*applied = terminalFontState{family: font.Family, size: font.Size}
	}
}

// applyTerminalFontSizes keeps every live emulator on the terminal size.
// applyTheme calls it each frame; the state comparison makes that a no-op
// until the setting changes.
func (a *App) applyTerminalFontSizes() {
	if item := a.terminals.selected; item != nil {
		a.applyTerminalFont(item.screen, &a.shell.font)
	}
	a.applyTerminalFont(a.terminal.screen, &a.terminal.font)
	a.applyTerminalFont(a.terminalWorkspace.second.screen, &a.terminalWorkspace.second.font)
}
