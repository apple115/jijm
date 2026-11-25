package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// botAvatarTestPNG encodes a picture the avatar store can read.
func botAvatarTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// botAvatarTestSolid is a small solid-colour picture, distinct bytes per
// colour, so a cached decode is not confused with a new one.
func botAvatarTestSolid(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, c)
		}
	}
	return botAvatarTestPNG(t, img)
}

// botAvatarTestHalves is a red|blue picture: a centered crop must keep the
// left pixels red and the right pixels blue.
func botAvatarTestHalves(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			if x < 200 {
				img.Set(x, y, red)
			} else {
				img.Set(x, y, blue)
			}
		}
	}
	return botAvatarTestPNG(t, img)
}

func botAvatarTestImage(t *testing.T, path string) image.Image {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestBotAvatarPathIsolatesBots(t *testing.T) {
	settingsFile(t)

	cases := []struct{ projectID, botID string }{
		{"p1", "b1"},
		{"p1", "b2"},
		{"p2", "b1"},
	}
	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		path, err := botAvatarPath(c.projectID, c.botID)
		if err != nil {
			t.Fatalf("botAvatarPath(%q, %q): %v", c.projectID, c.botID, err)
		}
		paths, err := BotSettingsPaths(c.projectID, c.botID)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := filepath.Dir(path), paths.BotRoot; got != want {
			t.Fatalf("botAvatarPath(%q, %q) dir %q, want %q", c.projectID, c.botID, got, want)
		}
		if got, want := filepath.Base(path), botAvatarFileName; got != want {
			t.Fatalf("botAvatarPath(%q, %q) name %q, want %q", c.projectID, c.botID, got, want)
		}
		if seen[path] {
			t.Fatalf("two bots share the avatar path %q", path)
		}
		seen[path] = true
	}

	if _, err := botAvatarPath("", "b1"); err == nil {
		t.Fatal("an empty project id resolved an avatar path")
	}
	if _, err := botAvatarPath("p1", "../b2"); err == nil {
		t.Fatal("a bot id with a path separator resolved an avatar path")
	}
}

func TestBotAvatarCenterCropAndScale(t *testing.T) {
	settingsFile(t)

	if err := writeBotAvatar("p1", "b1", botAvatarTestHalves(t)); err != nil {
		t.Fatal(err)
	}
	path, err := botAvatarPath("p1", "b1")
	if err != nil {
		t.Fatal(err)
	}
	img := botAvatarTestImage(t, path)
	if got := img.Bounds().Size(); got.X != botAvatarPixels || got.Y != botAvatarPixels {
		t.Fatalf("stored avatar is %v, want %d×%d", got, botAvatarPixels, botAvatarPixels)
	}

	left := color.NRGBAModel.Convert(img.At(64, 128)).(color.NRGBA)
	if left.R <= left.B {
		t.Fatalf("left centre %+v is not red; the crop did not keep the left half", left)
	}
	right := color.NRGBAModel.Convert(img.At(192, 128)).(color.NRGBA)
	if right.B <= right.R {
		t.Fatalf("right centre %+v is not blue; the crop did not keep the right half", right)
	}
}

func TestBotAvatarSaveFailureKeepsOldAvatar(t *testing.T) {
	settingsFile(t)

	if err := writeBotAvatar("p1", "b2", botAvatarTestSolid(t, color.RGBA{G: 200, A: 255})); err != nil {
		t.Fatal(err)
	}
	path, err := botAvatarPath("p1", "b2")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := writeBotAvatar("p1", "b2", []byte("this is not a picture")); err == nil {
		t.Fatal("junk bytes were written as an avatar")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a failed save changed avatar.png")
	}

	a := &App{}
	if src, exists := a.customBotAvatar("p1", "b2"); src == nil || !exists {
		t.Fatalf("the old avatar no longer loads: src=%v exists=%v", src, exists)
	}
}

func TestBotAvatarReset(t *testing.T) {
	settingsFile(t)

	a := &App{}
	if err := writeBotAvatar("p1", "b3", botAvatarTestSolid(t, color.RGBA{R: 200, A: 255})); err != nil {
		t.Fatal(err)
	}
	path, err := botAvatarPath("p1", "b3")
	if err != nil {
		t.Fatal(err)
	}

	removed, err := removeBotAvatar("p1", "b3")
	if err != nil || !removed {
		t.Fatalf("first remove = %v, %v; want true, nil", removed, err)
	}
	removed, err = removeBotAvatar("p1", "b3")
	if err != nil || removed {
		t.Fatalf("second remove = %v, %v; want false, nil", removed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("avatar.png still exists: %v", err)
	}
	if src, exists := a.customBotAvatar("p1", "b3"); src != nil || exists {
		t.Fatalf("a reset avatar loads: src=%v exists=%v", src, exists)
	}
}

func TestBotAvatarCorruptFileFallsBack(t *testing.T) {
	settingsFile(t)

	path, err := botAvatarPath("p1", "b4")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("corrupt avatar bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &App{}
	src, exists := a.customBotAvatar("p1", "b4")
	if src != nil {
		t.Fatalf("a corrupt avatar decoded to %v", src)
	}
	if !exists {
		t.Fatal("a corrupt avatar does not report the file as present")
	}
	if !a.botAvatarFileExists("p1", "b4") {
		t.Fatal("botAvatarFileExists missed the corrupt file")
	}
}

func TestBotAvatarCacheKeepsDecodeUntilInvalidated(t *testing.T) {
	settingsFile(t)

	a := &App{}
	path, err := botAvatarPath("p1", "b5")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeBotAvatar("p1", "b5", botAvatarTestSolid(t, color.RGBA{R: 200, A: 255})); err != nil {
		t.Fatal(err)
	}
	first, exists := a.customBotAvatar("p1", "b5")
	if first == nil || !exists {
		t.Fatalf("first load: src=%v exists=%v", first, exists)
	}

	if err := os.WriteFile(path, botAvatarTestSolid(t, color.RGBA{B: 200, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	again, exists := a.customBotAvatar("p1", "b5")
	if !exists {
		t.Fatal("the cached avatar reports absent")
	}
	if again != first {
		t.Fatal("a rewritten avatar.png was decoded again without invalidation")
	}

	a.invalidateBotAvatar("p1", "b5")
	fresh, exists := a.customBotAvatar("p1", "b5")
	if fresh == nil || !exists {
		t.Fatalf("load after invalidation: src=%v exists=%v", fresh, exists)
	}
	if fresh == first {
		t.Fatal("invalidateBotAvatar kept the old decode")
	}
}

func TestBotAvatarRejectsUnsupportedFormat(t *testing.T) {
	settingsFile(t)

	_, err := decodeBotAvatarPicture([]byte{0x00, 0x01, 0x02, 0x03})
	if err == nil {
		t.Fatal("random bytes were decoded as an avatar")
	}
	if got, want := err.Error(), "请选择 PNG 或 JPEG"; got != want {
		t.Fatalf("error %q, want %q", got, want)
	}

	if err := writeBotAvatar("p1", "b6", []byte("definitely not an image")); err == nil {
		t.Fatal("junk bytes were accepted as an avatar")
	}
}

func TestBotAvatarRejectsOversizedHeader(t *testing.T) {
	settingsFile(t)

	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := append([]byte(nil), buf.Bytes()...)
	if got := binary.BigEndian.Uint32(data[8:12]); got != 13 {
		t.Fatalf("first PNG chunk is %d bytes, want the 13-byte IHDR", got)
	}
	// Claim 20000×20000 (400M pixels) in the IHDR and repair its CRC, so the
	// header parses and only the pixel guard can refuse it.
	const side = 20000
	binary.BigEndian.PutUint32(data[16:20], side)
	binary.BigEndian.PutUint32(data[20:24], side)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))

	img, err := decodeBotAvatarPicture(data)
	if img != nil {
		t.Fatal("an oversized header produced a bitmap")
	}
	if !errors.Is(err, errImagePixels) {
		t.Fatalf("error %v, want %v", err, errImagePixels)
	}
}

// TestBotAvatarLoadsInTheBackgroundWhenAUIThreadExists covers the production
// path: the frame that first sees an avatar starts the read and keeps the
// default mark, and the decoded picture lands through the UI queue.
func TestBotAvatarLoadsInTheBackgroundWhenAUIThreadExists(t *testing.T) {
	settingsFile(t)
	if err := writeBotAvatar("p1", "b9", botAvatarTestSolid(t, color.RGBA{G: 255, A: 255})); err != nil {
		t.Fatal(err)
	}
	a := New("")
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	if src, exists := a.customBotAvatar("p1", "b9"); src != nil || exists {
		t.Fatal("the first frame waited for the background read")
	}
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the background read never posted its result")
	}
	if src, exists := a.customBotAvatar("p1", "b9"); src == nil || !exists {
		t.Fatal("the installed avatar is missing")
	}
}
