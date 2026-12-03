package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/bark"
	"jijm/internal/core/bottools"
)

type botNotifyPlan struct {
	cfg bark.Config
	msg bark.Message
	err error
}

func (a *App) prepareBotToolNotify(botChatID string, raw json.RawMessage) (bark.Config, bark.Message, error) {
	scope, err := a.resolveBotToolScope(botChatID)
	if err != nil {
		return bark.Config{}, bark.Message{}, err
	}
	args, err := bottools.ParseNotifyArgs(raw)
	if err != nil {
		return bark.Config{}, bark.Message{}, err
	}
	cfg := bark.Config{}
	if a.cfg.Bark != nil {
		cfg = *a.cfg.Bark
	}
	if !cfg.Configured() {
		return bark.Config{}, bark.Message{}, fmt.Errorf("%w: 在设置 → 通知里填入 Bark Key", bark.ErrNotConfigured)
	}
	title := args.Title
	if title == "" {
		if c := a.chatByID(scope.BotChatID); c != nil {
			title = strings.TrimSpace(c.meta.Title)
		}
	}
	if title == "" {
		title = "jijm"
	}
	link := args.URL
	if link == "" {
		link = "jijm://chat/" + scope.BotChatID
	}
	return cfg, bark.Message{Title: title, Body: args.Body, URL: link, Group: "jijm"}, nil
}

func (a *App) botToolNotifySync(botChatID string, raw json.RawMessage) (any, error) {
	cfg, msg, err := a.prepareBotToolNotify(botChatID, raw)
	if err != nil {
		return nil, err
	}
	if err := (bark.Sender{}).Send(context.Background(), cfg, msg); err != nil {
		return nil, err
	}
	return bottools.NotifyResult{Sent: true}, nil
}

func (a *App) botToolNotify(ctx context.Context, botChatID string, raw json.RawMessage) (any, error) {
	plans := make(chan botNotifyPlan, 1)
	a.submit(func() {
		cfg, msg, err := a.prepareBotToolNotify(botChatID, raw)
		plans <- botNotifyPlan{cfg: cfg, msg: msg, err: err}
	})
	var plan botNotifyPlan
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case plan = <-plans:
	}
	if plan.err != nil {
		return nil, plan.err
	}
	if err := (bark.Sender{}).Send(ctx, plan.cfg, plan.msg); err != nil {
		return nil, err
	}
	return bottools.NotifyResult{Sent: true}, nil
}
