package app

import (
	"image"
	"image/png"
	"os"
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
		for _, label := range []string{"bot header name Bot", "bot board", "bot conversation", "composer"} {
			if _, ok := tt.Find(label); !ok {
				t.Fatalf("bot page is missing %q: %q", label, tt.Texts())
			}
		}
		saveShot(t, filepath.Join(dir, "bot-page.png"), tt)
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
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root %q has no go.mod: %v", root, err)
	}
	dir := filepath.Join(root, ".ryugi", "artifacts", "html", "bot-page-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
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
