package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/memory"
)

// The screenshot test draws the Bot page and the Memory page offscreen and
// saves them into the bot-page-shots html artifact. It writes into the
// repository, so it runs only when JIJM_SHOTS=1.
const (
	shotEnv   = "JIJM_SHOTS"
	shotScale = 2 // device pixels per DIP: 1200x800 DIPs become 2400x1600
)

// TestBotPageShots renders both pages from the real view and saves the
// frames. The fixture is the board's own: one project, its bot chat and the
// three work chats. Nothing here is a mockup.
func TestBotPageShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the bot page screenshots")
	}
	dir := shotArtifactDir(t)

	t.Run("bot page", func(t *testing.T) {
		a, tt, bot, running, waiting, done := botSurfaceFixture(t)
		now := ageShotChats(bot, running, waiting, done)
		bot.items = []ChatItem{
			{
				ID: "shot-user-1", Kind: ChatUser, Time: now.Add(-21 * time.Minute),
				Text: "看板差不多了，今天这几件事帮我盯一下。",
			},
			{
				ID: "shot-assistant-1", Kind: ChatAssistant, Time: now.Add(-20 * time.Minute),
				Text: "看板在左边，四组按 进行中 / 等你 / 完成 / 异常 排好了：\n\n" +
					"- 「修登录」正在跑，不用管；\n" +
					"- 「跑测试」停在权限确认，等你批准；\n" +
					"- 「部署」已经完成。\n\n" +
					"记忆页从右上角「记忆」打开，这个版本只读。",
			},
			{
				ID: "shot-tool-1", Kind: ChatTool, ToolName: "Bash",
				ToolDetail: "go test ./internal/app", ToolDone: true, ToolOK: true,
				Time: now.Add(-19 * time.Minute),
			},
			{
				ID: "shot-assistant-2", Kind: ChatAssistant, Time: now.Add(-18 * time.Minute),
				Text: "测试都过了，看板上的状态是最新的。",
			},
		}
		// The rendered transcript reads the mirrored items, not the chat
		// record, so install the new items as the active chat's mirror and
		// drop the empty rows the fixture's first frame cached.
		bot.touchItems()
		a.loadActiveMirror(bot)
		tt.SetScale(shotScale)
		tt.Frame()
		// The tester's clock stands still, so an enter transition would be
		// photographed at its first frame; run past one.
		tt.Advance(time.Second)
		tt.Frame()
		if !tt.HasText("看板差不多了") || !tt.HasText("停在权限确认") ||
			!tt.HasText("测试都过了") || !tt.HasText("go test ./internal/app") {
			t.Fatalf("the bot transcript did not draw its messages: %q", tt.Texts())
		}
		for _, label := range []string{"bot header name Bot", "bot board card", "bot conversation", "composer"} {
			if _, ok := tt.Find(label); !ok {
				t.Fatalf("bot page is missing %q: %q", label, tt.Texts())
			}
		}
		// The header now carries the default robot instead of the old stroke
		// glyph: a body of the raised surface in light, one raised step of it
		// in dark, and neither of them the hairline the glyph was drawn in.
		avatar, ok := tt.Find("bot header avatar")
		if !ok {
			t.Fatalf("the header lost its avatar: %q", tt.Texts())
		}
		lightBody := shotPixel(tt, avatar)
		if !shotSame(lightBody, raisedSurface(lightAppearance)) {
			t.Fatalf("the light header avatar body = %v, want the raised white %v",
				lightBody, raisedSurface(lightAppearance))
		}
		saveShot(t, filepath.Join(dir, "bot-page.png"), tt)
		saveShot(t, filepath.Join(dir, "bot-page-light.png"), tt)

		tt.SetDark(true)
		tt.Frame()
		darkBody := shotPixel(tt, avatar)
		if darkBody == lightBody {
			t.Fatalf("the avatar body is the same in light %v and dark %v", lightBody, darkBody)
		}
		if !shotSame(darkBody, raisedSurface(darkAppearance)) {
			t.Fatalf("the dark header avatar body = %v, want %v", darkBody, raisedSurface(darkAppearance))
		}
		if shotSame(darkBody, darkAppearance.Border) || shotSame(darkBody, darkAppearance.TextMuted) {
			t.Fatalf("the dark header avatar is the old hairline glyph: %v", darkBody)
		}
		saveShot(t, filepath.Join(dir, "bot-page-dark.png"), tt)

		// The custom and menu shots are the light page: the picked picture is
		// the point, and the menu belongs to the page it opens on.
		tt.SetDark(false)
		tt.Frame()
		seedShotBotAvatar(t)
		a.invalidateBotAvatar("p1", "p1")
		tt.Frame()
		customBody := shotPixel(tt, avatar)
		if customBody == lightBody {
			t.Fatalf("the custom avatar %v did not replace the default %v", customBody, lightBody)
		}
		saveShot(t, filepath.Join(dir, "bot-page-custom-light.png"), tt)

		if err := tt.Click("bot header avatar"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !tt.HasText(botAvatarPickLabel) {
			t.Fatalf("the avatar menu did not open: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "bot-page-avatar-menu.png"), tt)

		copyShotArtifacts(t, dir)
	})

	t.Run("memory page", func(t *testing.T) {
		a, tt, bot, running, waiting, done := botSurfaceFixture(t)
		// The board pane stays beside the Memory page; its relative labels
		// want the same real stamps.
		ageShotChats(bot, running, waiting, done)
		instruction := seedShotMemory(t)
		a.openBotMemory("p1", "p1")
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		for _, label := range []string{"memory filter all", "memory readonly", "memory detail entry:" + instruction.ID} {
			if _, ok := tt.Find(label); !ok {
				t.Fatalf("memory page is missing %q: %q", label, tt.Texts())
			}
		}
		if !tt.HasText(instruction.Body) || !tt.HasText(instruction.Source) {
			t.Fatalf("the memory detail lost its body or source: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "memory-page.png"), tt)
	})
}

// ageShotChats replaces the fixture's 1970 activity stamps with a plausible
// working day, so the board and the sidebar show their real relative labels
// instead of 56y. It returns the shot's clock.
func ageShotChats(bot, running, waiting, done *chatState) time.Time {
	now := time.Now()
	bot.meta.Updated = now.UnixMilli()
	running.meta.Updated = now.Add(-3 * time.Minute).UnixMilli()
	waiting.meta.Updated = now.Add(-12 * time.Minute).UnixMilli()
	done.meta.Updated = now.Add(-2 * time.Hour).UnixMilli()
	return now
}

// shotArtifactDir resolves the artifact directory from this test's own path,
// not from the working directory (tests run with cwd internal/app), and
// refuses to write anywhere that is not this repository.
func shotArtifactDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "html", "bot-page-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// shotRepoRoot resolves the repository from this test's own path, not from
// the working directory (tests run with cwd internal/app), and refuses to
// return anywhere that is not this repository.
func shotRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root %q has no go.mod: %v", root, err)
	}
	return root
}

// saveShot writes the tester's current frame as the PNG at path and reports
// its pixel size.
func saveShot(t *testing.T, path string, tt *ui.Tester) image.Point {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := tt.Image()
	size := img.Bounds().Size()
	if size.X < 1200 || size.Y < 800 {
		t.Fatalf("%s is %dx%d, smaller than the 1200x800 window", path, size.X, size.Y)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (%dx%d)", path, size.X, size.Y)
	return size
}

// shotPixel samples one artifact's middle pixel: a body color, not an edge.
// The tester's rects are DIPs and its image is device pixels, so the point
// it names is scaled like the frame it sits in.
func shotPixel(tt *ui.Tester, r ui.Rect) color.RGBA {
	x := int((r.X + r.W/2) * shotScale)
	y := int((r.Y + r.H/2) * shotScale)
	return tt.Image().RGBAAt(x, y)
}

// shotSame compares a rendered pixel with a theme color, whose backing image
// is straight sRGB like ui.Color's fields.
func shotSame(px color.RGBA, c ui.Color) bool {
	return px.R == c.R && px.G == c.G && px.B == c.B && px.A == c.A
}

// seedShotBotAvatar installs a visually distinct 256×256 picture as p1/p1's
// own avatar through the store, so the custom shot shows what a person who
// picked one sees: a jade field with the design's crimson at its middle.
func seedShotBotAvatar(t *testing.T) {
	t.Helper()
	const n = botAvatarPixels
	jade := color.RGBA{R: 0x2E, G: 0x9E, B: 0x4F, A: 0xFF}
	crimson := color.RGBA{R: 0x7F, G: 0x00, B: 0x19, A: 0xFF}
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			dx, dy := x-n/2, y-n/2
			if dx*dx+dy*dy < (n/3)*(n/3) {
				img.Set(x, y, crimson)
			} else {
				img.Set(x, y, jade)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := writeBotAvatar("p1", "p1", buf.Bytes()); err != nil {
		t.Fatal(err)
	}
}

// copyShotArtifacts copies the frames just written into the repository's
// build/bot-avatar-shots/after and builds the before/after strip beside it.
// The build directory is ignored by git, so the artifacts never show up as
// source changes.
func copyShotArtifacts(t *testing.T, dir string) {
	t.Helper()
	root := shotRepoRoot(t)
	after := filepath.Join(root, "build", "bot-avatar-shots", "after")
	if err := os.MkdirAll(after, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"bot-page.png", "bot-page-light.png", "bot-page-dark.png",
		"bot-page-custom-light.png", "bot-page-avatar-menu.png",
	} {
		src := filepath.Join(dir, name)
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("read %s: %v", src, err)
		}
		dst := filepath.Join(after, name)
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
		t.Logf("wrote %s", dst)
	}
	composeBeforeAfter(t, root, after)
}

// composeBeforeAfter puts the light page before and after this change side by
// side, when ImageMagick is installed. A missing tool only skips the strip.
func composeBeforeAfter(t *testing.T, root, after string) {
	t.Helper()
	magick, err := exec.LookPath("magick")
	if err != nil {
		t.Logf("magick is not installed; skipped the before/after strip")
		return
	}
	beforeFile := filepath.Join(root, "build", "bot-avatar-shots", "before", "bot-page-light.png")
	afterFile := filepath.Join(after, "bot-page-light.png")
	if _, err := os.Stat(beforeFile); err != nil {
		t.Logf("no %s; skipped the before/after strip", beforeFile)
		return
	}
	out := filepath.Join(root, "build", "bot-avatar-shots", "before-after-light.png")
	if outBytes, err := exec.Command(magick, beforeFile, afterFile, "+append", out).CombinedOutput(); err != nil {
		t.Fatalf("magick +append: %v\n%s", err, outBytes)
	}
	t.Logf("wrote %s", out)
}

// seedShotMemory writes the curated memory the Memory page reads: an
// instruction, a decision, a fact-tagged note, an active goal, one pending
// candidate and one tombstone. Every record carries its source.
func seedShotMemory(t *testing.T) memory.Entry {
	t.Helper()
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	write := func(e memory.Entry) memory.Entry {
		t.Helper()
		got, err := store.WriteEntry(e)
		if err != nil {
			t.Fatalf("write %q: %v", e.ID, err)
		}
		return got
	}
	instruction := write(memory.Entry{
		ID: "m-2026-11-17-01", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindInstruction, Body: "回复用中文，先给结论，再给下一步",
		Source: "chat/bot turn 2", Confidence: memory.ConfidenceExplicit,
		Created: base, Updated: base,
	})
	write(memory.Entry{
		ID: "m-2026-11-17-02", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindDecision, Body: "看板放在 bot 页左侧，对话保持在右侧",
		Source: "chat/bot turn 4", Confidence: memory.ConfidenceExplicit,
		Created: base.Add(time.Minute), Updated: base.Add(time.Minute),
	})
	write(memory.Entry{
		ID: "m-2026-11-17-03", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindNote, Body: "项目使用 Go 1.25 和 mygo ui",
		Tags:   []string{memory.TagFact},
		Source: "chat/bot turn 6", Confidence: memory.ConfidenceExplicit,
		Created: base.Add(2 * time.Minute), Updated: base.Add(2 * time.Minute),
	})
	if _, err := store.SaveGoal(memory.Goal{
		ID: "g-2026-11-17-01", ProjectID: "p1", Title: "Bot UI v1",
		Status: memory.GoalActive, Source: "chat/bot turn 8",
		Plan: []memory.PlanStep{
			{Text: "Bot 独立页", Done: true},
			{Text: "记忆页"},
		},
		Progress: []memory.Progress{{At: base.Add(3 * time.Minute), Conclusion: "看板和记忆页都已接上"}},
		Created:  base.Add(3 * time.Minute), Updated: base.Add(3 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendPending("p1", "", memory.Candidate{
		Kind: memory.KindNote, Body: "候选：用 FTS5 建历史索引",
		Source: "chat/bot turn 9", Confidence: memory.ConfidenceExtracted,
		Created: base.Add(4 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	removed := write(memory.Entry{
		ID: "m-2026-11-17-04", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindNote, Body: "临时结论",
		Source: "chat/bot turn 10", Confidence: memory.ConfidenceExtracted,
		Created: base.Add(5 * time.Minute), Updated: base.Add(5 * time.Minute),
	})
	if err := store.DeleteWithReason(removed.ID, "已被新结论取代"); err != nil {
		t.Fatal(err)
	}
	return instruction
}
