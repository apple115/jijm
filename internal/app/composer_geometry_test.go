package app

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

const composerScale = 2

type composerDraft struct {
	name  string
	draft string
	run   bool
}

func composerDrafts() []composerDraft {
	return []composerDraft{
		{"empty", "", false},
		{"typed", "跑一下 go test，看看 p95", false},
		{"three", "第一行\n第二行\n第三行", false},
		{"six", "一\n二\n三\n四\n五\n六", false},
		{"running", "跑一下 go test，看看 p95", true},
	}
}

func composerChatFixture(t *testing.T) (*App, *ui.Tester, *chatState) {
	t.Helper()
	settingsFile(t)
	a := New("")
	chat := newChatState("alpha", "p1")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	a.projectsLoaded = true
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	now := time.Now()
	a.appendChatItem(chat, ChatItem{ID: "c-for", Kind: ChatUser, Text: "看板上的两个任务盯一下。", Time: now.Add(-4 * time.Minute)})
	a.appendChatItem(chat, ChatItem{ID: "c-ask", Kind: ChatAssistant, Text: "看板在左边，修登录还在跑。", Time: now.Add(-3 * time.Minute)})
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.SetScale(composerScale)
	tt.Frame()
	return a, tt, chat
}

func composerBotFixture(t *testing.T) (*App, *ui.Tester, *chatState) {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.projects = []Project{{
		ID: "p1", Name: "jijm", Path: "/code/jijm",
		Bot: &Bot{ProjectID: "p1", Name: "Bot", MemoryScope: BotMemoryScopeProject,
			ProactiveLevel: BotProactiveQuiet},
	}}
	a.projectsLoaded = true
	bot := newChatState("Bot", "p1")
	bot.meta.Role, bot.meta.BotID, bot.meta.AutoTitle = ChatRoleBot, "p1", false
	bot.meta.Updated = 5_000
	a.chats = []*chatState{bot}
	a.loadActiveMirror(bot)
	a.selectedProjectID = "p1"
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.SetScale(composerScale)
	tt.Frame()
	return a, tt, bot
}

func composerInk(tt *ui.Tester, r ui.Rect) image.Rectangle {
	img := tt.Image()
	x0, y0 := int(r.X*composerScale), int(r.Y*composerScale)
	x1, y1 := int((r.X+r.W)*composerScale), int((r.Y+r.H)*composerScale)
	counts := map[color.RGBA]int{}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			counts[img.RGBAAt(x, y)]++
		}
	}
	var bg color.RGBA
	best := -1
	for c, n := range counts {
		if n > best {
			bg, best = c, n
		}
	}
	ink := image.Rectangle{}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if img.RGBAAt(x, y) == bg {
				continue
			}
			if ink.Empty() {
				ink = image.Rect(x, y, x+1, y+1)
				continue
			}
			ink.Min.X, ink.Min.Y = min(ink.Min.X, x), min(ink.Min.Y, y)
			ink.Max.X, ink.Max.Y = max(ink.Max.X, x+1), max(ink.Max.Y, y+1)
		}
	}
	return ink
}

func composerInkRect(t *testing.T, tt *ui.Tester, field ui.Rect) ui.Rect {
	t.Helper()
	ink := composerInk(tt, field)
	if ink.Empty() {
		t.Fatalf("the field %+v drew no text: %q", field, tt.Texts())
	}
	return ui.Rect{
		X: float32(ink.Min.X) / composerScale,
		Y: float32(ink.Min.Y) / composerScale,
		W: float32(ink.Dx()) / composerScale,
		H: float32(ink.Dy()) / composerScale,
	}
}

type composerStamp struct {
	fieldH   float32
	metaGap  float32
	actionCY float32
}

func saveComposerShot(t *testing.T, path string, tt *ui.Tester, area ui.Rect) {
	t.Helper()
	img := tt.Image()
	bounds := img.Bounds()
	x0 := max(bounds.Min.X, int(area.X*composerScale))
	y0 := max(bounds.Min.Y, int(area.Y*composerScale))
	x1 := min(bounds.Max.X, int((area.X+area.W)*composerScale))
	y1 := min(bounds.Max.Y, int((area.Y+area.H)*composerScale))
	if x1 <= x0 || y1 <= y0 {
		t.Fatalf("%s: the composer area %+v is outside the frame %v", path, area, bounds)
	}
	crop, ok := img.SubImage(image.Rect(x0, y0, x1, y1)).(*image.RGBA)
	if !ok {
		t.Fatalf("%s: the frame did not crop to a bitmap", path)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, crop); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (%dx%d)", path, crop.Bounds().Dx(), crop.Bounds().Dy())
}
