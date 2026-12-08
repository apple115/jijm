package app

import (
	"strings"
	"testing"
)

func TestParseChatRefDest(t *testing.T) {
	cases := []struct {
		dest string
		want chatRefTarget
		ok   bool
	}{
		{"jijm://chat/8dea3ed6", chatRefTarget{Chat: "8dea3ed6"}, true},
		{"jijm://chat/8dea3ed6/", chatRefTarget{Chat: "8dea3ed6"}, true},
		{"jijm://chat/8dea3ed6/message/doc:u1", chatRefTarget{Chat: "8dea3ed6", Item: "doc:u1"}, true},
		{"jijm://chat/8dea3ed6/message/doc%3Au1", chatRefTarget{Chat: "8dea3ed6", Item: "doc:u1"}, true},
		{"jijm://chat/deadbee1/message/doc:u1", chatRefTarget{Chat: "deadbee1", Item: "doc:u1"}, true},
		{"jijm://chat/8DEA3ED6", chatRefTarget{}, false},
		{"jijm://chat/8dea3ed", chatRefTarget{}, false},
		{"jijm://chat/8dea3ed6/message/", chatRefTarget{}, false},
		{"jijm://chat/8dea3ed6/other/doc:u1", chatRefTarget{}, false},
		{"https://chat/8dea3ed6", chatRefTarget{}, false},
		{"jijm://chats/8dea3ed6", chatRefTarget{}, false},
		{"jijm:chat/8dea3ed6", chatRefTarget{}, false},
	}
	for _, tc := range cases {
		got, ok := parseChatRefDest(tc.dest)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseChatRefDest(%q) = %+v, %v; want %+v, %v", tc.dest, got, ok, tc.want, tc.ok)
		}
	}
}

func TestHasChatRefToken(t *testing.T) {
	if hasChatRefToken("nothing to see here") {
		t.Fatal("plain prose has a chat reference")
	}
	if !hasChatRefToken("see 8dea3ed6 now") {
		t.Fatal("a bare chat id is not a candidate")
	}
	if !hasChatRefToken("see JIJM://CHAT/8dea3ed6 now") {
		t.Fatal("a chat URI is not a candidate")
	}
	if hasChatRefToken("0123456789abcdef") {
		t.Fatal("a 16-hex run is not an 8-hex candidate")
	}
}

func TestChatRefsLinkedCodeSpanAndBareID(t *testing.T) {
	known := func(id string) bool { return id == "8dea3ed6" }
	cases := []struct{ name, src, want string }{
		{"code span", "see `8dea3ed6` now", "see [`8dea3ed6`](jijm://chat/8dea3ed6) now"},
		{"bare id", "see 8dea3ed6 now", "see [8dea3ed6](jijm://chat/8dea3ed6) now"},
		{"chinese parens", "（8dea3ed6）。", "（[8dea3ed6](jijm://chat/8dea3ed6)）。"},
		{"colon", "见 8dea3ed6: 这个", "见 [8dea3ed6](jijm://chat/8dea3ed6): 这个"},
		{"unknown in code", "see `deadbee1` now", "see `deadbee1` now"},
		{"unknown bare", "see deadbee1 now", "see deadbee1 now"},
		{"dead explicit link", "[deadbee1](jijm://chat/deadbee1)", "deadbee1"},
		{"live explicit link", "[去这里](jijm://chat/8dea3ed6)", "[去这里](jijm://chat/8dea3ed6)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatRefsLinked(tc.src, known); got != tc.want {
				t.Fatalf("chatRefsLinked(%q) = %q, want %q", tc.src, got, tc.want)
			}
		})
	}
}

func TestChatRefsLinkedSkipsFencedCodeAndLinkDest(t *testing.T) {
	known := func(id string) bool { return id == "8dea3ed6" }
	src := "```\n8dea3ed6\n```\n\n    indented 8dea3ed6\n\n[8dea3ed6](https://example.com/8dea3ed6)\n\n[docs](jijm://chat/8dea3ed6)\n"
	if got := chatRefsLinked(src, known); got != src {
		t.Fatalf("chatRefsLinked rewrote literal or existing links:\n%q\nwant\n%q", got, src)
	}
}

func TestChatRefsLinkedBoundaries(t *testing.T) {
	known := func(id string) bool {
		return id == "8dea3ed6" || id == "01234567" || id == "20261129"
	}
	for _, src := range []string{
		"0123456789abcdef",
		"0123456789abcdef",
		"8dea3ed6-1234-5678-9abc-def012345678",
		"8dea3ed6.json",
		"8dea3ed6.tar.gz",
		"report_8dea3ed6.md",
		"2026-11-29",
		"2026/11/29",
		"https://example.com/8dea3ed6",
		"x8dea3ed6",
		"8dea3ed6x",
		"8dea3ed6:8080",
	} {
		if got := chatRefsLinked(src, known); got != src {
			t.Errorf("chatRefsLinked(%q) = %q, want unchanged", src, got)
		}
	}
}

func TestChatRefsLinkedBareURI(t *testing.T) {
	known := func(id string) bool { return id == "a83c5d84" }
	cases := []struct{ src, want string }{
		{
			"see jijm://chat/a83c5d84 now",
			"see [jijm://chat/a83c5d84](jijm://chat/a83c5d84) now",
		},
		{
			"see jijm://chat/a83c5d84/message/doc:u1 now",
			"see [jijm://chat/a83c5d84/message/doc:u1](jijm://chat/a83c5d84/message/doc:u1) now",
		},
		{
			"see jijm://chat/a83c5d84.",
			"see [jijm://chat/a83c5d84](jijm://chat/a83c5d84).",
		},
		{
			"(jijm://chat/a83c5d84)",
			"([jijm://chat/a83c5d84](jijm://chat/a83c5d84))",
		},
		{
			"JIJM://CHAT/a83c5d84",
			"[JIJM://CHAT/a83c5d84](jijm://chat/a83c5d84)",
		},
		{
			"see jijm://chat/deadbee1 now",
			"see jijm://chat/deadbee1 now",
		},
		{
			"jijm://chat/a83c5d84/other/thing",
			"jijm://chat/a83c5d84/other/thing",
		},
		{
			"jijm://chat/a83c5d84/message/doc%3Au1",
			"[jijm://chat/a83c5d84/message/doc%3Au1](jijm://chat/a83c5d84/message/doc:u1)",
		},
		{
			"jijm://chat/a83c5d84/message/doc%2Fu1",
			"jijm://chat/a83c5d84/message/doc%2Fu1",
		},
	}
	for _, tc := range cases {
		if got := chatRefsLinked(tc.src, known); got != tc.want {
			t.Errorf("chatRefsLinked(%q) = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestChatRefsLinkedStructuralBlocks(t *testing.T) {
	known := func(id string) bool { return id == "8dea3ed6" }
	src := "# 8dea3ed6\n\n> 8dea3ed6\n\n- 8dea3ed6\n\n| a |\n| --- |\n| 8dea3ed6 |\n"
	want := "[8dea3ed6](jijm://chat/8dea3ed6)"
	if got := chatRefsLinked(src, known); strings.Count(got, want) != 4 {
		t.Fatalf("chatRefsLinked linked %d of 4 structural references: %q", strings.Count(got, want), got)
	}
}

func TestChatRefMarkdownResolvesChats(t *testing.T) {
	a := New("")
	chat := newChatState("目标", "")
	chat.meta.ID = "8dea3ed6"
	a.chats = append(a.chats, chat)
	got := a.chatRefMarkdown("see `8dea3ed6` and `deadbee1`")
	want := "see [`8dea3ed6`](jijm://chat/8dea3ed6) and `deadbee1`"
	if got != want {
		t.Fatalf("chatRefMarkdown = %q, want %q", got, want)
	}
}

func TestChatRefMarkdownCacheRevalidates(t *testing.T) {
	a := New("")
	if got := a.chatRefMarkdown("`8dea3ed6`"); got != "`8dea3ed6`" {
		t.Fatalf("unresolved id = %q", got)
	}
	chat := newChatState("目标", "")
	chat.meta.ID = "8dea3ed6"
	a.chats = append(a.chats, chat)
	want := "[`8dea3ed6`](jijm://chat/8dea3ed6)"
	if got := a.chatRefMarkdown("`8dea3ed6`"); got != want {
		t.Fatalf("cache kept a stale answer: %q, want %q", got, want)
	}
}

func BenchmarkChatRefMarkdown(b *testing.B) {
	a := New("")
	chat := newChatState("目标", "")
	chat.meta.ID = "8dea3ed6"
	a.chats = append(a.chats, chat)
	text := strings.Repeat("见 `8dea3ed6` 和 jijm://chat/8dea3ed6。", 400)
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		a.chatRefMarkdown(text)
	}
}

func TestChatRefRowMatchesCitationShapes(t *testing.T) {
	cases := []struct {
		name string
		row  chatRow
		item string
		want bool
	}{
		{"document row", chatRow{item: ChatItem{ID: "doc:abc", DocID: "abc"}}, "doc:abc", true},
		{"live row", chatRow{item: ChatItem{ID: "as:3", DocID: "abc"}}, "doc:abc", true},
		{"remote row", chatRow{item: ChatItem{ID: "remote:abc", DocID: "abc"}}, "doc:abc", true},
		{"bare entry", chatRow{item: ChatItem{ID: "as:3", DocID: "abc"}}, "abc", true},
		{"process tool", chatRow{process: []ChatItem{{ID: "tool:t1", DocID: "abc"}}}, "doc:abc", true},
		{"miss", chatRow{item: ChatItem{ID: "as:3", DocID: "abc"}}, "doc:zzz", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatRefRowMatches(tc.row, tc.item); got != tc.want {
				t.Fatalf("chatRefRowMatches(%+v, %q) = %v, want %v", tc.row, tc.item, got, tc.want)
			}
		})
	}
}
