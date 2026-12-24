package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/fileutil"
	"jijm/internal/localstore"
)

const contextHistoryLimit = 64

var chatContextWriter = localstore.NewAsyncFileWriter(100 * time.Millisecond)

func flushChatContextStore(ctx context.Context) error {
	return chatContextWriter.Flush(ctx)
}

type chatContextSnapshot struct {
	ID    string `json:"id"`
	Round int    `json:"round"`
	claude.ContextUsage
}

type chatContextState struct {
	loaded    bool
	snapshots []chatContextSnapshot
}

func chatContextPath(id string) string {
	settings := settingsPath()
	if settings == "" || !validChatID(id) {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "chat-context", id+".json")
}

func (s *chatContextState) load(id string) {
	if s.loaded {
		return
	}
	s.loaded = true
	if path := chatContextPath(id); path != "" {
		if raw, err := chatContextWriter.ReadPendingOrDisk(path); err == nil {
			var snapshots []chatContextSnapshot
			if json.Unmarshal(raw, &snapshots) == nil {
				for _, snapshot := range snapshots {
					if snapshot.Round > 0 && snapshot.MaxTokens > 0 && snapshot.ID != "" {
						s.snapshots = append(s.snapshots, snapshot)
					}
				}
				s.trim()
			}
		}
	}
}

func (s *chatContextState) trim() {
	if len(s.snapshots) > contextHistoryLimit {
		s.snapshots = append([]chatContextSnapshot(nil), s.snapshots[len(s.snapshots)-contextHistoryLimit:]...)
	}
}

func (a *App) recordChatContext(chat *chatState, raw json.RawMessage) {
	id, usage := claude.DecodeContextUsage(raw)
	if !strings.HasPrefix(id, claude.ContextUsageRequestPrefix) || usage == nil || usage.MaxTokens <= 0 || usage.UsedTokens < 0 {
		return
	}
	state := &chat.contextUsage
	state.load(chat.meta.ID)
	for _, snapshot := range state.snapshots {
		if snapshot.ID == id {
			return
		}
	}
	round := 1
	if n := len(state.snapshots); n > 0 {
		round = state.snapshots[n-1].Round + 1
	}
	state.snapshots = append(state.snapshots, chatContextSnapshot{ID: id, Round: round, ContextUsage: *usage})
	state.trim()
	if path := chatContextPath(chat.meta.ID); path != "" {
		if data, err := json.Marshal(state.snapshots); err == nil {
			chatContextWriter.Write(path, data, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700, NoSync: true}, false)
		}
	}
}
