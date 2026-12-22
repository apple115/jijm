package hostcore

import (
	"context"
	"time"

	"jijm/internal/core"
)

const chatTitleModelTimeout = 25 * time.Second

// queueAutoTitle generates a chat's sidebar title once, at the end of a
// finished turn (the first turn, when the placeholder or truncated
// first-message title is still standing). The call runs off the runtime
// loop; its answer is applied only if this is still the same title, nobody
// renamed the chat meanwhile, and no newer turn superseded it. Applying an
// answer locks the title: from then on only a manual rename changes it.
func (r *ChatRuntime) queueAutoTitle(c *runtimeSession) {
	if r == nil || r.stopped || c == nil || r.cfg.SuggestTitle == nil {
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
			if r.stopped || r.titleSeq[chatID] != seq {
				return
			}
			cur := r.chat(chatID)
			if cur == nil || cur != c || cur.rev != baseRev || cur.meta.TitleLocked || cur.meta.Title != baseTitle {
				return
			}
			if changed && !core.SameAutoTitle(title, cur.meta.Title) {
				cur.meta.Title = title
			}
			// One generation settles the title, whether it replaced the
			// interim first-message copy or confirmed the standing one.
			cur.meta.TitleLocked = true
			// The model call belongs to the turn that just ended, not to a new
			// activity stamp: keep the row where the turn left it in recency order.
			cur.meta.Updated = baseUpdated
			if err := r.cfg.Docs.UpdateChatFields(cur.meta); err != nil {
				return
			}
			cur.rev++
			r.changed()
		})
	}()
}
