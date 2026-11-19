package app

import (
	"strings"
	"testing"
)

func TestChatTextLinksInlineCodeOnly(t *testing.T) {
	refs := chatTextLinks("`https://example.com/docs` and `http://host.test/a?b=1`")
	if len(refs) != 2 || refs[0].url != "https://example.com/docs" || refs[1].url != "http://host.test/a?b=1" {
		t.Fatalf("refs %+v", refs)
	}
	if !strings.Contains(refs[0].label, "example.com/docs") {
		t.Fatalf("label %q", refs[0].label)
	}
}

// A bare URL in prose is a GFM autolink the body already opens; it must not
// also grow a chip, so only inline code is mined.
func TestChatTextLinksSkipBodyAutolinksAndOtherSchemes(t *testing.T) {
	for _, text := range []string{
		"see https://example.com/docs for the page",
		"[docs](https://example.com/docs)",
		"`mailto:x@example.com`",
		"`file:///tmp/a`",
		"`javascript:alert(1)`",
		"`example.com/docs`",
		"`https://`",
		"`ftp://example.com/a`",
	} {
		if refs := chatTextLinks(text); len(refs) != 0 {
			t.Fatalf("%q chipped: %+v", text, refs)
		}
	}
}

func TestChatTextLinksDedupeCapAndLength(t *testing.T) {
	if refs := chatTextLinks("`https://example.com/a` `https://example.com/a`"); len(refs) != 1 {
		t.Fatalf("dupes: %+v", refs)
	}
	var doc strings.Builder
	for i := 0; i < 9; i++ {
		doc.WriteString("`https://example.com/" + string(rune('a'+i)) + "` ")
	}
	if refs := chatTextLinks(doc.String()); len(refs) != 6 {
		t.Fatalf("cap: %d refs", len(refs))
	}
	long := "https://example.com/" + strings.Repeat("x", chatLinkTextLimit)
	if refs := chatTextLinks("`" + long + "`"); len(refs) != 0 {
		t.Fatalf("long url chipped: %d", len(refs))
	}
}

func TestChatLinkChipClickOpensBuiltInBrowser(t *testing.T) {
	a, tt, _ := chatFileFixture(t, "see `https://example.com/docs`")
	tt.Frame()
	label := "chat link https://example.com/docs"
	if !tt.HasText(label) {
		t.Fatalf("no link chip: %q", tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	if a.browser.address != "https://example.com/docs" {
		t.Fatalf("browser address = %q", a.browser.address)
	}
	if a.inspector.tab != inspectorBrowser {
		t.Fatalf("browser panel did not open: %+v", a.inspector)
	}
	if len(tt.OpenedURLs()) != 0 {
		t.Fatalf("link left the app: %v", tt.OpenedURLs())
	}
}

func TestChatLinkChipCopyMenu(t *testing.T) {
	a, tt, _ := chatFileFixture(t, "see `https://example.com/docs`")
	tt.Frame()
	if err := tt.RightClick("chat link https://example.com/docs"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("复制链接"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != "https://example.com/docs" {
		t.Fatalf("clipboard = %q", got)
	}
	if a.browser.address != "" {
		t.Fatalf("copy opened the browser: %q", a.browser.address)
	}
}

// A bot chat draws no link chips, the same role rule the file rows keep.
func TestChatLinkChipsSkipBotChat(t *testing.T) {
	bot := newChatState("Bot", "p1")
	bot.meta.Role = ChatRoleBot
	if refs := chatAssistantLinks(bot, "`https://example.com/docs`"); len(refs) != 0 {
		t.Fatalf("bot links: %+v", refs)
	}
	user := newChatState("me", "p1")
	if refs := chatAssistantLinks(user, "`https://example.com/docs`"); len(refs) != 1 {
		t.Fatalf("user links: %+v", refs)
	}
	a, tt, _ := chatFileFixture(t, "plain body")
	a.active().meta.Role = ChatRoleBot
	a.active().items[0].Text = "see `https://example.com/docs`"
	tt.Frame()
	if tt.HasText("chat link ") {
		t.Fatalf("bot chat drew a link chip: %q", tt.Texts())
	}
}
