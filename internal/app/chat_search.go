package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	jui "jijm/internal/ui"
)

type chatSearchState struct {
	open  bool
	query string

	matches  []chatSearchMatch
	cursor   int
	selected map[string]string

	lastQuery string
	lastChat  string

	docSeq     int
	docQuery   string
	docChat    string
	docMatches []core.ChatInThreadMatch

	focus           bool
	restoreComposer bool

	focusSeq int
}

type chatSearchMatch struct {
	row      int
	docIndex int
	docID    string
	key      string
}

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

func (a *App) openChatSearch() {
	a.chatSearch.open = true
	a.chatSearch.focus = true
	a.chatSearch.focusSeq++
	a.chatSearch.restoreComposer = false
	a.publishUI()
}

func (a *App) closeChatSearch() {
	s := &a.chatSearch
	if !s.open {
		return
	}
	s.open = false
	s.focus = false
	s.matches = s.matches[:0]
	s.docMatches = nil
	s.docQuery = ""
	s.docChat = ""
	s.docSeq++
	s.cursor = -1
	s.lastQuery = ""
	s.restoreComposer = true
	a.publishUI()
}

func (a *App) scrollToChatSearchMatch(m chatSearchMatch) {
	if m.row >= 0 {
		if a.chatList != nil {
			a.chatList.ScrollTo(a.chatListIndexForRow(m.row), style.Center)
		}
		return
	}
	if m.docIndex < 0 {
		return
	}
	chatID := a.activeChatID
	wantDocID := m.docID
	a.loadChatThroughIndex(chatID, m.docIndex, func() {
		if a.activeChatID != chatID {
			return
		}
		rows, _ := a.activeChatRowsAndKeys()
		a.refreshChatSearch(rows)
		for i, row := range rows {
			if chatRefRowMatches(row, wantDocID) {
				if a.chatList != nil {
					a.chatList.ScrollTo(a.chatListIndexForRow(i), style.Center)
				}
				break
			}
		}
		a.publishUI()
	})
}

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
	a.scrollToChatSearchMatch(s.matches[s.cursor])
}

func chatSearchMatches(rows []chatRow, query string) []chatSearchMatch {
	var out []chatSearchMatch
	for i, row := range rows {
		if !chatRowMatches(row, query) {
			continue
		}
		docID := row.item.DocID
		if docID == "" && len(row.process) > 0 {
			docID = row.process[0].DocID
		}
		out = append(out, chatSearchMatch{row: i, docIndex: -1, docID: docID, key: row.key()})
	}
	return out
}

func mergeDocSearchMatches(c *chatState, docHits []core.ChatInThreadMatch, loaded []chatSearchMatch) []chatSearchMatch {
	if c == nil || !c.docHasMoreBefore || len(docHits) == 0 {
		return loaded
	}
	loadedDocIDs := make(map[string]bool, len(c.items))
	for _, it := range c.items {
		if it.DocID != "" {
			loadedDocIDs[it.DocID] = true
		}
	}
	var older []chatSearchMatch
	for _, hit := range docHits {
		if hit.Index >= c.docLoadedStart {
			continue
		}
		if hit.DocID != "" && loadedDocIDs[hit.DocID] {
			continue
		}
		key := docRowPrefix + hit.DocID
		if hit.DocID == "" {
			key = fmt.Sprintf("doc-idx:%d", hit.Index)
		}
		older = append(older, chatSearchMatch{
			row:      -1,
			docIndex: hit.Index,
			docID:    hit.DocID,
			key:      key,
		})
	}
	if len(older) == 0 {
		return loaded
	}
	out := make([]chatSearchMatch, 0, len(older)+len(loaded))
	out = append(out, older...)
	out = append(out, loaded...)
	return out
}

func chatRowMatches(row chatRow, query string) bool {
	if len(row.process) > 0 {
		for _, step := range row.process {
			switch step.Kind {
			case ChatAssistant:
				if containsFold(step.Text, query) {
					return true
				}
			case ChatTool:
				if containsFold(step.ToolDetail, query) {
					return true
				}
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

func (a *App) refreshChatSearch(rows []chatRow) {
	s := &a.chatSearch
	if !s.open {
		return
	}
	query := strings.ToLower(strings.TrimSpace(s.query))
	chatChanged := a.activeChatID != s.lastChat
	if query == "" {
		s.matches = s.matches[:0]
		s.docMatches = nil
		s.docQuery = ""
		s.docChat = ""
		s.docSeq++
		s.cursor = -1
		s.lastQuery = ""
		s.lastChat = a.activeChatID
		return
	}
	queryChanged := query != s.lastQuery
	previous := s.cursor
	c := a.active()
	if a.localDocs != nil && c != nil && c.docHasMoreBefore && (s.docQuery != query || s.docChat != a.activeChatID) {
		s.docSeq++
		seq := s.docSeq
		chatID := a.activeChatID
		s.docQuery = query
		s.docChat = chatID
		s.docMatches = nil
		service := a.localDocs
		go func() {
			hits, err := service.SearchChatItemsInChat(chatID, query, 200)
			if err != nil {
				return
			}
			a.submit(func() {
				if !a.chatSearch.open || a.chatSearch.docSeq != seq || a.activeChatID != chatID {
					return
				}
				a.chatSearch.docMatches = hits
				curRows, _ := a.activeChatRowsAndKeys()
				a.refreshChatSearch(curRows)
				a.publishUI()
			})
		}()
	}
	loaded := chatSearchMatches(rows, query)
	var docHits []core.ChatInThreadMatch
	if s.docQuery == query && s.docChat == a.activeChatID {
		docHits = s.docMatches
	}
	matches := mergeDocSearchMatches(c, docHits, loaded)
	s.matches = matches
	s.lastQuery = query
	s.lastChat = a.activeChatID
	if len(matches) == 0 {
		s.cursor = -1
		return
	}
	if queryChanged {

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
	if (queryChanged || chatChanged) && matches[s.cursor].row >= 0 && a.chatList != nil {
		a.chatList.ScrollTo(a.chatListIndexForRow(matches[s.cursor].row), style.Center)
	}
}

func (a *App) chatSearchBar(rows []chatRow) {
	s := &a.chatSearch

	barRight := float32(16)
	bar := ui.Row().Style(style.Gap(jui.Space8), style.Height(jui.ChatSearchBarHeight), style.Padding(jui.Space8, barRight, jui.Space8, jui.Space16), style.Align(style.Center), style.BorderColor(style.Palette.
		Border), style.BorderWidth(0, 0, 0.5, 0),
		style.Enter(style.Opacity(0)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
	bar.Children(func() {
		ui.Icon(iconSearch).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted)).Tooltip("Search chat")
		query := a.bindString(&s.query)

		refresh := func() {
			s.query = query.Peek()
			rows, _ := a.activeChatRowsAndKeys()
			a.refreshChatSearch(rows)
			a.publishUI()
		}
		input := ui.TextInput(query).
			OnChange(refresh).
			OnTextKey(func(k ui.TextKey) bool {
				switch k.Key {
				case ui.KeyEscape:
					a.closeChatSearch()
					return true
				case ui.KeyEnter:
					a.chatSearchStep(1)
					a.publishUI()
					return true
				}
				return false
			}).
			Label("chat search")
		in := input.Style(style.Grow(1))
		in.AutoFocus()
		a.refreshChatSearch(rows)
		count := sel(a, func() string { return s.count() })
		ui.Text(func() string { return count.Get() }).Style(style.FontSize(textSize(textCode, 0)), style.Font("monospace"), style.TextColor(style.Palette.TextMuted)).
			Hidden(func() bool { return count.Get() == "" })
		none := sel(a, func() bool { return len(s.matches) == 0 })
		ui.Dynamic(func() {
			disabled := none.Get()

			step := func(delta int) {
				a.chatSearchStep(delta)
				in.Focus()
				a.publishUI()
			}
			jui.IconButton(jui.IconUp, "previous match", "上一个匹配", disabled,
				func() { step(-1) })
			jui.IconButton(jui.IconDown, "next match", "下一个匹配", disabled,
				func() { step(1) })
			jui.IconButton(jui.IconEsc, "close search", "关闭搜索", false, a.closeChatSearch)
		})
		focusSeq := sel(a, func() int { return s.focusSeq })
		ui.Watch(focusSeq.Get, func(seq, prev int) {
			if seq != prev {
				in.Focus()
			}
		})

		ui.WatchFunc(a.chatRows.Get, func(next, _ []chatRow) {
			if !a.chatSearch.open {
				return
			}
			a.refreshChatSearch(next)
			a.publishUI()
		}, nil)
	})
	bar.OverlayShortcut(0, ui.KeyEscape, func() {
		a.closeChatSearch()
	})
}
