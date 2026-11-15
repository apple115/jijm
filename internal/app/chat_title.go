package app

import (
	"strings"
	"time"

	"jijm/internal/claude"
)

// onChatTitle applies one best-effort title frame from a chat's sidecar
// (docs/architecture.md 4.7). It is the only place an automatic title may
// rename a chat, and a manual rename always wins: the current title is only
// replaced while it is still the default "chat N" or the fallback derived
// from the first user message. A frame never fails a turn and never changes
// anything but the title (and, for a freshly generated one, the list order).
func (a *App) onChatTitle(c *chatState, m claude.Message) {
	if c == nil || !c.meta.AutoTitle {
		// A chat created before the feature never renames itself, even when a
		// sidecar sends a frame anyway.
		return
	}
	if m.SessionID != "" && c.meta.SessionID != "" && m.SessionID != c.meta.SessionID {
		// A late frame from a sidecar this chat already replaced.
		return
	}
	title := truncateRunes(cleanName(m.Title), maxChatTitleRunes)
	if title == "" || title == c.meta.Title {
		return
	}
	if !a.autoTitleReplaceable(c) {
		return
	}
	c.meta.Title = title
	// A restored title is not new activity: it must not reorder the list or
	// outrank a newer chat from another replica.
	if m.Source == "generated" {
		c.meta.Updated = time.Now().UnixMilli()
	}
	a.saveChats()
}

// autoTitleReplaceable reports whether both copies of the chat's title are
// still replaceable: the in-memory row the UI shows, and the workspace
// projection when one exists. The projection can already hold a rename that
// has not reached jijm.chats; replacing on one copy alone would overwrite it
// through the sync round trip.
func (a *App) autoTitleReplaceable(c *chatState) bool {
	if !chatTitleReplaceable(c.meta.Title, c.items) {
		return false
	}
	if a.localDocs == nil {
		return true
	}
	workspaceTitle, ok := a.localDocs.ChatTitle(c.meta.ID)
	if !ok {
		return true
	}
	return chatTitleReplaceable(workspaceTitle, c.items)
}

// chatTitleReplaceable reports whether title is one the chat gave itself:
// the untouched "chat N" placeholder, or the fallback derived from the first
// user message. Anything else is a manual name.
func chatTitleReplaceable(title string, items []ChatItem) bool {
	if isDefaultChatTitle(title) {
		return true
	}
	derived, ok := derivedChatTitle(items)
	return ok && title == derived
}

// derivedChatTitle is the title the first-message fallback gave this chat:
// the first user row with text, shortened the way a sent message shortens a
// tab title (deriveHistoryTitle does the same). A chat with no such row has
// no derived title, so only its default placeholder is replaceable.
func derivedChatTitle(items []ChatItem) (string, bool) {
	for _, it := range items {
		if it.Kind != ChatUser || strings.TrimSpace(it.Text) == "" {
			continue
		}
		title := shortChatTitle(it.Text)
		if title == "" {
			return "", false
		}
		return title, true
	}
	return "", false
}
