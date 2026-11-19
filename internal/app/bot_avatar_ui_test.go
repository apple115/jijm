package app

import (
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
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

	light := a.defaultBotAvatar(lightAppearance)
	dark := a.defaultBotAvatar(darkAppearance)
	if light == nil || dark == nil {
		t.Fatal("the default avatar did not decode")
	}
	if light == dark {
		t.Fatal("light and dark share one default avatar")
	}
	if again := a.defaultBotAvatar(lightAppearance); again != light {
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
	if !sidebarSameColor(lightPx, raisedSurface(lightAppearance)) {
		t.Fatalf("the light header avatar body = %v, want the raised white %v",
			lightPx, raisedSurface(lightAppearance))
	}
	if !sidebarSameColor(darkPx, raisedSurface(darkAppearance)) {
		t.Fatalf("the dark header avatar body = %v, want %v",
			darkPx, raisedSurface(darkAppearance))
	}
	if sidebarSameColor(lightPx, lightAppearance.Border) {
		t.Fatalf("the light header avatar is still the hairline %v", lightPx)
	}
}

// TestBotAvatarCustomIsolatesBots pins the per-bot store through the real
// header: two bots of one project keep their own picture, and switching
// between their chats shows each one.
func TestBotAvatarCustomIsolatesBots(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	a.post = func(fn func()) { fn() }

	second := newChatState("Bot 2", "p1")
	second.meta.Role, second.meta.BotID = ChatRoleBot, "b2"
	a.chats = append(a.chats, second)

	seed := func(projectID, botID, name string, data []byte) {
		t.Helper()
		if err := saveBotAvatarFile(projectID, botID, botAvatarSeedFile(t, name, data)); err != nil {
			t.Fatalf("save %s/%s: %v", projectID, botID, err)
		}
		a.invalidateBotAvatar(projectID, botID)
	}
	seed("p1", "p1", "red.png", botAvatarTestSolid(t, color.RGBA{R: 255, A: 255}))
	seed("p1", "b2", "blue.png", botAvatarTestSolid(t, color.RGBA{B: 255, A: 255}))

	show := func(chat *chatState) color.RGBA {
		t.Helper()
		a.activeChatID = chat.meta.ID
		tt.Frame()
		return botHeaderPixel(t, tt)
	}
	if px := show(bot); px.R < 200 || px.B > 60 {
		t.Fatalf("the primary bot's avatar = %v, want red", px)
	}
	if px := show(second); px.B < 200 || px.R > 60 {
		t.Fatalf("the second bot's avatar = %v, want blue", px)
	}
	if px := show(bot); px.R < 200 || px.B > 60 {
		t.Fatalf("switching back did not restore red: %v", px)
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
	if _, custom := a.botAvatarSource(lightAppearance, "p1", "p1"); !custom {
		t.Fatal("the picked picture is not reported as the bot's own")
	}
	if px := botHeaderPixel(t, tt); px.G < 200 || px.R > 60 {
		t.Fatalf("the header avatar = %v, want the picked green", px)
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
	if _, custom := a.botAvatarSource(lightAppearance, "p1", "p1"); custom {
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

// TestBotAvatarSitsOnBoardAndBubble pins the other two sites: the board's
// small mark and the transcript's 24 DIP circle keep their labels, so
// accessibility and the older tests still find them.
func TestBotAvatarSitsOnBoardAndBubble(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	bot.items = []ChatItem{{
		ID: "bub-1", Kind: ChatAssistant, Text: "好了", Time: time.Unix(4000, 0),
	}}
	bot.touchItems()
	a.loadActiveMirror(bot)
	tt.Frame()

	board, ok := tt.Find("bot board icon")
	if !ok {
		t.Fatalf("the board lost its bot mark: %q", tt.Texts())
	}
	if board.H < 16-0.5 {
		t.Fatalf("the board's avatar is %.1f DIP tall, want 16", board.H)
	}
	bubble, ok := tt.Find("bot avatar bub-1")
	if !ok {
		t.Fatalf("the incoming bubble lost its avatar: %q", tt.Texts())
	}
	if bubble.W < botAvatarSize-0.5 || bubble.H < botAvatarSize-0.5 {
		t.Fatalf("the bubble's avatar is %+v, want the %.0f DIP circle", bubble, botAvatarSize)
	}
}
