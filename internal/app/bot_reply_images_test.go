package app

import (
	"encoding/json"
	"image"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/claude"
)

// writeNoisePNG writes a large incompressible picture, so a test can exceed
// the total attachment budget without relying on a fixed file.
func writeNoisePNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rnd := rand.New(rand.NewSource(int64(w*h) + 1))
	if _, err := rnd.Read(img.Pix); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBotReplyImageTextAttachesEveryValidPicture(t *testing.T) {
	dir := t.TempDir()
	first := writeTestPNG(t, dir, "first.png", 8, 6)
	second := writeTestPNG(t, dir, "second.png", 6, 8)

	text := botReplyImageText([]string{first, first, second})
	if strings.Contains(text, "未能附加") {
		t.Fatalf("valid pictures were rejected: %q", text)
	}
	for _, want := range []string{
		"![first.png](<" + first + ">)",
		"![second.png](<" + second + ">)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if got := strings.Count(text, "!["); got != 2 {
		t.Fatalf("duplicate path produced %d pictures: %q", got, text)
	}
}

func TestBotReplyImageTextNamesEveryRejectedPicture(t *testing.T) {
	dir := t.TempDir()
	good := writeTestPNG(t, dir, "good.png", 4, 3)
	missing := filepath.Join(dir, "missing.png")
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte("not a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.png")
	if err := os.WriteFile(big, make([]byte, maxImageBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}

	text := botReplyImageText([]string{good, "relative.png", missing, notes, big})
	for _, want := range []string{
		"![good.png](<" + good + ">)",
		"4 张图片未能附加",
		"images[1] relative.png: must be an absolute path",
		"images[2] " + missing + ": cannot be read",
		"images[3] " + notes + ": not a supported image",
		"images[4] " + big + ": larger than 5 MB",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
}

func TestBotReplyImageTextRefusesMoreThanEight(t *testing.T) {
	dir := t.TempDir()
	paths := make([]string, 0, botMaxImagePaths+1)
	for i := 0; i <= botMaxImagePaths; i++ {
		paths = append(paths, writeTestPNG(t, dir, "p"+string(rune('a'+i))+".png", 1, 1))
	}
	text := botReplyImageText(paths)
	if strings.Contains(text, "![") {
		t.Fatalf("over-cap pictures were attached: %q", text)
	}
	if !strings.Contains(text, "at most 8") {
		t.Fatalf("no cap note: %q", text)
	}
}

func TestBotReplyImageTextEnforcesTheTotalBudget(t *testing.T) {
	dir := t.TempDir()
	first := writeNoisePNG(t, dir, "noise1.png", 1000, 1000)
	second := writeNoisePNG(t, dir, "noise2.png", 1000, 1000)
	third := writeNoisePNG(t, dir, "noise3.png", 1000, 1000)

	text := botReplyImageText([]string{first, second, third})
	for _, want := range []string{
		"![noise1.png](<" + first + ">)",
		"![noise2.png](<" + second + ">)",
		"1 张图片未能附加",
		"images[2] " + third + ": over the 10 MB total limit",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
}

func TestBotReplyImageTextForMessageIgnoresFramesWithoutPictures(t *testing.T) {
	if got := botReplyImageTextForMessage(claude.Message{Type: "turn_end"}); got != "" {
		t.Fatalf("plain frame carried picture text: %q", got)
	}
	if got := botReplyImageTextForMessage(claude.Message{Type: "event", Event: json.RawMessage(`{"type":"assistant"}`)}); got != "" {
		t.Fatalf("picture-less event carried text: %q", got)
	}
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 8, 6)
	got := botReplyImageTextForMessage(claude.Message{Type: "event", Event: claude.SynthesizeAssistantEvent("x", "sonnet", []string{path})})
	if !strings.Contains(got, "![shot.png](<"+path+">)") {
		t.Fatalf("picture text missing: %q", got)
	}
}
