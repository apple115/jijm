package app

import "strings"

type whiteboardToolKind uint8

const (
	whiteboardToolGit whiteboardToolKind = iota + 1
	whiteboardToolTerminal
	whiteboardToolFiles
)

const whiteboardNarrowWidth float32 = 1000

type whiteboardTool struct {
	Kind   whiteboardToolKind
	Target string
	Title  string
}

func (t whiteboardTool) kindKey() string {
	switch t.Kind {
	case whiteboardToolGit:
		return "git"
	case whiteboardToolTerminal:
		return "terminal"
	case whiteboardToolFiles:
		return "files"
	default:
		return "unknown"
	}
}

func (t whiteboardTool) key() string {
	return t.kindKey() + ":" + t.Target
}

func (t whiteboardTool) valid() bool {
	if strings.TrimSpace(t.Target) == "" {
		return false
	}
	return t.Kind == whiteboardToolGit || t.Kind == whiteboardToolTerminal || t.Kind == whiteboardToolFiles
}

func (t whiteboardTool) isLight() bool {
	return t.Kind == whiteboardToolTerminal || t.Kind == whiteboardToolFiles
}

func (t whiteboardTool) commandLabel() string {
	switch t.Kind {
	case whiteboardToolGit:
		return "/git-history"
	case whiteboardToolTerminal:
		return "/term"
	case whiteboardToolFiles:
		return "/files"
	default:
		return "/tool"
	}
}

func (t whiteboardTool) displayTarget() string {
	if t.Title != "" {
		return t.Title
	}
	return t.Target
}

func (t whiteboardTool) headerTip() string {
	label := t.commandLabel()
	if t.Title != "" {
		return label + " · " + t.Title
	}
	return label + " · " + t.Target
}

type whiteboardEscape uint8

const (
	whiteboardEscapeNone whiteboardEscape = iota
	whiteboardEscapeTool
	whiteboardEscapeVisit
)

// whiteboardLayout is the typed stack behind the native whiteboard: one main
// group conversation, an optional visit conversation, and an ordered set of
// tool cards. Integration points:
//
//   - whiteboardView renders it and records the window width each frame.
//   - /git-history, /term and /files resolve a target and call openTool with
//     the stable identity (Kind, Target); Title is the human target shown
//     after the command label.
//   - Esc calls escape. While a terminal owns the keyboard, leave Esc to the
//     PTY instead. The returned layer reports what closed.
//   - /visit calls openVisit, which drops every temporary card and remembers
//     the chat identity. Back controls call OnBack, which should call escape.
//   - A card's close control calls OnCloseTool; close exactly that tool.
//
// Tool bodies keep their app state keyed by Target. The stack is ordered by
// open recency: the newest light layer above Git is the only visible surface;
// Esc reveals the next older light layer or Git, then the light tools below
// it. Git opened after light tools suppresses them but keeps their order, so
// closing Git restores the same cards. Without Git, light tools stay stacked.
// Below whiteboardNarrowWidth only the most recent visible tool shows.
//
// whiteboardContent supplies the app-owned children: the top composer, the
// chat/visit body and each tool body. Chat receives the visit chat ID, or ""
// for the main group; Tool is resolved by Target. The layout owns the top bar,
// compact card headers, target labels, close and back controls.
type whiteboardLayout struct {
	width float32
	tools []whiteboardTool
	visit string
}

func (l *whiteboardLayout) resize(width float32) {
	if width < 0 {
		width = 0
	}
	l.width = width
}

func (l *whiteboardLayout) narrow() bool {
	return l.width > 0 && l.width < whiteboardNarrowWidth
}

func (l *whiteboardLayout) inVisit() bool {
	return l.visit != ""
}

func (l *whiteboardLayout) chatID() string {
	return l.visit
}

func (l *whiteboardLayout) showsBackAction() bool {
	if l.inVisit() {
		return true
	}
	if !l.narrow() {
		return false
	}
	_, ok := l.activeTool()
	return ok
}

func (l *whiteboardLayout) openVisit(chatID string) bool {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return false
	}
	l.tools = l.tools[:0]
	l.visit = chatID
	return true
}

func (l *whiteboardLayout) closeVisit() bool {
	if l.visit == "" {
		return false
	}
	l.visit = ""
	l.tools = l.tools[:0]
	return true
}

func (l *whiteboardLayout) openTool(tool whiteboardTool) bool {
	if !tool.valid() {
		return false
	}
	if tool.Kind == whiteboardToolGit {
		l.removeKind(whiteboardToolGit)
	}
	if i := l.index(tool.key()); i >= 0 {
		l.removeAt(i)
	}
	l.tools = append(l.tools, tool)
	return true
}

func (l *whiteboardLayout) closeTool(tool whiteboardTool) bool {
	i := l.index(tool.key())
	if i < 0 {
		return false
	}
	l.removeAt(i)
	return true
}

func (l *whiteboardLayout) closeActive() (whiteboardTool, bool) {
	if len(l.tools) == 0 {
		return whiteboardTool{}, false
	}
	tool := l.tools[len(l.tools)-1]
	l.tools = l.tools[:len(l.tools)-1]
	return tool, true
}

func (l *whiteboardLayout) activeTool() (whiteboardTool, bool) {
	if len(l.tools) == 0 {
		return whiteboardTool{}, false
	}
	return l.tools[len(l.tools)-1], true
}

func (l *whiteboardLayout) gitTool() (whiteboardTool, bool) {
	for i := len(l.tools) - 1; i >= 0; i-- {
		if l.tools[i].Kind == whiteboardToolGit {
			return l.tools[i], true
		}
	}
	return whiteboardTool{}, false
}

func (l *whiteboardLayout) visibleTools() []whiteboardTool {
	gitAt := -1
	for i := len(l.tools) - 1; i >= 0; i-- {
		if l.tools[i].Kind == whiteboardToolGit {
			gitAt = i
			break
		}
	}
	if gitAt < 0 {
		if l.narrow() {
			for i := len(l.tools) - 1; i >= 0; i-- {
				if l.tools[i].isLight() {
					return []whiteboardTool{l.tools[i]}
				}
			}
			return nil
		}
		return append([]whiteboardTool(nil), l.tools...)
	}
	if gitAt == len(l.tools)-1 {
		return []whiteboardTool{l.tools[gitAt]}
	}
	for i := len(l.tools) - 1; i > gitAt; i-- {
		if l.tools[i].isLight() {
			return []whiteboardTool{l.tools[i]}
		}
	}
	return nil
}

func (l *whiteboardLayout) visibleTool() (whiteboardTool, bool) {
	visible := l.visibleTools()
	if len(visible) == 0 {
		return whiteboardTool{}, false
	}
	if l.narrow() {
		return visible[0], true
	}
	return visible[len(visible)-1], true
}

func (l *whiteboardLayout) openTools() []whiteboardTool {
	return append([]whiteboardTool(nil), l.tools...)
}

func (l *whiteboardLayout) escape() whiteboardEscape {
	if _, ok := l.closeActive(); ok {
		return whiteboardEscapeTool
	}
	if l.closeVisit() {
		return whiteboardEscapeVisit
	}
	return whiteboardEscapeNone
}

func (l *whiteboardLayout) index(key string) int {
	for i := range l.tools {
		if l.tools[i].key() == key {
			return i
		}
	}
	return -1
}

func (l *whiteboardLayout) removeAt(i int) {
	l.tools = append(l.tools[:i], l.tools[i+1:]...)
}

func (l *whiteboardLayout) removeKind(kind whiteboardToolKind) {
	kept := l.tools[:0]
	for _, tool := range l.tools {
		if tool.Kind != kind {
			kept = append(kept, tool)
		}
	}
	l.tools = kept
}
