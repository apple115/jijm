package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// chatSearchState is the in-conversation find bar (Cmd+F). The query is
// bound to its input; matches are the list rows of the active chat that
// hold it. The rows come from the chat's memo until an item changes, but
// the matches are still recomputed each frame because the query is typed
// between frames.
type chatSearchState struct {
	open  bool
	query string

	// matches are the rows the query hits and cursor the chosen one.
	// selected remembers each chat's chosen row key, so a recompute — a
	// new tool call or a switch away and back — keeps that match chosen
	// while the row still exists.
	matches  []chatSearchMatch
	cursor   int
	selected map[string]string

	// lastQuery and lastChat tell typing from a row change. A new query
	// starts at its first match; rows changing keeps the chosen match.
	lastQuery string
	lastChat  string

	// focus asks the input to take the keyboard, restoreComposer asks the
	// composer to take it back after the bar closes.
	focus           bool
	restoreComposer bool
}

type chatSearchMatch struct {
	row int
	key string
}

// count is the bar's n/m, empty while the query is empty so an empty bar
// shows no counter at all. No match reads 0/0.
func (s *chatSearchState) count() string {
	if strings.TrimSpace(s.query) == "" {
		return ""
	}
	n := 0
	if s.cursor >= 0 && s.cursor < len(s.matches) {
		n = s.cursor + 1
	}
	return fmt.Sprintf("%d/%d", n, len(s.matches))
}

// openChatSearch shows the bar and gives its input the keyboard. Opening
// again keeps the query and refocuses the input.
func (a *App) openChatSearch() {
	a.chatSearch.open = true
	a.chatSearch.focus = true
	a.chatSearch.restoreComposer = false
}

// closeChatSearch hides the bar and hands the keyboard back to the
// composer. The query is kept for the next Cmd+F; the matches are dropped
// and recomputed when the bar opens again.
func (a *App) closeChatSearch() {
	s := &a.chatSearch
	if !s.open {
		return
	}
	s.open = false
	s.focus = false
	s.matches = s.matches[:0]
	s.cursor = -1
	s.lastQuery = ""
	s.restoreComposer = true
}

// chatSearchStep chooses the next or previous match, wrapping at either
// end, and scrolls the conversation to it.
func (a *App) chatSearchStep(delta int) {
	s := &a.chatSearch
	n := len(s.matches)
	if n == 0 {
		return
	}
	switch {
	case s.cursor < 0:
		if delta < 0 {
			s.cursor = n - 1
		} else {
			s.cursor = 0
		}
	default:
		s.cursor = (s.cursor + delta + n) % n
	}
	if s.selected == nil {
		s.selected = make(map[string]string)
	}
	s.selected[a.activeChatID] = s.matches[s.cursor].key
	a.chatList.ScrollTo(s.matches[s.cursor].row, ui.Center)
}

// chatSearchMatches returns the rows whose text holds query, already
// lowercased. A folded group matches when any of its calls does: the
// ToolDetail is what the conversation shows of a tool call.
func chatSearchMatches(rows []chatRow, query string) []chatSearchMatch {
	var out []chatSearchMatch
	for i, row := range rows {
		if !chatRowMatches(row, query) {
			continue
		}
		out = append(out, chatSearchMatch{row: i, key: row.key()})
	}
	return out
}

func chatRowMatches(row chatRow, query string) bool {
	if len(row.tools) > 0 {
		for _, tool := range row.tools {
			if containsFold(tool.ToolDetail, query) {
				return true
			}
		}
		return false
	}
	switch row.item.Kind {
	case ChatUser, ChatAssistant, ChatNotice:
		return containsFold(row.item.Text, query)
	case ChatTool:
		return containsFold(row.item.ToolDetail, query)
	}
	return false
}

func containsFold(text, lowerQuery string) bool {
	return strings.Contains(strings.ToLower(text), lowerQuery)
}

// refreshChatSearch recomputes the matches for the rows this frame draws.
// Typing a new query chooses its first match and scrolls to it. When only
// the rows or the chat changed, the chosen row stays chosen if it is still
// a match; otherwise the cursor keeps its place as far as the new list
// allows. Switching chats also scrolls to the chosen match.
func (a *App) refreshChatSearch(rows []chatRow) {
	s := &a.chatSearch
	if !s.open {
		return
	}
	query := strings.ToLower(strings.TrimSpace(s.query))
	chatChanged := a.activeChatID != s.lastChat
	if query == "" {
		s.matches = s.matches[:0]
		s.cursor = -1
		s.lastQuery = ""
		s.lastChat = a.activeChatID
		return
	}
	queryChanged := query != s.lastQuery
	previous := s.cursor
	matches := chatSearchMatches(rows, query)
	s.matches = matches
	s.lastQuery = query
	s.lastChat = a.activeChatID
	if len(matches) == 0 {
		s.cursor = -1
		return
	}
	if queryChanged {
		// A new query starts at its first match in every chat; a stored
		// row from the old query would pick an arbitrary one to land on.
		clear(s.selected)
		s.cursor = 0
	} else {
		s.cursor = -1
		if key := s.selected[a.activeChatID]; key != "" {
			for i, m := range matches {
				if m.key == key {
					s.cursor = i
					break
				}
			}
		}
		if s.cursor < 0 {
			s.cursor = previous
			if s.cursor < 0 {
				s.cursor = 0
			}
			if s.cursor >= len(matches) {
				s.cursor = len(matches) - 1
			}
		}
	}
	if s.selected == nil {
		s.selected = make(map[string]string)
	}
	s.selected[a.activeChatID] = matches[s.cursor].key
	if queryChanged || chatChanged {
		a.chatList.ScrollTo(matches[s.cursor].row, ui.Center)
	}
}

// chatSearchBar is the find bar under the chat header: the query, its
// n/m, previous and next, and close. Esc closes it from wherever the
// focus is.
func (a *App) chatSearchBar(c *ui.Context, rows []chatRow) {
	t := c.Theme()
	s := &a.chatSearch
	// The bar's controls stop left of the floating tool card, which sits over
	// the thread's top-right corner: its inset, its width and one gap.
	barRight := toolRailInset + toolRailWidth + 8
	if a.git.open && !a.inspector.docked {
		barRight = toolRailInset + toolCardWidth + 8
	}
	bar := ui.Row(c).Gap(6).Height(chatSearchBarHeight).Padding(6, barRight, 6, 16).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border)
	bar.Children(func() {
		ui.Icon(c, iconSearch).FontSize(11).TextColor(t.TextMuted).Tooltip("聊天内搜索")
		in := ui.TextInput(c, &s.query).Label("chat search").Grow(1)
		// The composer is built after the bar and its AutoFocus may claim
		// the first frame the bar appears, so keep asking until the input
		// actually holds the keyboard.
		if s.focus {
			if in.Focused() {
				s.focus = false
			} else {
				in.Focus()
			}
		}
		// The input has taken what was typed by now, so this frame's
		// counter and matches already see it.
		a.refreshChatSearch(rows)
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				a.closeChatSearch()
				return true
			case ui.KeyEnter:
				a.chatSearchStep(1)
				return true
			}
			return false
		})
		if count := s.count(); count != "" {
			ui.Text(c, count).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted)
		}
		none := len(s.matches) == 0
		// The click leaves the keyboard on the button it pressed; hand it
		// back to the query so typing keeps editing the search.
		step := func(delta int) {
			a.chatSearchStep(delta)
			s.focus = true
		}
		iconButton(c, iconUp, "previous match", "上一个匹配", none,
			func() { step(-1) })
		iconButton(c, iconDown, "next match", "下一个匹配", none,
			func() { step(1) })
		iconButton(c, iconEsc, "close search", "关闭搜索", false, a.closeChatSearch)
	})
	if bar.OverlayShortcut(0, ui.KeyEscape) {
		a.closeChatSearch()
	}
}
