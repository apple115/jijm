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
	"time"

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

func applyReplyEvent(a *App, c *chatState, raw json.RawMessage) {
	a.applySDKForImages(c, raw, botReplyImageTextForMessage(claude.Message{Type: "event", Event: raw}))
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

func TestBotReplyImagesJoinTheAssistantRow(t *testing.T) {
	a := New("")
	c := a.active()
	if c == nil {
		t.Fatal("no active chat")
	}
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 8, 6)

	applyReplyEvent(a, c, claude.SynthesizeAssistantEvent("图在下面", "sonnet", []string{path}))
	if len(c.items) != 1 || c.items[0].Kind != ChatAssistant {
		t.Fatalf("rows = %+v", c.items)
	}
	if text := c.items[0].Text; !strings.HasPrefix(text, "图在下面") ||
		!strings.Contains(text, "![shot.png](<"+path+">)") {
		t.Fatalf("reply row = %q", text)
	}

	missing := filepath.Join(dir, "gone.png")
	b := New("")
	cb := b.active()
	applyReplyEvent(b, cb, claude.SynthesizeAssistantEvent("文字还在", "sonnet", []string{missing}))
	if len(cb.items) != 1 {
		t.Fatalf("rows = %+v", cb.items)
	}
	text := cb.items[0].Text
	if !strings.HasPrefix(text, "文字还在") || strings.Contains(text, "![") {
		t.Fatalf("the reply text was harmed: %q", text)
	}
	for _, want := range []string{"1 张图片未能附加", "images[0] " + missing + ": cannot be read"} {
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

func TestReplyImagesJoinTheRowThroughTheReader(t *testing.T) {
	a := New("")
	c := a.active()
	c.generation = 7
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 8, 6)
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	s := &capabilitySession{messages: make(chan claude.Message, 1)}
	s.messages <- claude.Message{Type: "event", Event: claude.SynthesizeAssistantEvent("图在下面", "sonnet", []string{path})}
	go a.readChatOrchestrator(c, s, 7)
	waitCallback(t, posted)
	if len(c.items) != 1 || !strings.Contains(c.items[0].Text, "![shot.png](<"+path+">)") {
		t.Fatalf("reader row = %+v", c.items)
	}
	close(s.messages)
	waitCallback(t, posted)
}

func TestBotPageRendersAReplyPicture(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "reply.png", 160, 100)
	applyReplyEvent(a, bot, claude.SynthesizeAssistantEvent("截图在这里。", "sonnet", []string{path}))
	a.loadActiveMirror(bot)

	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	deadline := time.Now().Add(10 * time.Second)
	for {
		tt.Frame()
		if _, ok := tt.Find("image " + path); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the reply picture never rendered: %q", tt.Texts())
		}
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Millisecond):
		}
	}
	if !tt.HasText("截图在这里。") {
		t.Fatalf("the reply text is missing: %q", tt.Texts())
	}
	if os.Getenv(shotEnv) == "1" {
		tt.SetScale(shotScale)
		tt.Frame()
		saveShot(t, filepath.Join(shotArtifactDir(t), "bot-reply-image.png"), tt)
	}
}

func TestBotPageKeepsTheReplyWhenAPictureIsMissing(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	missing := filepath.Join(t.TempDir(), "gone.png")
	applyReplyEvent(a, bot, claude.SynthesizeAssistantEvent("图片没找到，但文字要在。", "sonnet", []string{missing}))
	a.loadActiveMirror(bot)
	tt.Frame()
	if !tt.HasText("图片没找到，但文字要在。") {
		t.Fatalf("the reply text vanished: %q", tt.Texts())
	}
	if !tt.HasText("1 张图片未能附加") {
		t.Fatalf("the degradation note is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("image " + missing); ok {
		t.Fatal("a missing picture drew a thumbnail")
	}
	if os.Getenv(shotEnv) == "1" {
		tt.SetScale(shotScale)
		tt.Frame()
		saveShot(t, filepath.Join(shotArtifactDir(t), "bot-reply-image-missing.png"), tt)
	}
}
