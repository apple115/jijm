package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// The default bot avatar: one tokenized robot derived from the theme at
// render time. The drawing is candidate A of the design record
// (build/bot-avatar-drafts/candidate-a.svg): a wide pebble body, two dot
// eyes, one warm antenna ball and one ink smile. The tokens are replaced
// from the live palette, so switching the appearance builds a second
// picture instead of keeping the colors the app started in.
const botAvatarDefaultSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">
  <!-- A: pebble body. Extra detail: a tiny smile. -->
  <path d="M12 8.2V5.9" fill="none" stroke="{{OUTLINE}}" stroke-width="1" stroke-linecap="round"/>
  <circle cx="12" cy="4.2" r="2" fill="{{WARM}}"/>
  <rect x="4" y="8.2" width="16" height="12.8" rx="5.6" fill="{{BODY}}" stroke="{{OUTLINE}}" stroke-width="1"/>
  <circle cx="9.2" cy="13.5" r="1.7" fill="{{INK}}"/>
  <circle cx="14.8" cy="13.5" r="1.7" fill="{{INK}}"/>
  <path d="M10.2 16.4Q12 17.8 13.8 16.4" fill="none" stroke="{{INK}}" stroke-width="1" stroke-linecap="round"/>
</svg>`

// The warm token is the design's one fixed hue, one step apart in the two
// appearances so the clay ball stays legible on graphite.
const (
	botAvatarWarmLight = "#C0785A"
	botAvatarWarmDark  = "#D08D6E"
)

// botAvatarPalette is the five colors the default avatar is built from,
// formatted as hex, so the cache key and the substitution agree.
type botAvatarPalette struct {
	body    string // the pebble's face
	panel   string // reserved for a variant that carries a screen
	ink     string // the eyes and the smile
	outline string // the capsule's one hairline
	warm    string // the antenna ball
}

// botAvatarHex writes a theme color the way the SVG takes it.
func botAvatarHex(c s.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

// botAvatarPaletteOf derives the five colors from the theme. The body sits
// on the raised surface, the outline is one step of the border mixed toward
// the muted ink, and the warm ball is the design's fixed clay.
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

// key is the cache key: all five colors, so a theme that differs in any of
// them gets its own decoded picture.
func (p botAvatarPalette) key() string {
	return p.body + "|" + p.panel + "|" + p.ink + "|" + p.outline + "|" + p.warm
}

// svg substitutes the palette into the embedded source. A token the drawing
// does not use is replaced too, so the source never keeps a placeholder.
func (p botAvatarPalette) svg() string {
	return strings.NewReplacer(
		"{{BODY}}", p.body,
		"{{PANEL}}", p.panel,
		"{{INK}}", p.ink,
		"{{OUTLINE}}", p.outline,
		"{{WARM}}", p.warm,
	).Replace(botAvatarDefaultSVG)
}

// defaultBotAvatar decodes the default robot for one theme and keeps it in
// a.botAvatarThemes, so a frame decodes once per palette. UI thread only.
func (a *App) defaultBotAvatar(t *ui.Theme) ui.ImageSource {
	p := botAvatarPaletteOf(t)
	key := p.key()
	if src, ok := a.botAvatarThemes[key]; ok {
		return src
	}
	src, err := ui.DecodeImage([]byte(p.svg()))
	if err != nil {
		// The embedded source is ours, so this is a build error rather than
		// a runtime one; drawing nil keeps the page alive and the caller
		// falls back to the glyph.
		return nil
	}
	if a.botAvatarThemes == nil {
		a.botAvatarThemes = make(map[string]ui.ImageSource)
	}
	a.botAvatarThemes[key] = src
	return src
}

// botAvatarSource resolves the picture one bot draws: its own file when it
// has a readable one, else its deterministic pixel robot. The bool reports
// whether the picture is the bot's own. UI thread only.
func (a *App) botAvatarSource(t *ui.Theme, projectID, botID string) (ui.ImageSource, bool) {
	if src, _ := a.customBotAvatar(projectID, botID); src != nil {
		return src, true
	}
	return a.pixelBotAvatarFor(t, botID), false
}
