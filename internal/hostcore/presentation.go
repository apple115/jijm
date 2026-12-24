package hostcore

import (
	"fmt"
	"strings"
	"time"

	"jijm/internal/core/bottools"
	"jijm/internal/model"
)

// UpdateChatPresentation applies one client's change to the fields a list row
// shows: its title and whether it is archived. A nil field stays as it is.
//
// The host owns both. The archive stamp is written here and never by a client,
// and the rule that decides whether it may move is the one the desktop and the
// bot tools use, so a phone refuses for the same reasons. It runs on the host
// loop, like every other ChatRuntime mutation.
func (r *ChatRuntime) UpdateChatPresentation(chatID string, want model.ChatPresentation) error {
	if r == nil || r.cfg.Docs == nil || r.stopped {
		return model.ErrNotReady
	}
	c := r.chat(chatID)
	if c == nil {
		return model.ErrRemoteUnknownChat
	}
	meta := c.meta
	changed := false
	if want.Title != nil {
		title, ok := chatTitle(*want.Title)
		if !ok {
			return fmt.Errorf("%w: the title is empty", model.ErrChatTitleInvalid)
		}
		if title != meta.Title {
			meta.Title = title
			meta.TitleLocked = true
			// A chosen name is not an automatic one; the flag is the retired
			// title feature's, kept so a renamed row reads as written.
			meta.AutoTitle = false
			changed = true
		}
	}
	if want.Archived != nil {
		move, err := bottools.PlanArchive(meta, *want.Archived)
		if err != nil {
			return fmt.Errorf("%w: %s", model.ErrChatRefused, policyReason(err))
		}
		if move {
			if *want.Archived {
				meta.ArchivedAt = time.Now().UnixMilli()
			} else {
				meta.ArchivedAt = 0
			}
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := r.cfg.Docs.UpdateChatFields(meta); err != nil {
		return err
	}
	c.meta = meta
	if meta.ArchivedAt > 0 {
		r.clearChatUnread(meta.ID)
		if r.cfg.ChatArchived != nil {
			r.cfg.ChatArchived(meta.ID)
		}
	}
	r.changed()
	return nil
}

// chatTitle applies the desktop's rename rule: trimmed, whitespace collapsed,
// never empty and never longer than a chat title may be.
func chatTitle(raw string) (string, bool) {
	name := bottools.CleanName(raw)
	if name == "" {
		return "", false
	}
	if runes := []rune(name); len(runes) > bottools.ChatTitleRunes {
		name = string(runes[:bottools.ChatTitleRunes])
	}
	return name, true
}

// policyReason drops the package prefix bottools puts on a refusal, so a client
// shows "the chat is running" instead of "policy: the chat is running".
func policyReason(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	return msg
}
