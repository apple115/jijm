package app

import (
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
)

const chatNavigationLimit = 40

type chatNavigationAnchor struct {
	key string
	row int
	tip string
}

// Only the active frame's rows are retained. The row memo changes on replay
// or streaming updates; a chat ID also scopes message IDs such as msg:1.
type chatNavigationState struct {
	chatID  string
	rows    []chatRow
	anchors []chatNavigationAnchor
}

func (a *App) chatNavigationAnchors(rows []chatRow) []chatNavigationAnchor {
	s := &a.chatNavigation
	if s.chatID == a.activeChatID && len(s.rows) == len(rows) &&
		(len(rows) == 0 || &s.rows[0] == &rows[0]) {
		return s.anchors
	}
	s.chatID, s.rows = a.activeChatID, rows
	s.anchors = navigationAnchors(rows)
	return s.anchors
}

func navigationAnchors(rows []chatRow) []chatNavigationAnchor {
	var anchors []chatNavigationAnchor
	seen := make(map[string]bool)
	for i, row := range rows {
		item := row.item
		if len(row.tools) != 0 || item.Kind != ChatUser || item.ID == "" {
			continue
		}
		// A parked wait is the supervisor waking the chat, not a person's
		// turn; it gets no navigation mark and no raw protocol in its tip.
		if _, ok := chatParkedEventOf(item.Text); ok {
			continue
		}
		text := navigationQuestion(item.Text)
		if text == "" && len(item.Images) == 0 {
			continue
		}
		// A replay can give one user message several text blocks. Its UUID
		// identifies the turn; the first actual question supplies the row ID.
		turn := item.ID
		if strings.HasPrefix(turn, historyUserPrefix) {
			if at := strings.LastIndexByte(turn, ':'); at >= len(historyUserPrefix) {
				if _, err := strconv.Atoi(turn[at+1:]); err == nil {
					turn = turn[:at]
				}
			}
		}
		if seen[turn] {
			continue
		}
		seen[turn] = true
		if text == "" {
			text = item.Images[0].Name
		}
		anchors = append(anchors, chatNavigationAnchor{key: item.ID, row: i, tip: navigationPreview(text)})
	}
	return anchors
}

// Transcript-injected wrappers are not questions. Keep an actual question
// following them, and leave quoted tags inside a person's prose alone.
func navigationQuestion(text string) string {
	text = strings.TrimSpace(text)
	for strings.HasPrefix(text, "<") {
		end := strings.IndexByte(text, '>')
		if end < 0 {
			break
		}
		tag := strings.Fields(text[1:end])
		if len(tag) == 0 {
			break
		}
		switch tag[0] {
		case "system-reminder", "local-command-caveat", "local-command-stdout", "local-command-stderr",
			"command-name", "command-message", "command-args", "task-notification", "teammate-message",
			"user_instructions", "environment_context", "available-deferred-tools", "turn_aborted":
			close := "</" + tag[0] + ">"
			at := strings.Index(text[end+1:], close)
			if at < 0 {
				return ""
			}
			text = strings.TrimSpace(text[end+1+at+len(close):])
		default:
			return text
		}
	}
	return text
}

func navigationPreview(text string) string {
	var out []rune
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			space = len(out) > 0
			continue
		}
		if len(out) >= 72 {
			return string(out) + "…"
		}
		if space {
			out = append(out, ' ')
			space = false
		}
		out = append(out, r)
	}
	return string(out)
}

func currentNavigationAnchor(anchors []chatNavigationAnchor, first, last int, atEnd bool) int {
	if len(anchors) == 0 || last < first {
		return -1
	}
	if atEnd {
		return len(anchors) - 1
	}
	return max(0, sort.Search(len(anchors), func(i int) bool { return anchors[i].row > first })-1)
}

// Long histories keep a bounded window around the current turn plus both
// ends. Clicking toward either edge reveals the adjacent turns as well.
func navigationWindow(count, current int) []int {
	if count <= chatNavigationLimit {
		out := make([]int, count)
		for i := range out {
			out[i] = i
		}
		return out
	}
	middle := chatNavigationLimit - 2
	start := min(max(1, current-middle/2), count-1-middle)
	out := make([]int, 0, chatNavigationLimit)
	out = append(out, 0)
	for i := start; i < start+middle; i++ {
		out = append(out, i)
	}
	return append(out, count-1)
}

func (a *App) jumpChatNavigation(chatID, key string) {
	if chatID != a.activeChatID {
		return
	}
	rows, _ := a.activeChatRowsAndKeys()
	for _, anchor := range a.chatNavigationAnchors(rows) {
		if anchor.key == key {
			a.chatList.ScrollTo(anchor.row, ui.Start)
			return
		}
	}
}

// An absolute child of the List stays in its viewport. Wheel events still
// bubble to that same List; no second scroller or pixel-to-row estimate.
func (a *App) chatNavigationView(c *ui.Context, anchors []chatNavigationAnchor) {
	if len(anchors) < 2 {
		return
	}
	t := c.Theme()
	first, last := a.chatList.Visible()
	current := currentNavigationAnchor(anchors, first, last, a.chatList.AtEnd())
	chatID := a.activeChatID
	// The ruler shares the floating tool card's column and continues right
	// under it, so the two read as one stack at the thread's right edge. It
	// lives inside the list, whose top is the search bar's bottom when that
	// bar is open.
	top := toolRailInset + toolRailCardHeight + toolRailInset
	if a.inspector.railHidden {
		top = toolRailInset + toolRailWidth + toolRailInset
	}
	if a.chatSearch.open {
		top -= chatSearchBarHeight
	}
	ui.Column(c.Key("chat-navigation:" + chatID)).Label("chat navigation").
		Absolute().Right(toolRailInset).Top(top).Bottom(16).Width(toolRailWidth).MaxHeight(480).
		AlignItems(ui.Center).Children(func() {
		for _, index := range navigationWindow(len(anchors), current) {
			anchor := anchors[index]
			button := ui.ButtonBase(c.Key(anchor.key)).Label("chat turn " + anchor.key).
				Tooltip(anchor.tip).FontSize(textSize(textInterface, 0)).Width(toolRailWidth).Height(12).MinHeight(0).Shrink(1).KeepFocus()
			color, width, thickness := t.TextMuted, float32(16), float32(0.5)
			if index == current {
				color, width, thickness = t.Text, 22, 0.5
			}
			button.Children(func() {
				// Filled half-pixel boxes can snap to zero at 1x. A native
				// path keeps the hairline's coverage at either display scale.
				line := ui.Box(c).Width(width).Height(2).Draw(func(p *ui.Painter, r ui.Rect) {
					var path ui.Path
					path.MoveTo(r.X, r.Y+r.H/2).LineTo(r.X+r.W, r.Y+r.H/2)
					p.StrokePath(&path, thickness, color)
				})
				if index == current {
					line.Label("current chat turn " + anchor.key)
				}
			})
			if button.Clicked() {
				a.jumpChatNavigation(chatID, anchor.key)
			}
		}
	})
}
