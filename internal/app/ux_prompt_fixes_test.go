package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

func permissionRequest(requestID int, tool, input string) claude.Message {
	return claude.Message{
		Type: "permission_request", RequestID: requestID, ToolName: tool,
		Input: json.RawMessage(input),
	}
}

func TestOrchHeaderShowsAWaitingPromptInsteadOfTheSpinner(t *testing.T) {
	a, chat, tt := composerFixture(t)
	chat.orchWorking = true
	a.mirrorActive(chat)
	tt.Frame()
	if _, ok := tt.Find("orch needs you"); ok {
		t.Fatal("no prompt waited, yet the header asked for an answer")
	}
	a.onClaudeFor(chat, permissionRequest(1, "Bash", `{"command":"make"}`))
	tt.Frame()
	if _, ok := tt.Find("orch needs you"); !ok {
		t.Fatalf("a pending permission did not mark the header: %q", tt.Texts())
	}
	// A question uses the help glyph but the same waiting state.
	chat.items = nil
	chat.touchItems()
	a.onClaudeFor(chat, claude.Message{
		Type: "question_request", RequestID: 2, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	tt.Frame()
	if _, ok := tt.Find("orch needs you"); !ok {
		t.Fatal("a pending question did not mark the header")
	}
	if item, ok := firstPendingPrompt(chat); !ok || len(item.Questions) == 0 {
		t.Fatalf("header state and prompt list disagree: %+v", item)
	}
}

func TestBackgroundPromptNotifiesWithTheChatTitle(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	waiting := a.active()
	waiting.meta.Title = "fix auth"
	background := newChatState("nightly", "")
	a.chats = append(a.chats, background)
	a.selectChat(background.meta.ID)
	a.onClaudeFor(waiting, permissionRequest(1, "Bash", `{"command":"make"}`))
	notificationPost(t, posted)
	_, shown := fake.snapshot()
	if len(shown) != 1 || !strings.Contains(shown[0].Body, "fix auth") ||
		!strings.Contains(shown[0].Body, "Bash") {
		t.Fatalf("background permission notification: %+v", shown)
	}
	if shown[0].ID != notificationID(notificationTarget{Chat: waiting.meta.ID}) {
		t.Fatalf("notification lost its chat: %+v", shown[0])
	}
	if len(a.notices) == 0 || !strings.Contains(a.notices[len(a.notices)-1].text, "fix auth") {
		t.Fatalf("the toast did not name the chat: %+v", a.notices)
	}

	// In the foreground a prompt stays on screen; no system notification.
	a.windowActive = func() bool { return true }
	a.onClaudeFor(waiting, claude.Message{
		Type: "question_request", RequestID: 2, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	noNotificationPost(t, posted)
	_, shown = fake.snapshot()
	if len(shown) != 1 {
		t.Fatalf("a foreground prompt notified: %+v", shown)
	}
}

func TestPendingPromptShortcutsSettleOneCardPerPress(t *testing.T) {
	a, chat, tt := composerFixture(t)
	session := &permissionSession{decisions: make(chan permissionDecisionCall, 4)}
	chat.orch = session
	a.mirrorActive(chat)
	a.onClaudeFor(chat, permissionRequest(1, "Bash", `{"command":"one"}`))
	a.onClaudeFor(chat, permissionRequest(2, "Read", `{"file_path":"a.go"}`))
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyY)
	call := waitPermissionDecision(t, session.decisions)
	if call.requestID != 1 || !call.allow {
		t.Fatalf("Cmd+Y answered %+v", call)
	}
	if chat.items[0].PermissionState != permissionAllowed ||
		chat.items[1].PermissionState != permissionPending {
		t.Fatalf("one press settled more than one card: %+v", chat.items)
	}

	chats := len(a.chats)
	tt.Key(ui.Cmd, ui.KeyN)
	call = waitPermissionDecision(t, session.decisions)
	if call.requestID != 2 || call.allow {
		t.Fatalf("Cmd+N answered %+v", call)
	}
	if chat.items[1].PermissionState != permissionDenied {
		t.Fatalf("deny did not settle the second card: %+v", chat.items[1])
	}
	if len(a.chats) != chats {
		t.Fatalf("Cmd+N started a chat while denying: %d -> %d", chats, len(a.chats))
	}
	select {
	case extra := <-session.decisions:
		t.Fatalf("a press answered a settled card again: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestPendingPromptStripSitsAboveTheComposerAndActs(t *testing.T) {
	a, chat, tt := composerFixture(t)
	session := &permissionSession{decisions: make(chan permissionDecisionCall, 2)}
	chat.orch = session
	a.mirrorActive(chat)
	a.onClaudeFor(chat, permissionRequest(7, "Bash", `{"command":"rm -rf build"}`))
	tt.Frame()
	strip, ok := tt.Find("pending prompt")
	composer, okComposer := tt.Find("composer")
	if !ok || !okComposer || strip.Y+strip.H > composer.Y {
		t.Fatalf("strip %+v is not directly above composer %+v", strip, composer)
	}
	if !tt.HasText("Bash") || !tt.HasText("rm -rf build") || !tt.HasText("允许") || !tt.HasText("拒绝") {
		t.Fatalf("strip content missing: %q", tt.Texts())
	}
	if err := tt.Click("pending permission allow"); err != nil {
		t.Fatal(err)
	}
	call := waitPermissionDecision(t, session.decisions)
	if call.requestID != 7 || !call.allow {
		t.Fatalf("strip allow answered %+v", call)
	}
	tt.Frame()
	if _, ok := tt.Find("pending prompt"); ok {
		t.Fatal("the strip survived a settled prompt")
	}
}

func TestPendingQuestionShortcutWaitsForCompositionAndAnswers(t *testing.T) {
	a, chat, tt := composerFixture(t)
	session := &questionSession{answers: make(chan questionAnswerCall, 2)}
	chat.orch = session
	a.mirrorActive(chat)
	a.onClaudeFor(chat, claude.Message{
		Type: "question_request", RequestID: 5, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	tt.Frame()
	cardID := chat.items[0].ID
	if err := tt.Click(fmt.Sprintf("question option %s A", cardID)); err != nil {
		t.Fatal(err)
	}
	other := fmt.Sprintf("question other %s 0", cardID)
	if err := tt.Click(other); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused(other) {
		t.Fatal("the free-text field did not take the keyboard")
	}
	tt.Compose("ni", 2)
	tt.Frame()
	if !chat.composer.questionComposing {
		t.Fatal("an in-flight composition was not tracked")
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	select {
	case call := <-session.answers:
		t.Fatalf("Cmd+Enter answered during composition: %+v", call)
	case <-time.After(50 * time.Millisecond):
	}

	// Ending the composition lets the same shortcut submit.
	tt.Compose("", 0)
	tt.Frame()
	if chat.composer.questionComposing {
		t.Fatal("composition end left the guard set")
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	call := waitQuestionAnswer(t, session.answers)
	if call.requestID != 5 || call.answers["Pick one?"] != "A" {
		t.Fatalf("Cmd+Enter answered %+v", call)
	}
}

func TestComposerFocusFollowsChatSwitchAndSettledPrompt(t *testing.T) {
	a, chat, tt := composerFixture(t)
	second := newChatState("chat 2", "")
	a.chats = append(a.chats, second)
	session := &questionSession{answers: make(chan questionAnswerCall, 1)}
	chat.orch = session
	a.mirrorActive(chat)
	a.onClaudeFor(chat, claude.Message{
		Type: "question_request", RequestID: 3, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	tt.Frame()
	other := fmt.Sprintf("question other %s 0", chat.items[0].ID)
	if err := tt.Click(other); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused(other) {
		t.Fatal("the free-text field did not take the keyboard")
	}

	a.selectChat(second.meta.ID)
	tt.Frame()
	if !tt.Focused("message") {
		t.Fatalf("a chat switch did not hand the keyboard back: %q", tt.Texts())
	}

	// Answering the prompt settles it and returns the keyboard too.
	a.selectChat(chat.meta.ID)
	tt.Frame()
	if err := tt.Click(other); err != nil {
		t.Fatal(err)
	}
	tt.Type("custom")
	tt.Key(ui.Cmd, ui.KeyEnter)
	waitQuestionAnswer(t, session.answers)
	tt.Frame()
	if !tt.Focused("message") {
		t.Fatalf("a settled prompt did not hand the keyboard back: %q", tt.Texts())
	}
}

func TestComposerSendReadinessDrivesEnterAndTheButton(t *testing.T) {
	a, chat, tt := composerFixture(t)
	a.draft = "hello"
	tt.Frame()
	ready, note := a.composerSendReady(chat)
	if ready || note == "" {
		t.Fatalf("no run context reported ready: %v %q", ready, note)
	}
	if _, ok := tt.Find("send unavailable"); !ok {
		t.Fatalf("the reason for the disabled send is not shown: %q", tt.Texts())
	}
	_ = tt.Click("send")
	if len(chat.items) != 0 || len(chat.pending) != 0 {
		t.Fatalf("the disabled button delivered a turn: %+v", chat.items)
	}
	if err := tt.Click("message"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if len(chat.items) != 0 || len(chat.pending) != 0 {
		t.Fatalf("Enter delivered without a run context: %+v pending=%+v", chat.items, chat.pending)
	}
	// The notice becomes a toast on the frame the key press settles.
	if !tt.HasText(note) {
		t.Fatalf("Enter did not explain the refusal %q: %q", note, tt.Texts())
	}

	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		return nil, errors.New("stub start")
	}
	a.runCtx = context.Background()
	tt.Frame()
	ready, note = a.composerSendReady(chat)
	if !ready || !strings.Contains(note, "启动") {
		t.Fatalf("a startable sidecar reported %v %q", ready, note)
	}
	tt.Key(0, ui.KeyEnter)
	if len(chat.items) != 1 || chat.items[0].Text != "hello" || len(chat.pending) != 1 {
		t.Fatalf("Enter did not queue for the starting sidecar: %+v pending=%+v", chat.items, chat.pending)
	}

	// A live sidecar is ready without any start note.
	chat.pending, chat.sending = nil, false
	chat.orch = &fakeOrch{}
	a.mirrorActive(chat)
	if ready, note := a.composerSendReady(chat); !ready || note != "" {
		t.Fatalf("a live sidecar reported %v %q", ready, note)
	}
}

func TestComposerStopRefusesWithoutALiveSidecar(t *testing.T) {
	a, chat, tt := composerFixture(t)
	chat.orchWorking = true
	a.mirrorActive(chat)
	tt.Frame()
	if _, ok := tt.Find("stop"); !ok {
		t.Fatalf("stop control missing while working: %q", tt.Texts())
	}
	if ready, tip := a.composerStopReady(chat); ready || tip == "" {
		t.Fatalf("stop without a sidecar reported %v %q", ready, tip)
	}
	chat.orch = &fakeOrch{}
	a.mirrorActive(chat)
	tt.Frame()
	if ready, tip := a.composerStopReady(chat); !ready || tip == "" {
		t.Fatalf("stop with a live sidecar reported %v %q", ready, tip)
	}
}

func TestPermissionCardShowsTheWholeInput(t *testing.T) {
	command := "echo first\necho second\n" + strings.Repeat("payload ", 90) + "TAIL"
	detail := permissionInputDetail("Bash", json.RawMessage(`{"command":`+quoteJSON(command)+`}`))
	if !strings.Contains(detail, "\n") {
		t.Fatalf("line structure was collapsed: %q", detail)
	}
	if !strings.HasSuffix(detail, "TAIL") {
		t.Fatalf("the input was truncated before its end: %d runes", len([]rune(detail)))
	}

	a, chat, tt := composerFixture(t)
	a.onClaudeFor(chat, permissionRequest(8, "Bash", `{"command":`+quoteJSON(command)+`}`))
	tt.Frame()
	box, ok := tt.Find("permission input")
	if !ok || box.W <= 0 || box.H <= 0 {
		t.Fatalf("permission input block missing: %+v %q", box, tt.Texts())
	}
	tt.Move(box.X+box.W/2, box.Y+box.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("TAIL") {
		t.Fatal("the tooltip did not carry the full input")
	}
}

func quoteJSON(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

func TestPermissionPaletteExplainsModesAndMarksTheResolvedMode(t *testing.T) {
	_, chat, tt := composerFixture(t)
	// A legacy chat stores no mode; dontAsk is what actually runs.
	chat.meta.Mode = ""
	tt.Frame()
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	for _, value := range permissionModeChoices {
		if !tt.HasText(permissionModeDescription(value)) {
			t.Fatalf("description for %q missing: %q", value, tt.Texts())
		}
	}
	row, ok := tt.Find("chat permission dontAsk")
	if !ok {
		t.Fatalf("dontAsk row missing: %q", tt.Texts())
	}
	current, ok := tt.Find("permission current")
	if !ok {
		t.Fatalf("no mode marked current: %q", tt.Texts())
	}
	cx, cy := current.X+current.W/2, current.Y+current.H/2
	if cx < row.X || cx > row.X+row.W || cy < row.Y || cy > row.Y+row.H {
		t.Fatalf("current marker %+v is outside the dontAsk row %+v", current, row)
	}
}

func TestUndeliveredMessageResendsItsExactTextAndImages(t *testing.T) {
	a, chat, tt := composerFixture(t)
	orch := &fakeOrch{turns: make(chan string, 1), images: make(chan []claude.Image, 1)}
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	chat.orch = orch
	img := ChatImage{Name: "a.png", MediaType: "image/png", Data: []byte("png-bytes")}
	chat.items = []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "retry me", Images: []ChatImage{img}, Undelivered: true}}
	chat.touchItems()
	a.mirrorActive(chat)
	tt.Frame()
	if !tt.HasText("未送达") || !tt.HasText("重发") {
		t.Fatalf("undelivered row has no recovery: %q", tt.Texts())
	}
	if err := tt.Click("resend message"); err != nil {
		t.Fatal(err)
	}
	waitTurn(t, orch.turns, "retry me")
	images := <-orch.images
	if len(images) != 1 || string(images[0].Data) != "png-bytes" {
		t.Fatalf("resend lost the images: %+v", images)
	}
	waitCallback(t, posted)
	if chat.items[0].Undelivered {
		t.Fatal("a delivered retry kept the undelivered mark")
	}
	if len(chat.items) != 1 {
		t.Fatalf("the retry added a duplicate row: %+v", chat.items)
	}
}

func TestUndeliveredMessageStaysMarkedWhenTheRetryFails(t *testing.T) {
	a, chat, tt := composerFixture(t)
	failed := &failingOrch{err: errors.New("pipe closed")}
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	chat.orch = failed
	chat.items = []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "retry me", Undelivered: true}}
	chat.touchItems()
	a.mirrorActive(chat)
	tt.Frame()
	if err := tt.Click("resend message"); err != nil {
		t.Fatal(err)
	}
	waitCallback(t, posted)
	if !chat.items[0].Undelivered {
		t.Fatal("a failed retry cleared the undelivered mark")
	}
	if len(chat.pending) != 1 || chat.pending[0].id != "msg:1" {
		t.Fatalf("a failed retry was not kept for another try: %+v", chat.pending)
	}
}

type failingOrch struct {
	fakeOrch
	err error
}

func (f *failingOrch) Turn(context.Context, string, ...claude.Image) error { return f.err }

func TestLostAndRemovedRunsKeepTheAttentionCard(t *testing.T) {
	for _, status := range []string{"lost", "removed"} {
		t.Run(status, func(t *testing.T) {
			term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
			a, _, _ := workerTestApp(t, term)
			a.runs[0].Status = status
			a.runs[0].StatusMsg = "连接已断开"
			if got := runDetail(a.runs[0]); got != "连接已断开" {
				t.Fatalf("runDetail(%q) = %q", status, got)
			}
			tt := ui.NewTester(a.View, 1200, 800)
			tt.Frame()
			if _, ok := tt.Find("run card fix-auth"); !ok {
				t.Fatalf("%s run card missing: %q", status, tt.Texts())
			}
			if !tt.HasText("连接已断开") {
				t.Fatalf("%s run hid its status message: %q", status, tt.Texts())
			}
		})
	}
}
