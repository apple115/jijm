package app

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// composerScale is the device pixel ratio these tests draw at: two device
// pixels per DIP, the retina frame the screenshots are taken in.
const composerScale = 2

// composerDraft is one draft and run pair both composers are measured in: the
// field has to hold the placeholder, a line already typed, a draft of several
// lines and a turn in flight, where the stop control joins the send one.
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

// composerChatFixture is a chat page on the window's message column: two
// turns of the conversation, the composer under them, nothing else.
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
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(composerScale)
	tt.Frame()
	return a, tt, chat
}

// composerBotFixture is the bot page of one project: its board card on the
// right and the bot composer under the conversation.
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
	a.inspector.docked = false
	a.selectedProjectID = "p1"
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(composerScale)
	tt.Frame()
	return a, tt, bot
}

// composerInk bounds the pixels that are not the field's own background: the
// text, its placeholder and the caret, in device pixels. The background is
// the rect's most common colour, so the measure needs no theme colour and no
// knowledge of the surface behind the transparent field.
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

// composerInkRect reports the ink of a field in DIPs.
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

// composerStamp reports one state's field and the row under it, so the tests
// can compare the shapes of different drafts.
type composerStamp struct {
	fieldH   float32
	metaGap  float32 // the metadata row's top minus the field's bottom
	actionCY float32 // the send control's middle
}

// TestChatComposerGeometry pins the chat composer's own geometry: one line of
// text sits on the middle of its 36 DIP field, the first line starts on the
// same edge as the metadata row under it, the action's right edge keeps that
// same inset, and a longer draft grows the field while the metadata row keeps
// its place under it.
func TestChatComposerGeometry(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	stamps := map[composerDraft]composerStamp{}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		for _, state := range composerDrafts() {
			a.draft, a.orchWorking = state.draft, state.run
			tt.Frame()
			box := requireSidebarRect(t, tt, "composer")
			field := requireSidebarRect(t, tt, "message")
			model := requireSidebarRect(t, tt, "chat model")
			send := requireSidebarRect(t, tt, "send")
			ink := composerInkRect(t, tt, field)

			// The caret spans the first line's whole box, so the ink of a
			// one-line draft is that line: its middle must be the field's.
			if !strings.Contains(state.draft, "\n") {
				if off := ink.Y + ink.H/2 - (field.Y + field.H/2); math.Abs(float64(off)) > 1 {
					t.Fatalf("dark=%v %s: one line centres at %.1f, the field's middle is %.1f (off %.2f)",
						dark, state.name, ink.Y+ink.H/2, field.Y+field.H/2, off)
				}
			}
			if off := ink.X - model.X; math.Abs(float64(off)) > 1 {
				t.Fatalf("dark=%v %s: the first line starts at %.1f, the metadata line at %.1f (off %.2f)",
					dark, state.name, ink.X, model.X, off)
			}
			leftInset := model.X - box.X
			rightInset := box.X + box.W - (send.X + send.W)
			if math.Abs(float64(leftInset-rightInset)) > 1 {
				t.Fatalf("dark=%v %s: the field insets %.1f left and %.1f right: send=%+v composer=%+v",
					dark, state.name, leftInset, rightInset, send, box)
			}
			if stop, ok := tt.Find("stop"); ok {
				if stop.X+stop.W > send.X+1 {
					t.Fatalf("dark=%v %s: the stop control %+v is not left of the send control %+v",
						dark, state.name, stop, send)
				}
				if math.Abs(float64(stop.Y+stop.H/2-(model.Y+model.H/2))) > 1 {
					t.Fatalf("dark=%v %s: the stop control's middle %.1f is off the metadata line's %.1f",
						dark, state.name, stop.Y+stop.H/2, model.Y+model.H/2)
				}
			} else if state.run {
				t.Fatalf("dark=%v %s: a running chat draws no stop control: %q", dark, state.name, tt.Texts())
			}
			stamps[state] = composerStamp{
				fieldH:   field.H,
				metaGap:  model.Y - (field.Y + field.H),
				actionCY: send.Y + send.H/2,
			}
		}
	}
	// The metadata row follows the field: the air between them is the same in
	// every draft, and the field grows by one line's step for every line.
	empty := stamps[composerDrafts()[0]]
	if diff := stamps[composerDrafts()[1]].fieldH - empty.fieldH; math.Abs(float64(diff)) > 0.5 {
		t.Fatalf("one typed line makes the field %.2f taller than the empty one", diff)
	}
	three, six := stamps[composerDrafts()[2]], stamps[composerDrafts()[3]]
	if three.fieldH <= empty.fieldH || six.fieldH <= three.fieldH {
		t.Fatalf("the field does not grow with its lines: empty=%.1f three=%.1f six=%.1f",
			empty.fieldH, three.fieldH, six.fieldH)
	}
	step := (three.fieldH - empty.fieldH) / 2
	if math.Abs(float64(step-((six.fieldH-three.fieldH)/3))) > 0.5 {
		t.Fatalf("the field grows %.2f per line for two lines and %.2f for three",
			step, (six.fieldH-three.fieldH)/3)
	}
	for _, state := range composerDrafts() {
		s := stamps[state]
		if math.Abs(float64(s.metaGap-empty.metaGap)) > 0.5 {
			t.Fatalf("%s: the metadata row sits %.2f under the field, %.2f when empty",
				state.name, s.metaGap, empty.metaGap)
		}
		if state.run || strings.Contains(state.draft, "\n") {
			continue
		}
		if math.Abs(float64(s.actionCY-stamps[composerDrafts()[0]].actionCY)) > 0.5 {
			t.Fatalf("%s: the send control moved to %.2f from %.2f",
				state.name, s.actionCY, stamps[composerDrafts()[0]].actionCY)
		}
	}
}

// TestBotComposerGeometry pins the bot composer's one middle line: the
// paperclip, the stop and the filled send circle share the text's centre, and
// every pair of neighbours keeps the row's 8 DIP rhythm.
func TestBotComposerGeometry(t *testing.T) {
	a, tt, _ := composerBotFixture(t)
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		for _, state := range composerDrafts() {
			a.draft, a.orchWorking = state.draft, state.run
			tt.Frame()
			attach := requireSidebarRect(t, tt, "bot composer attach")
			field := requireSidebarRect(t, tt, "message")
			send := requireSidebarRect(t, tt, "bot composer send")
			stop, running := tt.Find("stop")
			if state.run != running {
				t.Fatalf("dark=%v %s: stop control present=%v, want %v: %q",
					dark, state.name, running, state.run, tt.Texts())
			}
			attachCY, fieldCY, sendCY := attach.Y+attach.H/2, field.Y+field.H/2, send.Y+send.H/2
			if math.Abs(float64(attachCY-sendCY)) > 1 || math.Abs(float64(attachCY-fieldCY)) > 1 {
				t.Fatalf("dark=%v %s: paperclip %.2f, field %.2f and send %.2f are not on one line: %+v %+v %+v",
					dark, state.name, attachCY, fieldCY, sendCY, attach, field, send)
			}
			if running {
				stopCY := stop.Y + stop.H/2
				if math.Abs(float64(stopCY-sendCY)) > 1 {
					t.Fatalf("dark=%v %s: the stop control centres at %.2f, the send circle at %.2f",
						dark, state.name, stopCY, sendCY)
				}
			}
			// The input's own first line is centred in the field on the same
			// middle, so the text reads level with the controls beside it.
			if !strings.Contains(state.draft, "\n") {
				ink := composerInkRect(t, tt, field)
				if math.Abs(float64(ink.Y+ink.H/2-fieldCY)) > 1 {
					t.Fatalf("dark=%v %s: the bot's one line centres at %.2f, the field's middle is %.2f",
						dark, state.name, ink.Y+ink.H/2, fieldCY)
				}
			}
			row := []struct {
				name string
				rect ui.Rect
			}{{"paperclip", attach}, {"field", field}}
			if running {
				row = append(row, struct {
					name string
					rect ui.Rect
				}{"stop", stop})
			}
			row = append(row, struct {
				name string
				rect ui.Rect
			}{"send", send})
			for i := 1; i < len(row); i++ {
				gap := row[i].rect.X - (row[i-1].rect.X + row[i-1].rect.W)
				if math.Abs(float64(gap-botComposerGap)) > 1 {
					t.Fatalf("dark=%v %s: %s to %s is %.2f, want %.1f: %+v",
						dark, state.name, row[i-1].name, row[i].name, gap, botComposerGap, row)
				}
			}
		}
	}
}

// TestComposerAlignmentShots draws the two composers in the empty and the
// three-line draft, in both appearances, and saves the cropped composer of
// each into build/composer-alignment-shots. It writes into the repository, so
// it runs only when JIJM_SHOTS=1.
func TestComposerAlignmentShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the composer alignment screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), "build", "composer-alignment-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	chat, chatTT, _ := composerChatFixture(t)
	bot, botTT, _ := composerBotFixture(t)
	for _, dark := range []bool{false, true} {
		appearance := "light"
		if dark {
			appearance = "dark"
		}
		for _, page := range []struct {
			name string
			a    *App
			tt   *ui.Tester
		}{{"chat", chat, chatTT}, {"bot", bot, botTT}} {
			for _, state := range composerDrafts() {
				if state.name != "empty" && state.name != "three" {
					continue
				}
				draft := state.name
				if draft == "three" {
					draft = "multiline"
				}
				page.a.draft, page.a.orchWorking = state.draft, false
				page.tt.SetDark(dark)
				page.tt.Frame()
				box := requireSidebarRect(t, page.tt, "composer")
				area := ui.Rect{X: box.X - 8, Y: box.Y - 8, W: box.W + 16, H: box.H + 16}
				saveComposerShot(t, filepath.Join(dir, page.name+"-"+draft+"-"+appearance+".png"), page.tt, area)
			}
		}
	}
}

// saveComposerShot writes the part of the frame inside area, in device
// pixels, as a PNG, and reports its size.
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
