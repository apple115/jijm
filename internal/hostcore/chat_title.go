package hostcore

import (
	"context"
	"time"

	"jijm/internal/core"
)

const chatTitleModelTimeout = 25 * time.Second

func (r *ChatRuntime) queueAutoTitle(c *runtimeSession) {
	if r == nil || r.stopped.Load() || c == nil || r.cfg.SuggestTitle == nil {
		return
	}
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot || c.meta.TitleLocked {
		return
	}
	input, ok := core.BuildChatTitleInput(c.meta.Title, c.items)
	if !ok {
		return
	}
	chatID, baseTitle := c.meta.ID, c.meta.Title
	baseRev, baseUpdated := c.rev, c.meta.Updated
	if r.titleSeq == nil {
		r.titleSeq = make(map[string]uint64)
	}
	r.titleSeq[chatID]++
	seq := r.titleSeq[chatID]
	suggest := r.cfg.SuggestTitle
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, chatTitleModelTimeout)
		defer cancel()
		title, changed, err := suggest(ctx, input)
		if err != nil {
			return
		}
		if changed {
			title = core.CleanAutoChatTitle(title)
			if title == "" {
				return
			}
		}
		r.post(func() {
			if r.stopped.Load() || r.titleSeq[chatID] != seq {
				return
			}
			cur := r.chat(chatID)
			if cur == nil || cur != c || cur.rev != baseRev || cur.meta.TitleLocked || cur.meta.Title != baseTitle {
				return
			}
			if changed && !core.SameAutoTitle(title, cur.meta.Title) {
				cur.meta.Title = title
			}

			cur.meta.TitleLocked = true

			cur.meta.Updated = baseUpdated
			if err := r.cfg.Docs.UpdateChatFields(cur.meta); err != nil {
				return
			}
			cur.rev++
			r.changed()
		})
	}()
}
