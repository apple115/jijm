package app

import (
	"image/color"
	"testing"
)

func TestComposerSlashPaletteStaysAboveImageAttachments(t *testing.T) {
	a, chat, tt := composerFixture(t)
	img := previewChatImage(t, "attached.png", color.RGBA{R: 30, G: 80, B: 130, A: 255})
	a.draftImages, chat.images = []ChatImage{img}, []ChatImage{img}
	tt.Frame()
	tt.Type("/")
	composer, _ := tt.Find("composer")
	message, _ := tt.Find("message")
	palette, ok := tt.Find("slash palette")
	after, _ := tt.Find("message")
	if !ok || palette.Y+palette.H > composer.Y || message != after {
		t.Fatalf("slash palette covers or moves composer: palette=%+v composer=%+v before=%+v after=%+v", palette, composer, message, after)
	}
}
