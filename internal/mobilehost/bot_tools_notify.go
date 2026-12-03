package mobilehost

import (
	"context"
	"encoding/json"
	"strings"

	"jijm/internal/core/bottools"
)

type botToolNotifyResult = bottools.NotifyResult

func (t *BotTools) notify(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := bottools.ParseNotifyArgs(raw)
	if err != nil {
		return nil, err
	}
	if t.cfg.Notify == nil {
		return nil, ErrBotToolUnavailable
	}
	title := args.Title
	if title == "" {
		if meta, ok := t.docs.ChatMeta(scope.BotChatID); ok {
			title = strings.TrimSpace(meta.Title)
		}
	}
	if title == "" {
		title = "jijm"
	}
	link := args.URL
	if link == "" {
		link = "jijm://chat/" + scope.BotChatID
	}
	if err := t.cfg.Notify(ctx, title, args.Body, link); err != nil {
		return nil, err
	}
	return bottools.NotifyResult{Sent: true}, nil
}
