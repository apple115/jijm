package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// The sidebar's default Bot avatar: the iOS 16×16 pixel robot the artboard
// draws, tokenized from the live palette. It is the Bot card's identity; a
// bot with its own avatar.png keeps that picture instead.
const botAvatarPixelSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 16 16" shape-rendering="crispEdges">
  <rect x="7" y="1" width="2" height="2" fill="{{ANTENNA}}"/>
  <rect x="7" y="3" width="2" height="1" fill="{{MUTED}}"/>
  <rect x="3" y="4" width="10" height="7" rx="1" fill="{{BODY}}"/>
  <rect x="4" y="5" width="8" height="5" fill="{{FACE}}"/>
  <rect x="5" y="6" width="2" height="3" fill="{{BODY}}"/>
  <rect x="9" y="6" width="2" height="3" fill="{{BODY}}"/>
  <rect x="2" y="7" width="1" height="2" fill="{{MUTED}}"/>
  <rect x="13" y="7" width="1" height="2" fill="{{MUTED}}"/>
  <rect x="5" y="12" width="6" height="3" fill="{{BODY}}"/>
  <rect x="6" y="13" width="4" height="1" fill="{{STRIPE}}"/>
</svg>`

// pixelBotPalette is the pixel robot's five colors, formatted as hex so the
// cache key and the substitution agree.
type pixelBotPalette struct {
	antenna string
	body    string
	face    string
	muted   string
	stripe  string
}

func pixelBotPaletteOf(t *ui.Theme) pixelBotPalette {
	return pixelBotPalette{
		antenna: botAvatarHex(t.Danger),
		body:    botAvatarHex(t.Text),
		face:    botAvatarHex(t.Surface),
		muted:   botAvatarHex(t.TextMuted),
		stripe:  botAvatarHex(t.SurfaceHover),
	}
}

func (p pixelBotPalette) key() string {
	return "pixel|" + p.antenna + "|" + p.body + "|" + p.face + "|" + p.muted + "|" + p.stripe
}

func (p pixelBotPalette) svg() string {
	return strings.NewReplacer(
		"{{ANTENNA}}", p.antenna,
		"{{BODY}}", p.body,
		"{{FACE}}", p.face,
		"{{MUTED}}", p.muted,
		"{{STRIPE}}", p.stripe,
	).Replace(botAvatarPixelSVG)
}

// pixelBotAvatar decodes the pixel robot once per palette. UI thread only.
func (a *App) pixelBotAvatar(t *ui.Theme) ui.ImageSource {
	p := pixelBotPaletteOf(t)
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

// sidebarBotAvatar is the card's picture: the bot's own avatar when it has
// one, else the pixel robot.
func (a *App) sidebarBotAvatar(t *ui.Theme, projectID, botID string) ui.ImageSource {
	if src, _ := a.customBotAvatar(projectID, botID); src != nil {
		return src
	}
	return a.pixelBotAvatar(t)
}
