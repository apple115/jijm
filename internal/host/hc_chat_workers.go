package host

import (
	"context"
	"jijm/internal/model"
	"strings"
	"time"
)

// ChatWorkersHC is the narrow hc subset needed to tear down the workers
// belonging to one chat. *hc.Client implements it; tests use a fake.
type ChatWorkersHC interface {
	ListByLabels(ctx context.Context, labels map[string]string) (model.ListResult, error)
	Kill(ctx context.Context, address string) (model.Terminal, error)
	Rm(ctx context.Context, address string) (model.RemoveResult, error)
}

// CloseChatWorkers ends and removes every hc worker terminal labelled for
// chatID. A chat's dock terminals (jijm.chat.terminal=1) are left to
// CloseChatTerminals. Archiving or deleting a chat must not leave an hc
// worker running out of sight, so live workers are killed first and then
// removed; finished workers are removed directly.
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
			// hc may still be reaping a just-killed process; one short retry
			// mirrors HCChatTerminals.destroyAddress.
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
	// Dock shells carry jijm.chat too; CloseChatTerminals owns them.
	return strings.TrimSpace(term.Labels[chatTerminalOwnedLabel]) != "1"
}
