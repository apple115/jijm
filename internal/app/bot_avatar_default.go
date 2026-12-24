package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const botAvatarDefaultSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">
  <!-- A: pebble body. Extra detail: a tiny smile. -->
  <path d="M12 8.2V5.9" fill="none" stroke="{{OUTLINE}}" stroke-width="1" stroke-linecap="round"/>
  <circle cx="12" cy="4.2" r="2" fill="{{WARM}}"/>
  <rect x="4" y="8.2" width="16" height="12.8" rx="5.6" fill="{{BODY}}" stroke="{{OUTLINE}}" stroke-width="1"/>
  <circle cx="9.2" cy="13.5" r="1.7" fill="{{INK}}"/>
  <circle cx="14.8" cy="13.5" r="1.7" fill="{{INK}}"/>
  <path d="M10.2 16.4Q12 17.8 13.8 16.4" fill="none" stroke="{{INK}}" stroke-width="1" stroke-linecap="round"/>
</svg>`

const (
	botAvatarWarmLight = "#C0785A"
	botAvatarWarmDark  = "#D08D6E"
)

type botAvatarPalette struct {
	body    string
	panel   string
	ink     string
	outline string
	warm    string
}

func botAvatarHex(c s.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

func botAvatarPaletteOf(t *ui.Theme) botAvatarPalette {
	warm := botAvatarWarmLight
	if t.Dark {
		warm = botAvatarWarmDark
	}
	return botAvatarPalette{
		body:    botAvatarHex(jui.RaisedSurface(t)),
		panel:   botAvatarHex(t.Surface),
		ink:     botAvatarHex(t.Text),
		outline: botAvatarHex(t.Border.Mix(t.TextMuted, 0.45)),
		warm:    warm,
	}
}

func (p botAvatarPalette) key() string {
	return p.body + "|" + p.panel + "|" + p.ink + "|" + p.outline + "|" + p.warm
}

func (p botAvatarPalette) svg() string {
	return strings.NewReplacer(
		"{{BODY}}", p.body,
		"{{PANEL}}", p.panel,
		"{{INK}}", p.ink,
		"{{OUTLINE}}", p.outline,
		"{{WARM}}", p.warm,
	).Replace(botAvatarDefaultSVG)
}

func (a *App) defaultBotAvatar(t *ui.Theme) ui.ImageSource {
	p := botAvatarPaletteOf(t)
	key := p.key()
	if src, ok := a.botAvatarThemes[key]; ok {
		return src
	}
	src, err := ui.DecodeImage([]byte(p.svg()))
	if err != nil {

		return nil
	}
	if a.botAvatarThemes == nil {
		a.botAvatarThemes = make(map[string]ui.ImageSource)
	}
	a.botAvatarThemes[key] = src
	return src
}

func (a *App) botAvatarSource(t *ui.Theme, projectID, botID string) (ui.ImageSource, bool) {
	if src, _ := a.customBotAvatar(projectID, botID); src != nil {
		return src, true
	}
	return a.pixelBotAvatarFor(t, botID), false
}
