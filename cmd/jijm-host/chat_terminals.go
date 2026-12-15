package main

import (
	"context"
	"strings"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

func (r *hostRuntime) chatTerminals() *host.HCChatTerminals {
	return host.NewHCChatTerminals(host.HCChatTerminalsConfig{
		HC:       func() host.ChatTerminalsHC { return r.client },
		Stopping: func() bool { return r.ctx.Err() != nil },
		Resolve:  r.resolveChatTerminalTarget,
		LoginArgv: func(on string) []string {
			if strings.TrimSpace(on) != "" {
				return hc.RemoteShellArgv()
			}
			return hc.LocalShellArgv("")
		},
	})
}

func (r *hostRuntime) resolveChatTerminalTarget(chatID, hintProjectID string) (host.ChatTerminalTarget, error) {
	projectID := strings.TrimSpace(hintProjectID)
	if r.docs != nil {
		for _, meta := range r.docs.ChatList() {
			if strings.TrimSpace(meta.ID) == chatID {
				projectID = strings.TrimSpace(meta.ProjectID)
				break
			}
		}
	}
	if projectID != "" {
		if p, ok := r.hostProject(projectID); ok {
			return host.ChatTerminalTarget{On: p.On, Cwd: p.Cwd}, nil
		}
	}
	return host.ChatTerminalTarget{Cwd: r.cwd}, nil
}

func (r *hostRuntime) closeChatTerminalsAsync(chatID string) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" || r.chatTerms == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
		defer cancel()
		_ = r.chatTerms.CloseChatTerminals(ctx, chatID)
	}()
}

// sweepInactiveChatTerminals closes terminals belonging to chats that have
// been archived or deleted via document sync.
func (r *hostRuntime) sweepInactiveChatTerminals() {
	if r.chatTerms == nil || r.docs == nil {
		return
	}
	chats := r.docs.ChatList()
	live := make(map[string]bool, len(chats))
	for _, meta := range chats {
		if meta.ArchivedAt == 0 && strings.TrimSpace(meta.ID) != "" {
			live[strings.TrimSpace(meta.ID)] = true
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
		defer cancel()
		for _, chatID := range r.chatTerms.ActiveChatIDs(ctx) {
			if !live[chatID] {
				_ = r.chatTerms.CloseChatTerminals(ctx, chatID)
			}
		}
	}()
}
