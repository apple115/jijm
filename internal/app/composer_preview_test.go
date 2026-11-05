package app

import (
	"image/color"
	"image/png"
	"os"
	"testing"
)

func TestComposerPalettesStayAboveImageAttachments(t *testing.T) {
	a, chat, tt := composerFixture(t)
	img := previewChatImage(t, "attached.png", color.RGBA{R: 30, G: 80, B: 130, A: 255})
	a.draftImages, chat.images = []ChatImage{img}, []ChatImage{img}
	tt.Frame()
	tt.Type("/")
	composer, _ := tt.Find("composer")
	message, _ := tt.Find("message")
	palette, _ := tt.Find("slash palette")
	if palette.Y+palette.H > composer.Y {
		t.Fatalf("slash palette covers attachments: palette=%+v composer=%+v", palette, composer)
	}
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	palette, ok := tt.Find("model palette")
	after, _ := tt.Find("message")
	if !ok || palette.Y+palette.H > composer.Y || message != after {
		t.Fatalf("model menu covers or moves composer: palette=%+v composer=%+v before=%+v after=%+v", palette, composer, message, after)
	}
}

// TestRenderPreviewComposer uses the same public UI harness as the interaction
// tests and writes snapshots only when the preview is explicitly requested.
func TestRenderPreviewComposer(t *testing.T) {
	if os.Getenv("JIJM_RENDER") == "" {
		t.Skip("set JIJM_RENDER=1 to render")
	}
	a, chat, tt := composerFixture(t)
	img := previewChatImage(t, "attached.png", color.RGBA{R: 30, G: 80, B: 130, A: 255})
	a.draftImages, chat.images = []ChatImage{img}, []ChatImage{img}
	a.draft = "/"
	tt.Frame()
	for _, path := range []string{"/tmp/jijm-slash-palette.png", "/tmp/jijm-model-menu.png"} {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		err = png.Encode(f, tt.Image())
		closeErr := f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		if err := tt.Click("chat model"); err != nil {
			t.Fatal(err)
		}
	}
}
