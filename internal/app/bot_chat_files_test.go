package app

import (
	"strings"
	"testing"
)

// botFileText is the shape that used to grow a file list under a bot bubble:
// inline code naming a branch, a version and an app bundle. None of the three
// is a document the person can open, so a bot row draws no file lines for it.
const botFileText = "分支 `origin/master`，版本 `v0.1.1-preview.2`，路径 `/Applications/jijm.app`。"

func fileRowLabels(texts []string) []string {
	var out []string
	for _, text := range texts {
		if strings.HasPrefix(text, "chat file ") {
			out = append(out, text)
		}
	}
	return out
}

// TestBotChatDrawsNoFileRows pins the bot conversation: its assistant bubble
// keeps the words and the pictures but never the file lines, and a new bot row
// derives no file chips at all, so nothing meaningless reaches the document.
func TestBotChatDrawsNoFileRows(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	bot.items = nil
	bot.touchItems()
	a.appendAssistant("as:bot-files", botFileText)
	tt.Frame()

	if len(bot.items) != 1 || bot.items[0].Kind != ChatAssistant {
		t.Fatalf("bot row missing: %+v", bot.items)
	}
	item := bot.items[0]
	if len(item.Files) != 0 {
		t.Fatalf("bot row kept file chips: %+v", item.Files)
	}
	if rows := fileRowLabels(tt.Texts()); len(rows) != 0 {
		t.Fatalf("bot bubble drew file rows: %v", rows)
	}
	// The fix removes the file lines, not the bubble or its words.
	if !tt.HasText("bot bubble incoming " + item.ID) {
		t.Fatalf("bot bubble missing: %q", tt.Texts())
	}
	if !tt.HasText("origin/master") || !tt.HasText("/Applications/jijm.app") {
		t.Fatalf("bot words missing: %q", tt.Texts())
	}
}

// TestBotChatStreamedUpdateKeepsNoFileChips covers the update path: a streamed
// bot reply that grows to include a path-shaped token still derives no chips.
func TestBotChatStreamedUpdateKeepsNoFileChips(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	bot.items = nil
	bot.touchItems()
	a.appendAssistant("as:bot-stream", "先说一句。")
	a.appendAssistant("as:bot-stream", botFileText)
	tt.Frame()

	if len(bot.items) != 1 {
		t.Fatalf("streamed bot reply became %d rows", len(bot.items))
	}
	if len(bot.items[0].Files) != 0 {
		t.Fatalf("streamed bot row kept file chips: %+v", bot.items[0].Files)
	}
	if rows := fileRowLabels(tt.Texts()); len(rows) != 0 {
		t.Fatalf("streamed bot bubble drew file rows: %v", rows)
	}
}

// TestUserChatStillDrawsFileRowsForInlineCode keeps the ordinary conversation
// unchanged: the same words in a person's chat still chip a path-like inline
// code reference and draw its row.
func TestUserChatStillDrawsFileRowsForInlineCode(t *testing.T) {
	a, tt, _ := chatFileFixture(t, botFileText)
	tt.Frame()

	if refs := a.active().items[0].Files; len(refs) == 0 || refs[0].Path != "origin/master" {
		t.Fatalf("user chat lost its file chips: %+v", refs)
	}
	rows := fileRowLabels(tt.Texts())
	if len(rows) == 0 || !tt.HasText("origin/master") {
		t.Fatalf("user chat lost its file rows: %q", tt.Texts())
	}
	found := false
	for _, row := range rows {
		if row == "chat file origin/master" {
			found = true
		}
	}
	if !found {
		t.Fatalf("user chat file row for origin/master missing: %v", rows)
	}
}
