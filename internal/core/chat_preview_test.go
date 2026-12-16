package core

import "testing"

func TestChatPreviewReturnsPlainTextForMarkdown(t *testing.T) {
	items := []ChatItem{
		{Kind: ChatAssistant, Text: "old message"},
		{Kind: ChatAssistant, Text: "已查清楚，**这次的问题与 `kickplayer` 无关**，原因是缓存未刷新。"},
	}
	const want = "已查清楚，这次的问题与 kickplayer 无关，原因是缓存未刷新。"
	if got := ChatPreview(items); got != want {
		t.Fatalf("ChatPreview = %q, want %q", got, want)
	}
	if items[1].Text != "已查清楚，**这次的问题与 `kickplayer` 无关**，原因是缓存未刷新。" {
		t.Fatalf("ChatPreview mutated the stored item text: %q", items[1].Text)
	}
}

func TestChatPreviewSkipsMarkdownOnlyMessages(t *testing.T) {
	items := []ChatItem{
		{Kind: ChatAssistant, Text: "**上一条正文**"},
		{Kind: ChatAssistant, Text: "---\n\n```\n```"},
	}
	if got, want := ChatPreview(items), "上一条正文"; got != want {
		t.Fatalf("ChatPreview = %q, want %q", got, want)
	}
}

func TestChatPreviewMarkdownCases(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"emphasis", "**bold** and _italic_ and ~~gone~~", "bold and italic and gone"},
		{"intraword underscores", "snake_case_name stays", "snake_case_name stays"},
		{"unordered list marker", "2 * 3 * 4", "2 * 3 * 4"},
		{"inline code protects markers", "use `**not bold**` now", "use **not bold** now"},
		{"code span padding", "run `` `code` `` today", "run `code` today"},
		{"link", "see [the docs](https://example.com/a_(b)) now", "see the docs now"},
		{"reference link", "see [the docs][ref] now", "see the docs now"},
		{"image", "![截图](shot.png) caption", "截图 caption"},
		{"autolink", "open <https://example.com> now", "open https://example.com now"},
		{"html tags", "<b>hi</b> there", "hi there"},
		{"escaped marker", `\*literal\*`, "*literal*"},
		{"heading", "## 结论 ##\n详细内容", "结论"},
		{"quote", "> **重点**", "重点"},
		{"unordered bullet", "- **one** item", "one item"},
		{"checked task", "- [x] done", "done"},
		{"ordered bullet", "12. first item", "first item"},
		{"rule then text", "---\n**next**", "next"},
		{"fence keeps code literal", "```go\nfmt.Println(\"*raw*\")\n```", "fmt.Println(\"*raw*\")"},
		{"table row", "| Name | Value |\n|---|---|", "Name Value"},
		{"link definition skipped", "[ref]: https://example.com\nbody", "body"},
		{"crlf and blanks", "\r\n\r\n  **first**  \r\nsecond", "first"},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatPreviewText(tc.text); got != tc.want {
				t.Fatalf("chatPreviewText(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestChatPreviewCapsAt120Runes(t *testing.T) {
	long := ""
	for i := 0; i < 130; i++ {
		long += "字"
	}
	got := []rune(chatPreviewText(long))
	if len(got) != 120 {
		t.Fatalf("preview length = %d runes, want 120", len(got))
	}
}
