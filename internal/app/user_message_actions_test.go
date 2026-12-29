package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
)

func newUserMessageActionsFixture(t *testing.T, items []ChatItem) (*App, *chatState, *ui.Tester) {
	t.Helper()
	a := New("")
	chat := &chatState{
		meta:  Chat{ID: "c-actions", Title: "Actions"},
		items: append([]ChatItem(nil), items...),
	}
	chat.touchItems()
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)

	view := func() {
		a.applyTheme()
		ui.Column().Style(s.Width(680), s.Padding(20), s.Gap(12)).Children(func() {
			for _, item := range chat.items {
				a.userMessage(item)
			}
			a.composer()
		})
	}
	tt := ui.NewTester(view, 900, 1200)
	tt.Frame()
	return a, chat, tt
}

func TestUserMessageCopyFullTextEvenWhenFolded(t *testing.T) {
	full := strings.Repeat("line_"+strings.Repeat("a", 120)+"\n", 14)
	item := ChatItem{ID: "u-copy", Kind: ChatUser, Text: full, Time: time.Now().Add(-2 * time.Minute)}
	_, _, tt := newUserMessageActionsFixture(t, []ChatItem{item})

	if !tt.HasText("展开全文") {
		t.Fatalf("expected long message to start folded: %q", tt.Texts())
	}
	if err := tt.Hover("user turn"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("copy user message u-copy"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != full {
		t.Fatalf("clipboard len = %d, want full text len = %d", len(got), len(full))
	}
}

func TestUserMessageImageOnlyHidesTextActions(t *testing.T) {
	item := ChatItem{
		ID:     "u-img-only",
		Kind:   ChatUser,
		Text:   "",
		Images: []ChatImage{{Name: "pic.png"}},
		Time:   time.Now(),
	}
	_, _, tt := newUserMessageActionsFixture(t, []ChatItem{item})

	if _, ok := tt.Find("copy user message u-img-only"); ok {
		t.Fatal("image-only message should not render copy button")
	}
	if _, ok := tt.Find("rewrite user message u-img-only"); ok {
		t.Fatal("image-only message should not render rewrite button")
	}
}

func TestUserMessageRewriteEmptyDraftAndIdempotent(t *testing.T) {
	item := ChatItem{ID: "u-rw-1", Kind: ChatUser, Text: "original prompt text", Time: time.Now()}
	a, chat, tt := newUserMessageActionsFixture(t, []ChatItem{item})

	if err := tt.Hover("user turn"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("rewrite user message u-rw-1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.draft != "original prompt text" || chat.draft != "original prompt text" {
		t.Fatalf("draft = %q / chat.draft = %q, want original prompt text", a.draft, chat.draft)
	}
	if !tt.Focused("message") {
		t.Fatal("composer should be focused after clicking rewrite")
	}
	if chat.composer.hasStashedDraft {
		t.Fatal("empty draft should not create a stashed draft")
	}
	if _, ok := tt.Find("stashed draft banner"); ok {
		t.Fatal("stashed draft banner should not show when draft was empty")
	}

	// Clicking rewrite again on the same message must remain idempotent.
	if err := tt.Click("rewrite user message u-rw-1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.draft != "original prompt text" || chat.composer.hasStashedDraft {
		t.Fatalf("second click mutated draft=%q stashed=%v", a.draft, chat.composer.hasStashedDraft)
	}
}

func TestUserMessageRewriteStashesAndRestoresDraft(t *testing.T) {
	item := ChatItem{ID: "u-rw-2", Kind: ChatUser, Text: "older question", Time: time.Now()}
	a, chat, tt := newUserMessageActionsFixture(t, []ChatItem{item})

	a.draft = "unfinished work in progress"
	chat.draft = a.draft
	a.draftImages = []ChatImage{{Name: "draft.png"}}
	chat.images = a.draftImages
	a.publishUI()
	tt.Frame()

	if err := tt.Hover("user turn"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("rewrite user message u-rw-2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.draft != "older question" || chat.draft != "older question" {
		t.Fatalf("draft = %q, want older question", a.draft)
	}
	if len(a.draftImages) != 0 {
		t.Fatalf("stashed draft images leaked into rewrite: %+v", a.draftImages)
	}
	if !chat.composer.hasStashedDraft {
		t.Fatal("expected previous draft to be stashed")
	}
	if _, ok := tt.Find("stashed draft banner"); !ok {
		t.Fatal("expected stashed draft banner to appear")
	}

	if err := tt.Click("restore stashed draft"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.draft != "unfinished work in progress" || chat.draft != "unfinished work in progress" {
		t.Fatalf("restored draft = %q, want unfinished work in progress", a.draft)
	}
	if len(a.draftImages) != 1 || a.draftImages[0].Name != "draft.png" {
		t.Fatalf("restored draft images = %+v, want draft.png", a.draftImages)
	}
	if chat.composer.hasStashedDraft {
		t.Fatal("stashed draft flag should clear after restore")
	}
	if _, ok := tt.Find("stashed draft banner"); ok {
		t.Fatal("stashed draft banner should hide after restore")
	}
}

func TestUserMessageRewriteClosesBtwAndRestoresStashedAfterSend(t *testing.T) {
	item := ChatItem{
		ID:     "u-rw-3",
		Kind:   ChatUser,
		Text:   "please refactor parser",
		Images: []ChatImage{{Name: "ref.png"}},
		Time:   time.Now(),
	}
	a, chat, tt := newUserMessageActionsFixture(t, []ChatItem{item})
	chat.btw.open = true
	a.draft = "keep this draft"
	chat.draft = a.draft
	a.publishUI()
	tt.Frame()

	if err := tt.Hover("user turn"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("rewrite user message u-rw-3"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if chat.btw.open {
		t.Fatal("rewrite should close /btw so sending goes to main chat")
	}
	if a.draft != "please refactor parser" {
		t.Fatalf("draft = %q, want please refactor parser", a.draft)
	}
	wantNotice := i18n.T("Loaded message text (images and attachments were not included)", "已填入文字（未带入图片或附件）")
	if len(a.notices) == 0 || a.notices[len(a.notices)-1].text != wantNotice {
		t.Fatalf("expected notice %q, got %+v", wantNotice, a.notices)
	}

	// Simulate post-send cleanup + restore.
	a.clearDraft(chat)
	a.restoreStashedDraftAfterSend(chat)
	tt.Frame()
	if a.draft != "keep this draft" || chat.draft != "keep this draft" {
		t.Fatalf("draft after send = %q, want stashed draft restored", a.draft)
	}
	if chat.composer.hasStashedDraft {
		t.Fatal("stashed draft should clear after restoring on send")
	}
}

func TestBotOutgoingCopyAndRewriteActions(t *testing.T) {
	a := New("")
	item := ChatItem{ID: "bot-u-1", Kind: ChatUser, Text: "deploy staging", Time: time.Now()}
	chat := &chatState{
		meta:  Chat{ID: "bot-c-1", Title: "Bot", Role: ChatRoleBot},
		items: []ChatItem{item},
	}
	chat.touchItems()
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)

	tt := ui.NewTester(a.View, 1100, 800)
	tt.Frame()

	if err := tt.Hover("bot bubble outgoing bot-u-1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("copy user message bot-u-1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "deploy staging" {
		t.Fatalf("bot clipboard = %q, want deploy staging", got)
	}

	if err := tt.Click("rewrite user message bot-u-1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.draft != "deploy staging" || chat.draft != "deploy staging" {
		t.Fatalf("bot draft = %q, want deploy staging", a.draft)
	}
}

func TestUserMessageActionsShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write user message action screenshots")
	}
	now := time.Now()
	items := []ChatItem{
		{ID: "u-shot-1", Kind: ChatUser, Text: "帮我看一下这个复制和编辑重发按钮在 hover 下的视觉效果", Time: now.Add(-3 * time.Minute)},
	}
	a, chat, tt := newUserMessageActionsFixture(t, items)
	tt.SetScale(shotScale)
	a.draft = "刚才正在写的一半草稿..."
	chat.draft = a.draft
	a.publishUI()
	tt.Frame()

	dir := filepath.Join(shotRepoRoot(t), "build", "user-message-actions-shots")
	saveShot(t, filepath.Join(dir, "rest.png"), tt)

	if err := tt.Hover("user turn"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(200 * time.Millisecond)
	saveShot(t, filepath.Join(dir, "hover.png"), tt)

	if err := tt.Click("rewrite user message u-shot-1"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(200 * time.Millisecond)
	saveShot(t, filepath.Join(dir, "stashed.png"), tt)
}
