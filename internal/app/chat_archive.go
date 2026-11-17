package app

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Archiving is a reversible hide, never a delete. The stamp lives in
// jijm.chats (Chat.ArchivedAt); the chat, its session and every document row
// stay where they were. An archived chat leaves the sidebar groups, the
// ordinary lists and the phone's snapshot, but the archive page and
// chatByID still find it.

// ErrChatArchiveRefused is the policy refusal: the chat is running, waiting
// for a person, or is the project bot's own conversation.
var ErrChatArchiveRefused = errors.New("app: chat cannot be archived")

// chatArchived reports the persisted state. A chat loaded from a document
// written before the field existed decodes as zero and stays visible.
func chatArchived(c *chatState) bool {
	return c != nil && c.meta.ArchivedAt > 0
}

// chatArchiveBlockedReason says why c may not be archived right now, or ""
// when it is done/idle. A live worker run, a running host turn and a pending
// question all mean the conversation can still move on its own; hiding it
// then would leave work running out of sight.
func (a *App) chatArchiveBlockedReason(c *chatState) string {
	if c == nil {
		return "the chat is not loaded"
	}
	if ChatRoleOf(c.meta) == ChatRoleBot {
		return "a bot chat cannot be archived"
	}
	if c.orchWorking || c.sending || len(c.pending) > 0 || c.orchQueued > 0 ||
		a.chatExec.active[c.meta.ID] != nil {
		return "the chat is running"
	}
	if _, ok := firstPendingPrompt(c); ok {
		return "the chat is waiting for the person"
	}
	if a.remoteChatWorking(c) {
		return "the chat is running on its host"
	}
	for _, r := range a.runs {
		if strings.TrimSpace(r.ChatID) != c.meta.ID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(r.State)) == "live" {
			return "a worker run is live"
		}
	}
	return ""
}

// applyChatArchive is the pure state transition: it checks the policy and
// moves the stamp, but leaves persistence to the caller. Idempotent: a chat
// already in that state changes nothing. Archiving is gated by
// chatArchiveBlockedReason; restoring is always allowed.
func (a *App) applyChatArchive(c *chatState, archived bool, now time.Time) (bool, error) {
	if c == nil {
		return false, fmt.Errorf("%w: chat is not loaded", ErrChatArchiveRefused)
	}
	if archived {
		// Already archived is the idempotent answer, even if the chat has
		// since picked up work: a repeat call must not fail on a state it
		// already produced.
		if chatArchived(c) {
			return false, nil
		}
		if why := a.chatArchiveBlockedReason(c); why != "" {
			return false, fmt.Errorf("%w: %s", ErrChatArchiveRefused, why)
		}
		c.meta.ArchivedAt = now.UnixMilli()
		return true, nil
	}
	if !chatArchived(c) {
		return false, nil
	}
	c.meta.ArchivedAt = 0
	return true, nil
}

// setChatArchived applies the requested state and persists it. It is
// idempotent: a chat already in that state changes nothing and writes
// nothing.
func (a *App) setChatArchived(c *chatState, archived bool, now time.Time) (bool, error) {
	changed, err := a.applyChatArchive(c, archived, now)
	if err == nil && changed {
		a.saveChats()
	}
	return changed, err
}

// unarchiveChatForTurn clears the archive as a turn starts. A conversation
// that moves again must be visible again: desktop turns, bot chat_send, phone
// document turns and park wakes all reach this through sendTurnFor,
// sendRemoteTurn or the document executor. It never refuses and never blocks
// the turn.
func (a *App) unarchiveChatForTurn(c *chatState) {
	if !chatArchived(c) {
		return
	}
	c.meta.ArchivedAt = 0
	a.saveChats()
}

// archivedChats is the archive page's source, newest archived first. It
// includes chats whose project document is gone: the row still opens.
func (a *App) archivedChats() []*chatState {
	out := make([]*chatState, 0, len(a.chats))
	for _, c := range a.chats {
		if chatArchived(c) {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		li, ri := out[i].meta.ArchivedAt, out[j].meta.ArchivedAt
		if li != ri {
			return li > ri
		}
		return out[i].meta.ID < out[j].meta.ID
	})
	return out
}

// newestUnarchivedChat is the most recently active visible chat, or nil when
// every chat is archived.
func (a *App) newestUnarchivedChat() *chatState {
	var newest *chatState
	for _, c := range a.chats {
		if chatArchived(c) {
			continue
		}
		if newest == nil || newerChat(c, newest) {
			newest = c
		}
	}
	return newest
}
