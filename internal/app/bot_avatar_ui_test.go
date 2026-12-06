package app

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// This file pins the avatar the person actually sees: the default robot
// derived from the theme, the per-bot custom picture, and the two ways of
// changing it. Every assertion reads the real view through the offscreen
// tester, so a regression in the drawing path fails here.

// botHeaderPixel samples the middle of the header avatar: the body of the
// little robot, or the middle of a custom picture. The circle's hairline and
// the face stay outside that one pixel, so it answers "which avatar" rather
// than "which antialiased edge".
func botHeaderPixel(t *testing.T, tt *ui.Tester) color.RGBA {
	t.Helper()
	r, ok := tt.Find("bot header avatar")
	if !ok {
		t.Fatalf("the header avatar is missing: %q", tt.Texts())
	}
	return tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+r.H/2))
}

// botAvatarSeedFile writes a picture somewhere the picker can return it, and
// hands the path over.
func botAvatarSeedFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// botPixelLuma is a cheap brightness: a white body is near 765, the dark
// body near 80.
func botPixelLuma(c color.RGBA) int { return int(c.R) + int(c.G) + int(c.B) }

// botAvatarStubPicker installs a picker that answers with path and runs the
// pick synchronously, as the test seam intends.
func botAvatarStubPicker(t *testing.T, path string) {
	t.Helper()
	oldPick, oldRun := pickBotAvatarPath, runBotAvatarPick
	t.Cleanup(func() { pickBotAvatarPath, runBotAvatarPick = oldPick, oldRun })
	runBotAvatarPick = func(fn func()) { fn() }
	pickBotAvatarPath = func(*mygo.Window) (string, error) { return path, nil }
}

// TestBotAvatarDefaultFollowsTheme pins the default avatar: one source per
// palette, cached, and a body that actually changes with the appearance
// instead of freezing the colors the app started in.
func TestBotAvatarDefaultFollowsTheme(t *testing.T) {
	a, tt, _, _, _, _ := botSurfaceFixture(t)

	light := a.defaultBotAvatar(jui.LightAppearance)
	dark := a.defaultBotAvatar(jui.DarkAppearance)
	if light == nil || dark == nil {
		t.Fatal("the default avatar did not decode")
	}
	if light == dark {
		t.Fatal("light and dark share one default avatar")
	}
	if again := a.defaultBotAvatar(jui.LightAppearance); again != light {
		t.Fatal("the default avatar is not cached per palette")
	}

	tt.Frame()
	lightPx := botHeaderPixel(t, tt)
	tt.SetDark(true)
	tt.Frame()
	darkPx := botHeaderPixel(t, tt)

	if lightPx == darkPx {
		t.Fatalf("the header avatar is identical in light %v and dark %v", lightPx, darkPx)
	}
	if !sidebarSameColor(lightPx, jui.LightAppearance.Surface) {
		t.Fatalf("the light header avatar face = %v, want the paper %v",
			lightPx, jui.LightAppearance.Surface)
	}
	if !sidebarSameColor(darkPx, jui.DarkAppearance.Surface) {
		t.Fatalf("the dark header avatar face = %v, want %v",
			darkPx, jui.DarkAppearance.Surface)
	}
	if sidebarSameColor(lightPx, jui.LightAppearance.Border) {
		t.Fatalf("the light header avatar is still the hairline %v", lightPx)
	}
}

// TestBotAvatarMenuPicksAndResets pins the header menu end to end: choosing a
// picture writes BotRoot/avatar.png and draws it, and 恢复默认形象 removes
// the file and falls back to the default robot.
func TestBotAvatarMenuPicksAndResets(t *testing.T) {
	a, tt, _, _, _, _ := botSurfaceFixture(t)
	a.post = func(fn func()) { fn() }
	botAvatarStubPicker(t, botAvatarSeedFile(t, "green.png",
		botAvatarTestSolid(t, color.RGBA{G: 255, A: 255})))
	tt.Frame()

	openMenu := func() {
		t.Helper()
		if err := tt.Click("bot header avatar"); err != nil {
			t.Fatalf("click the header avatar: %v", err)
		}
		tt.Frame()
	}

	openMenu()
	if !tt.HasText(botAvatarPickLabel) {
		t.Fatalf("the avatar menu has no %q: %q", botAvatarPickLabel, tt.Texts())
	}
	if tt.HasText(botAvatarResetLabel) {
		t.Fatalf("the avatar menu offers %q with no custom picture", botAvatarResetLabel)
	}
	if err := tt.ChooseMenuItem(botAvatarPickLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	path, err := botAvatarPath("p1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("choosing a picture did not write %s: %v", path, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		tt.Frame()
		px := botHeaderPixel(t, tt)
		if px.G >= 200 && px.R <= 60 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the header avatar = %v, want the picked green", px)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, custom := a.botAvatarSource(jui.LightAppearance, "p1", "p1"); !custom {
		t.Fatal("the picked picture is not reported as the bot's own")
	}

	openMenu()
	if !tt.HasText(botAvatarResetLabel) {
		t.Fatalf("the avatar menu has no %q: %q", botAvatarResetLabel, tt.Texts())
	}
	if err := tt.ChooseMenuItem(botAvatarResetLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("reset did not remove %s: %v", path, err)
	}
	if _, custom := a.botAvatarSource(jui.LightAppearance, "p1", "p1"); custom {
		t.Fatal("the removed picture is still reported as the bot's own")
	}
	if px := botHeaderPixel(t, tt); botPixelLuma(px) < 700 {
		t.Fatalf("the header avatar after reset = %v, want the default robot", px)
	}
}

// TestBotAvatarUIFallsBackOnCorruptFile pins the corrupt case: a junk file
// is still "present", so the page keeps drawing the default and still
// offers the reset that repairs it.
func TestBotAvatarUIFallsBackOnCorruptFile(t *testing.T) {
	a, tt, _, _, _, _ := botSurfaceFixture(t)
	a.post = func(fn func()) { fn() }
	path, err := botAvatarPath("p1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.invalidateBotAvatar("p1", "p1")

	tt.Frame()
	if px := botHeaderPixel(t, tt); botPixelLuma(px) < 700 {
		t.Fatalf("a corrupt avatar = %v, want the default robot", px)
	}
	if !a.botAvatarFileExists("p1", "p1") {
		t.Fatal("a corrupt avatar is not reported as present")
	}
	if err := tt.Click("bot header avatar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(botAvatarResetLabel) {
		t.Fatalf("a corrupt avatar cannot be reset: %q", tt.Texts())
	}
	if err := tt.ChooseMenuItem(botAvatarResetLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("reset did not remove the corrupt file: %v", err)
	}
	if px := botHeaderPixel(t, tt); botPixelLuma(px) < 700 {
		t.Fatalf("the header avatar after reset = %v, want the default robot", px)
	}
}

func TestBotAvatarDistinctVariantsPerBot(t *testing.T) {
	a := New("")
	v1 := botAvatarVariant("p1")
	v2 := botAvatarVariant("bot-ios")
	if v1 < 0 || v1 >= botAvatarVariantCount || v2 < 0 || v2 >= botAvatarVariantCount {
		t.Fatalf("variants out of range: %d, %d", v1, v2)
	}
	if v1 == v2 {
		t.Fatalf("expected distinct variants for p1 and bot-ios, both got %d", v1)
	}
	s1 := a.pixelBotAvatarFor(jui.LightAppearance, "p1")
	s2 := a.pixelBotAvatarFor(jui.LightAppearance, "bot-ios")
	if s1 == nil || s2 == nil {
		t.Fatal("pixel bot avatars did not decode")
	}
	if s1 == s2 {
		t.Fatal("distinct bot IDs shared the same pixel avatar ImageSource")
	}
	if again := a.pixelBotAvatarFor(jui.LightAppearance, "bot-ios"); again != s2 {
		t.Fatal("pixel bot avatar is not cached per (variant, palette)")
	}
}
