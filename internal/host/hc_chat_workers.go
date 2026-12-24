package host

import (
	"context"
	"jijm/internal/model"
	"strings"
	"time"
)

type ChatWorkersHC interface {
	ListByLabels(ctx context.Context, labels map[string]string) (model.ListResult, error)
	Kill(ctx context.Context, address string) (model.Terminal, error)
	Rm(ctx context.Context, address string) (model.RemoveResult, error)
}

func CloseChatWorkers(ctx context.Context, client ChatWorkersHC, chatID string) error {
	if client == nil {
		return nil
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	result, err := client.ListByLabels(ctx, map[string]string{chatTerminalChatLabel: chatID})
	if err != nil {
		return err
	}
	var firstErr error
	for _, term := range result.Terminals {
		if !isChatWorkerTerminal(term, chatID) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(term.State), "live") {
			_, _ = client.Kill(ctx, term.Address)
		}
		if _, err := client.Rm(ctx, term.Address); err != nil {

			time.Sleep(150 * time.Millisecond)
			if _, retryErr := client.Rm(ctx, term.Address); retryErr != nil && firstErr == nil {
				firstErr = retryErr
			}
		}
	}
	return firstErr
}

func isChatWorkerTerminal(term model.Terminal, chatID string) bool {
	if strings.TrimSpace(term.Labels[chatTerminalChatLabel]) != chatID {
		return false
	}

	return strings.TrimSpace(term.Labels[chatTerminalOwnedLabel]) != "1"
}
