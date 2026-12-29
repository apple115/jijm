package app

import (
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestMobileBotPhoneQuietShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the quiet phone bot screenshots")
	}
	a := NewMobile()
	a.projects = []Project{{ID: "p1", Name: "Alpha", Bots: []Bot{{ID: "b1", ProjectID: "p1", Name: "Ops"}}}}
	bot := newChatState("Ops", "p1")
	bot.meta.Role = ChatRoleBot
	bot.meta.BotID = "b1"
	now := time.Now()
	bot.items = []ChatItem{
		{ID: "q-user-1", Kind: ChatUser, Text: "看板差不多了，今天这几件事帮我盯一下：构建挂了、两个 Worker 还在跑。", Time: now.Add(-4 * time.Minute)},
		{ID: "q-asst-1", Kind: ChatAssistant, Text: "盯着了。构建那条不是 flaky，是夏令时切换那天少算了一小时。", Time: now.Add(-3 * time.Minute)},
		{ID: "q-tool-1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./internal/app", ToolDone: true, ToolOK: true, Time: now.Add(-2 * time.Minute)},
		{ID: "q-asst-2", Kind: ChatAssistant, Text: "两个 Worker 都在正常推进，没有卡住的。要我直接修的话说一声。", Time: now.Add(-time.Minute)},
	}
	bot.touchItems()
	a.chats = []*chatState{bot}
	a.activeChatID = bot.meta.ID
	a.loadActiveMirror(bot)
	a.phonePush(phoneRoute{kind: phoneRouteBot, projectID: "p1"})
	a.publishUI()
	a.publishChatRows()
	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.SetScale(shotScale)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("没有卡住的") || !tt.HasText("盯一下") {
		t.Fatalf("quiet phone transcript did not draw its messages: %q", tt.Texts())
	}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		tt.Frame()
		name := "/tmp/jijm-quiet-bot-phone-light.png"
		if dark {
			name = "/tmp/jijm-quiet-bot-phone-dark.png"
		}
		f, err := os.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s %s", name, tt.Image().Bounds())
	}
}

func TestMobileBotPhoneIsQuiet(t *testing.T) {
	a, bot, tt := mobileBotFixture(t)
	now := time.Now()
	bot.items = []ChatItem{
		{ID: "q-user-1", Kind: ChatUser, Text: "盯一下构建", Time: now.Add(-3 * time.Minute)},
		{ID: "q-asst-1", Kind: ChatAssistant, Text: "构建不是 flaky，日志看下面。", Time: now.Add(-2 * time.Minute)},
		{ID: "q-tool-1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./...", ToolDone: true, ToolOK: true, Time: now.Add(-time.Minute)},
	}
	bot.touchItems()
	a.loadActiveMirror(bot)
	a.publishUI()
	tt.Frame()

	for _, label := range []string{"bot.tab.0", "bot.tab.1", "bot.tab.2", "bot.tab.3", "bot composer container", "bot composer plus"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("quiet phone bot page is missing %q; texts %q", label, tt.Texts())
		}
	}
	for _, label := range []string{"bot time q-user-1", "bot time q-asst-1", "bot launch row"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("loud element %q still drawn on the phone bot page; texts %q", label, tt.Texts())
		}
	}
	if !tt.HasText("Alpha") {
		t.Fatalf("header should name the project; texts %q", tt.Texts())
	}
	if _, ok := tt.Find("bot bubble incoming q-asst-1"); ok {
		t.Fatalf("phone assistant text must be frameless, not a bubble; texts %q", tt.Texts())
	}
	for _, label := range []string{"bot composer attach image", "bot composer attach file"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("%q must hide behind the + menu on the phone; texts %q", label, tt.Texts())
		}
	}
	if err := tt.Click("bot composer plus"); err != nil {
		t.Fatalf("open + menu: %v", err)
	}
	tt.Frame()
	for _, text := range []string{"Add image", "Add file", "New worker"} {
		found := false
		for _, got := range tt.Texts() {
			if got == text {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("+ menu is missing %q; texts %q", text, tt.Texts())
		}
	}
	if err := tt.Click("bot.tab.1"); err != nil {
		t.Fatalf("click board tab: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("bot board card"); !ok {
		t.Fatalf("board tab must still open the board; texts %q", tt.Texts())
	}
	if err := tt.Click("bot.tab.0"); err != nil {
		t.Fatalf("click chat tab: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("bot composer container"); !ok {
		t.Fatalf("chat tab must restore the composer; texts %q", tt.Texts())
	}
}

func TestBotComposerTailLabelsStayOnTheSurface(t *testing.T) {
	labels := botComposerTailLabels(true)
	if len(labels) != 2 || labels[0] != "Claude Code" || labels[1] != "高" {
		t.Fatalf("botComposerTailLabels(true) = %q", labels)
	}
	if got := botComposerTailLabels(false); len(got) != 0 {
		t.Fatalf("botComposerTailLabels(false) = %q, want none", got)
	}
	if !botQuietTabKeepsLabel("对话") {
		t.Fatal("botQuietTabKeepsLabel lost its tab label")
	}
}

func TestMobileBotQuietKeepsDesktopBubbles(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	now := time.Now()
	bot.items = []ChatItem{
		{ID: "d-user-1", Kind: ChatUser, Text: "看一眼", Time: now.Add(-2 * time.Minute)},
		{ID: "d-asst-1", Kind: ChatAssistant, Text: "好，我在看。", Time: now.Add(-time.Minute)},
	}
	bot.touchItems()
	a.loadActiveMirror(bot)
	tt.Frame()

	if _, ok := tt.Find("bot bubble incoming d-asst-1"); !ok {
		t.Fatalf("desktop keeps the incoming bubble; texts %q", tt.Texts())
	}
	if _, ok := tt.Find("bot bubble outgoing d-user-1"); !ok {
		t.Fatalf("desktop keeps the outgoing bubble; texts %q", tt.Texts())
	}
	for _, label := range []string{"bot time d-user-1", "bot time d-asst-1", "bot launch row"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("desktop keeps %q; texts %q", label, tt.Texts())
		}
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "Launch") || !tt.HasText("New worker") {
		t.Fatalf("desktop keeps the launch row; texts %q", tt.Texts())
	}
}
