package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const botAvatarVariantCount = 100

// botAvatarVariant maps a bot identifier to one of 100 deterministic
// pixel-robot styles (10 head silhouettes × 10 eye expressions), matching the
// iOS BotAvatarVariant FNV-1a 64-bit hash so a bot keeps the same look across
// Mac and iOS.
func botAvatarVariant(botID string) int {
	key := normalizeChatRef(botID)
	if key == "" {
		return 0
	}
	var h uint64 = 0xcbf29ce484222325
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= 0x100000001b3
	}
	return int(h % botAvatarVariantCount)
}

// pixelBotPalette is the pixel robot's five colors, formatted as hex so the
// cache key and the SVG builder agree.
type pixelBotPalette struct {
	signal string
	body   string
	face   string
	muted  string
	stripe string
}

func pixelBotPaletteOf(t *ui.Theme) pixelBotPalette {
	return pixelBotPalette{
		signal: botAvatarHex(jui.UnreadDotColor(t)),
		body:   botAvatarHex(t.Text),
		face:   botAvatarHex(t.Surface),
		muted:  botAvatarHex(t.TextMuted),
		stripe: botAvatarHex(t.Border.Mix(t.TextMuted, 0.35)),
	}
}

func (p pixelBotPalette) key(variant int) string {
	return fmt.Sprintf("pixel|%d|%s|%s|%s|%s|%s",
		variant, p.signal, p.body, p.face, p.muted, p.stripe)
}

func (p pixelBotPalette) svg(variant int) string {
	if variant < 0 || variant >= botAvatarVariantCount {
		variant = 0
	}
	head := variant / 10
	eye := variant % 10
	badge := (head + eye) % 5

	headWidth := 10
	switch head {
	case 2: // 长脸
		headWidth = 8
	case 3: // 宽屏
		headWidth = 12
	}
	headY := 3
	baseX := (16 - headWidth) / 2

	var b strings.Builder
	b.Grow(1200)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="-2 -2 20 20" shape-rendering="crispEdges">`)
	rect := func(x, y, w, h int, fill string) {
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"/>`, x, y, w, h, fill)
	}
	seg := func(x, y, w, h int) { rect(x, y, w, h, p.body) }

	// Head silhouette + inner face (y=4..9 so the center pixel is always face).
	if head == 1 || head == 7 {
		seg(baseX, headY+1, headWidth, 6)
		seg(baseX+1, headY, headWidth-2, 8)
	} else {
		seg(baseX, headY, headWidth, 8)
	}
	rect(baseX+1, headY+1, headWidth-2, 6, p.face)

	// Body & chest badge.
	bodyY := 12
	if head != 0 {
		bodyY = 11
	}
	seg(5, bodyY, 6, 3)
	switch badge {
	case 0:
		rect(6, bodyY+1, 4, 1, p.signal)
	case 1:
		rect(7, bodyY+1, 2, 1, p.signal)
	case 2:
		rect(6, bodyY+1, 1, 1, p.signal)
		rect(9, bodyY+1, 1, 1, p.stripe)
	case 3:
		rect(6, bodyY+1, 4, 1, p.stripe)
		rect(7, bodyY+1, 2, 1, p.face)
	default:
		rect(6, bodyY+1, 4, 1, p.stripe)
	}

	// Ears / side modules.
	if head != 3 && head != 8 {
		earH, earY := 2, headY+3
		if head == 7 {
			earH, earY = 3, headY+2
		}
		rect(baseX-1, earY, 1, earH, p.muted)
		rect(baseX+headWidth, earY, 1, earH, p.muted)
	}

	// Top accessory / antennas.
	antennaY := headY - 3
	switch head {
	case 0, 1: // 方头 / 圆角
		rect(7, headY-1, 2, 1, p.muted)
		rect(7, antennaY, 2, 2, p.signal)
	case 2: // 长脸
		rect(10, headY-1, 1, 1, p.muted)
		rect(10, antennaY, 2, 2, p.signal)
	case 3: // 宽屏
		rect(6, headY-1, 4, 1, p.muted)
		rect(7, headY-2, 2, 1, p.signal)
	case 4: // 猫耳
		seg(baseX+1, headY-2, 2, 2)
		seg(baseX+headWidth-3, headY-2, 2, 2)
		rect(baseX+1, headY-1, 1, 1, p.signal)
		rect(baseX+headWidth-2, headY-1, 1, 1, p.signal)
	case 5: // 兔耳
		seg(baseX+1, headY-3, 2, 3)
		seg(baseX+headWidth-3, headY-3, 2, 3)
		rect(baseX+2, headY-2, 1, 1, p.signal)
	case 6: // 双天线
		rect(5, headY-2, 1, 2, p.muted)
		rect(10, headY-2, 1, 2, p.muted)
		rect(4, headY-3, 2, 1, p.signal)
		rect(10, antennaY, 2, 1, p.signal)
	case 7: // 耳机
		rect(5, headY-2, 6, 1, p.muted)
		rect(4, headY-1, 1, 1, p.muted)
		rect(11, headY-1, 1, 1, p.muted)
		rect(7, headY-2, 2, 1, p.signal)
	case 8: // 工帽
		rect(5, headY-2, 6, 2, p.muted)
		rect(4, headY-1, 8, 1, p.signal)
	default: // 王冠
		rect(5, headY-2, 1, 2, p.signal)
		rect(7, headY-3, 2, 3, p.signal)
		rect(10, headY-2, 1, 2, p.signal)
		rect(5, headY-1, 6, 1, p.muted)
	}

	// Eyes / visor (y=4..6 so y=7..9 at the center stays face).
	eyeY := headY + 1
	switch eye {
	case 0: // 经典
		seg(5, eyeY, 2, 2)
		seg(9, eyeY, 2, 2)
	case 1: // 亮眼
		seg(5, eyeY, 2, 3)
		seg(9, eyeY, 2, 3)
		rect(5, eyeY, 1, 1, p.face)
		rect(9, eyeY, 1, 1, p.face)
	case 2: // 独眼
		seg(6, eyeY, 4, 3)
		rect(7, eyeY+1, 2, 1, p.signal)
	case 3: // 护目镜
		seg(4, eyeY, 8, 3)
		rect(5, eyeY+1, 2, 1, p.face)
		rect(9, eyeY+1, 2, 1, p.face)
		rect(7, eyeY+1, 2, 1, p.muted)
	case 4: // 墨镜
		seg(4, eyeY, 8, 2)
		seg(5, eyeY+2, 2, 1)
		seg(9, eyeY+2, 2, 1)
		rect(5, eyeY, 1, 1, p.face)
	case 5: // 微笑
		seg(5, eyeY+1, 2, 1)
		seg(6, eyeY, 1, 1)
		seg(9, eyeY+1, 2, 1)
		seg(9, eyeY, 1, 1)
	case 6: // 爱心
		rect(5, eyeY, 2, 2, p.signal)
		rect(9, eyeY, 2, 2, p.signal)
		rect(5, eyeY+2, 1, 1, p.signal)
		rect(10, eyeY+2, 1, 1, p.signal)
	case 7: // 准星
		seg(5, eyeY+1, 2, 1)
		seg(9, eyeY+1, 2, 1)
		rect(5, eyeY, 1, 3, p.signal)
		rect(10, eyeY, 1, 3, p.signal)
	case 8: // 扫描
		rect(4, eyeY+1, 8, 1, p.muted)
		rect(7, eyeY+1, 2, 1, p.signal)
	default: // 呆萌
		seg(5, eyeY, 1, 2)
		seg(9, eyeY+1, 2, 1)
	}

	// Signature waving arm on variant 0.
	if variant == 0 {
		seg(12, 11, 2, 2)
		seg(13, 9, 2, 2)
	}

	b.WriteString(`</svg>`)
	return b.String()
}

// pixelBotAvatar decodes the default (variant 0) pixel robot once per palette.
// UI thread only.
func (a *App) pixelBotAvatar(t *ui.Theme) ui.ImageSource {
	return a.pixelBotAvatarFor(t, "")
}

// pixelBotAvatarFor decodes one bot's deterministic pixel robot once per
// (variant, palette). UI thread only.
func (a *App) pixelBotAvatarFor(t *ui.Theme, botID string) ui.ImageSource {
	variant := botAvatarVariant(botID)
	p := pixelBotPaletteOf(t)
	key := p.key(variant)
	if src, ok := a.botAvatarThemes[key]; ok {
		return src
	}
	src, err := ui.DecodeImage([]byte(p.svg(variant)))
	if err != nil {
		return nil
	}
	if a.botAvatarThemes == nil {
		a.botAvatarThemes = make(map[string]ui.ImageSource)
	}
	a.botAvatarThemes[key] = src
	return src
}
