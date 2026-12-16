package main

import (
	"context"
	"strings"
	"time"

	"jijm/internal/core"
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
	var meta core.Chat
	hasMeta := false
	if r.docs != nil {
		for _, row := range r.docs.ChatList() {
			if strings.TrimSpace(row.ID) == chatID {
				projectID = strings.TrimSpace(row.ProjectID)
				meta = row
				hasMeta = true
				break
			}
		}
	}
	if projectID != "" {
		if p, ok := r.hostProject(projectID); ok {
			cwd := p.Cwd
			if hasMeta {
				if ws := core.ChatWorkspaceCwd(&core.Project{Path: p.Cwd}, meta); ws != "" {
					cwd = ws
				}
			}
			return host.ChatTerminalTarget{On: p.On, Cwd: cwd}, nil
		}
	}
	return host.ChatTerminalTarget{Cwd: r.cwd}, nil
}

// closeChatHC tears down both terminals of one chat: its dock shells and
// the hc workers it launched. Archiving hides a conversation, so nothing
// may keep running under its chat label afterwards.
func (r *hostRuntime) closeChatHC(ctx context.Context, chatID string) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return
	}
	if r.chatTerms != nil {
		_ = r.chatTerms.CloseChatTerminals(ctx, chatID)
	}
	if r.client != nil {
		_ = host.CloseChatWorkers(ctx, r.client, chatID)
	}
}

func (r *hostRuntime) closeChatTerminalsAsync(chatID string) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" || (r.chatTerms == nil && r.client == nil) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
		defer cancel()
		r.closeChatHC(ctx, chatID)
	}()
}

// sweepInactiveChatTerminals closes terminals and workers belonging to chats
// that have been archived or deleted via document sync.
func (r *hostRuntime) sweepInactiveChatTerminals() {
	if (r.chatTerms == nil && r.client == nil) || r.docs == nil {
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
		inactive := make(map[string]bool)
		if r.chatTerms != nil {
			for _, chatID := range r.chatTerms.ActiveChatIDs(ctx) {
				if !live[chatID] {
					inactive[chatID] = true
				}
			}
		}
		if r.client != nil {
			if result, err := r.client.List(ctx); err == nil {
				for _, run := range host.RunsFrom(hc.StateFrom(result.Seq, result.Terminals)) {
					if chatID := strings.TrimSpace(run.ChatID); chatID != "" && !live[chatID] {
						inactive[chatID] = true
					}
				}
			}
		}
		for chatID := range inactive {
			r.closeChatHC(ctx, chatID)
		}
	}()
}
