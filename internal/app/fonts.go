package app

import (
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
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
	fontDefaultLabel = "System default"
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
	a.publishUI()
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

func (a *App) settingsFonts() {
	ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Label("font settings").Children(func() {
		a.settingsFontRow(fontInterface, "Interface font", "interface font")
		a.settingsFontRow(fontBody, "Body font", "body font")
		a.settingsFontRow(fontTerminal, "Terminal font", "terminal font")
	})
}

func (a *App) settingsFontRow(target fontTarget, title, label string) {
	fonts := availableFonts()
	options := fonts.all
	if target == fontTerminal {
		options = fonts.mono
	}
	family := sel(a, func() string { return a.fontFamily(target) })
	resetDisabled := sel(a, func() bool { return *a.cfg.Fonts.value(target) == "" })
	// The row is named apart from the control: with the sample under the
	// field the row is taller than the picker, so a lookup by the control's
	// name must not land on the row's middle, which is the sample.
	a.settingsFormRow(label+" row", title, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			choice := resolvedFont(*a.cfg.Fonts.value(target), target)
			if choice == "" {
				choice = fontDefaultLabel
			}
			choiceSig := a.bindString(&choice)
			cb := ui.Combobox(choiceSig, options).Label(label).Tooltip(title).
				Style(style.FontSize(textSize(textInterface, 1)), style.TextColor(func() style.Color {
					if choiceSig.Get() == fontDefaultLabel {
						return style.Palette.TextMuted
					}
					return style.Palette.Text
				}), style.BorderWidth(0.5), style.Background(style.Palette.
					Background), style.MinWidth(0), style.Grow(1), style.Height(30))
			cb.OnChange(func() {
				chosen := choiceSig.Peek()
				if chosen != fontDefaultLabel && resolvedFont(chosen, target) == "" {
					return
				}
				a.applySettingsFont(target, chosen)
				normalized := resolvedFont(*a.cfg.Fonts.value(target), target)
				if normalized == "" {
					normalized = fontDefaultLabel
				}
				choiceSig.Set(normalized)
			})
			reset := settingsIconButton(iconRefresh, "reset "+label, "Reset to system default", false, func() {
				a.applySettingsFont(target, "")
			})
			reset.Disabled(func() bool { return resetDisabled.Get() })
		})
		// Choosing a font by name asks people to imagine it. The sample
		// shows the decision already made, in the font it applies to, in
		// the design's quiet field in the control column.
		category := textInterface
		if target == fontBody {
			category = textBody
		} else if target == fontTerminal {
			category = textTerminal
		}
		ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Padding(0, 10), style.Gap(8), style.Align(style.Center), style.Radius(6), style.Background(style.Palette.
			Background), style.BorderWidth(0.5), style.BorderColor(style.Palette.
			Border)).Children(func() {
			ui.Text(fontSample(target)).Style(style.FontSize(textSize(category, 0)), style.Font(family), style.TextColor(style.Palette.
				Text), style.SingleLine(true), style.MinWidth(0), style.Grow(1))
			ui.Text("Preview").Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		})
	})
}

func fontSample(target fontTarget) string {
	switch target {
	case fontInterface:
		return "Aa 0123 · Interface"
	case fontBody:
		return "Body preview: let the conversation lead"
	default:
		return "$ hc server start · ok"
	}
}
