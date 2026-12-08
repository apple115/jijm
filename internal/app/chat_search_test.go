package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func searchItems() []ChatItem {
	return []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "Alpha one"},
		{ID: "t1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "grep alpha file.txt", ToolDone: true, ToolOK: true},
		{ID: "a1", Kind: ChatAssistant, Text: "alpha two"},
		{ID: "u2", Kind: ChatUser, Text: "beta"},
	}
}

func openSearch(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Advance(220 * time.Millisecond)
	if !a.chatSearch.open {
		t.Fatalf("Cmd+F did not open the chat search")
	}
	if !tt.Focused("chat search") {
		t.Fatalf("the search input did not take the keyboard: %q", tt.Texts())
	}
}

func TestChatSearchMatchesTextCaseChineseAndToolDetail(t *testing.T) {
	rows := chatRows([]ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "Hello 世界"},
		{ID: "a1", Kind: ChatAssistant, Text: "The WORLD turns"},
		{ID: "n1", Kind: ChatNotice, Text: "中文通知"},
		{ID: "t1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "cat 文件.txt"},
		{ID: "r1", Kind: ChatRun, RunID: "run-alpha"},
	})
	cases := []struct {
		query string
		want  int
	}{
		{"hello", 1},
		{"world", 1},
		{"中文", 1},
		{"通知", 1},
		{"文件", 1},
		{"bash", 0},      // the tool name is not searched, its detail is
		{"run-alpha", 0}, // a run card holds no conversation text
		{"absent", 0},
	}
	for _, tc := range cases {
		got := chatSearchMatches(rows, strings.ToLower(tc.query))
		if len(got) != tc.want {
			t.Errorf("%q: %d matches %+v, want %d", tc.query, len(got), got, tc.want)
		}
	}
}

func TestChatSearchMatchesFoldedToolGroups(t *testing.T) {
	// Two tools fold into one row keyed by the first; its detail still
	// makes the whole row a match.
	rows := chatRows([]ChatItem{
		{ID: "t1", Kind: ChatTool, ToolDetail: "first", ToolDone: true, ToolOK: true},
		{ID: "t2", Kind: ChatTool, ToolDetail: "grep needle here", ToolDone: true, ToolOK: true},
		{ID: "u1", Kind: ChatUser, Text: "between"},
		{ID: "t3", Kind: ChatTool, ToolDetail: "third", ToolDone: true, ToolOK: true},
	})
	if len(rows) != 3 || len(rows[0].process) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	got := chatSearchMatches(rows, "needle")
	if len(got) != 1 || got[0].row != 0 || got[0].key != "t1" {
		t.Fatalf("matches %+v", got)
	}
}

func TestChatSearchBarCountsAndWraps(t *testing.T) {
	a := New("")
	a.chat = searchItems()
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	openSearch(t, a, tt)
	if a.chatSearch.count() != "" {
		t.Fatalf("an empty query must hide the count: %q", a.chatSearch.count())
	}
	if tt.HasText("0/0") {
		t.Fatalf("an empty query showed a count: %q", tt.Texts())
	}

	tt.Type("alpha")
	if a.chatSearch.query != "alpha" {
		t.Fatalf("query %q", a.chatSearch.query)
	}
	if len(a.chatSearch.matches) != 3 {
		t.Fatalf("matches %+v", a.chatSearch.matches)
	}
	if !tt.HasText("1/3") {
		t.Fatalf("missing 1/3 in %q", tt.Texts())
	}

	if err := tt.Click("next match"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("2/3") {
		t.Fatalf("next did not reach 2/3: %q", tt.Texts())
	}
	if err := tt.Click("next match"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("3/3") {
		t.Fatalf("next did not reach 3/3: %q", tt.Texts())
	}
	if err := tt.Click("next match"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("1/3") {
		t.Fatalf("next did not wrap to 1/3: %q", tt.Texts())
	}
	if err := tt.Click("previous match"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("3/3") {
		t.Fatalf("previous did not wrap to 3/3: %q", tt.Texts())
	}
}

func TestChatSearchNavClicksKeepTheQueryFocused(t *testing.T) {
	for _, tc := range []struct {
		label string
		want  int // the cursor after the one click, from alpha's first match
	}{
		{"next match", 1},
		{"previous match", 2},
	} {
		t.Run(tc.label, func(t *testing.T) {
			a := New("")
			a.chat = searchItems()
			tt := ui.NewTester(a.View, float32(1100), float32(720))

			openSearch(t, a, tt)
			tt.Type("alpha")
			if a.chatSearch.cursor != 0 {
				t.Fatalf("typing did not start at the first match: cursor %d", a.chatSearch.cursor)
			}
			if err := tt.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			if a.chatSearch.cursor != tc.want {
				t.Fatalf("the click did not step exactly once: cursor %d, want %d", a.chatSearch.cursor, tc.want)
			}
			// The button was clicked, but the keyboard belongs to the query.
			if !tt.Focused("chat search") {
				t.Fatalf("the click kept the keyboard on the button: %q", tt.Texts())
			}
			// Enter steps once from the input, it does not re-fire the button.
			tt.Key(0, ui.KeyEnter)
			if want := (tc.want + 1) % 3; a.chatSearch.cursor != want {
				t.Fatalf("Enter stepped by more than one: cursor %d, want %d", a.chatSearch.cursor, want)
			}
			// Typing edits the query instead of reaching the button.
			tt.Type("x")
			if a.chatSearch.query != "alphax" {
				t.Fatalf("typing did not edit the query: %q", a.chatSearch.query)
			}
			if !tt.Focused("chat search") {
				t.Fatalf("the query lost the keyboard while typing: %q", tt.Texts())
			}
			// Esc from the query still closes the bar and refocuses the composer.
			tt.Key(0, ui.KeyEscape)
			if a.chatSearch.open {
				t.Fatal("Esc left the search open")
			}
			if !tt.Focused("message") {
				t.Fatalf("Esc did not give the composer the keyboard: %q", tt.Texts())
			}
		})
	}
}

func TestChatSearchShowsZeroForNoResults(t *testing.T) {
	a := New("")
	a.chat = searchItems()
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	openSearch(t, a, tt)
	tt.Type("nothing-matches")
	if len(a.chatSearch.matches) != 0 {
		t.Fatalf("matches %+v", a.chatSearch.matches)
	}
	if !tt.HasText("0/0") {
		t.Fatalf("missing the 0/0 empty state: %q", tt.Texts())
	}
}

func TestChatSearchEscClosesAndRestoresComposerFocus(t *testing.T) {
	a := New("")
	a.chat = searchItems()
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	openSearch(t, a, tt)
	tt.Type("alpha")
	if err := tt.Click("next match"); err != nil {
		t.Fatal(err)
	}
	// The click hands the keyboard back to the query, which handles Esc.
	tt.Key(0, ui.KeyEscape)
	if a.chatSearch.open {
		t.Fatal("Esc left the search open")
	}
	if !tt.Focused("message") {
		t.Fatalf("Esc did not give the composer the keyboard: %q", tt.Texts())
	}
	if tt.HasText("0/0") || tt.HasText("1/3") {
		t.Fatalf("the count survived the close: %q", tt.Texts())
	}
}

func TestChatSearchKeepsTheChosenMatchWhenRowsChange(t *testing.T) {
	a := New("")
	a.chat = searchItems()
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	openSearch(t, a, tt)
	tt.Type("alpha")
	if err := tt.Click("next match"); err != nil {
		t.Fatal(err)
	}
	if a.chatSearch.cursor != 1 {
		t.Fatalf("cursor %d", a.chatSearch.cursor)
	}

	// A replayed message lands before the chosen one: the same row stays
	// chosen, now one place later.
	a.chat = append([]ChatItem{
		{ID: "u0", Kind: ChatUser, Text: "alpha zero"},
	}, a.chat...)
	tt.Frame()
	if len(a.chatSearch.matches) != 4 {
		t.Fatalf("matches %+v", a.chatSearch.matches)
	}
	if a.chatSearch.cursor != 2 {
		t.Fatalf("selection did not follow its row: cursor %d", a.chatSearch.cursor)
	}
	if !tt.HasText("3/4") {
		t.Fatalf("missing 3/4 in %q", tt.Texts())
	}
}

func TestChatSearchRecomputesAcrossChatsAndRemembersEach(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "first", "second")
	chats[0].items = []ChatItem{
		{ID: "first-u1", Kind: ChatUser, Text: "alpha one"},
		{ID: "first-u2", Kind: ChatUser, Text: "alpha two"},
	}
	chats[1].items = []ChatItem{
		{ID: "second-u1", Kind: ChatUser, Text: "alpha three"},
		{ID: "second-u2", Kind: ChatUser, Text: "unrelated"},
	}
	a.loadActiveMirror(chats[0])
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	openSearch(t, a, tt)
	tt.Type("alpha")
	if err := tt.Click("next match"); err != nil {
		t.Fatal(err)
	}
	if a.chatSearch.cursor != 1 {
		t.Fatalf("cursor %d", a.chatSearch.cursor)
	}

	a.selectChat(chats[1].meta.ID)
	tt.Frame()
	if a.chatSearch.query != "alpha" {
		t.Fatalf("the query did not survive the switch: %q", a.chatSearch.query)
	}
	if len(a.chatSearch.matches) != 1 || a.chatSearch.cursor != 0 {
		t.Fatalf("matches %+v cursor %d", a.chatSearch.matches, a.chatSearch.cursor)
	}
	if !tt.HasText("1/1") {
		t.Fatalf("missing 1/1 in %q", tt.Texts())
	}

	// Coming back restores the match chosen in that chat, not its first.
	a.selectChat(chats[0].meta.ID)
	tt.Frame()
	if a.chatSearch.cursor != 1 {
		t.Fatalf("the remembered selection was lost: cursor %d", a.chatSearch.cursor)
	}
	if !tt.HasText("2/2") {
		t.Fatalf("missing 2/2 in %q", tt.Texts())
	}
}

func TestChatSearchBarIsIconsOnly(t *testing.T) {
	a := New("")
	a.chat = searchItems()
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	openSearch(t, a, tt)
	if !tt.HasText("chat search") {
		t.Fatalf("the search input is missing: %q", tt.Texts())
	}
	for _, label := range []string{"previous match", "next match", "close search"} {
		if !tt.HasText(label) {
			t.Errorf("missing the %q glyph", label)
		}
	}
	if tt.HasText("上一个") || tt.HasText("下一个") {
		t.Fatalf("a text button got into the bar: %q", tt.Texts())
	}
}
