package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/fsutil"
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
	selected  string
	detail    string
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
			chatContextWriter.Write(path, data, fsutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700, NoSync: true}, false)
		}
	}
}

func contextPercent(tokens, total int) string {
	if total <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(tokens)/float64(total))
}

func contextTokenLabel(tokens int) string {
	switch {
	case tokens >= 1000000:
		return fmt.Sprintf("%.3gM", float64(tokens)/1000000)
	case tokens >= 1000:
		return fmt.Sprintf("%.3gK", float64(tokens)/1000)
	default:
		return fmt.Sprint(tokens)
	}
}

func (s *chatContextState) toggleDetail(key string) {
	if s.detail == key {
		s.detail = ""
		return
	}
	s.detail = key
}

type chatContextTile struct {
	id     string
	kind   string
	name   string
	tip    string
	tone   string
	tokens int
}

func chatContextTiles(usage claude.ContextUsage) []chatContextTile {
	parts := chatContextParts(usage)
	tiles := make([]chatContextTile, 0, len(parts))
	for _, part := range parts {
		tiles = append(tiles, chatContextTile{
			id:     part.ID,
			kind:   part.Kind,
			name:   contextPartName(part),
			tip:    contextPartTip(part),
			tone:   contextPartTone(part),
			tokens: part.Tokens,
		})
	}
	return tiles
}

func chatContextParts(usage claude.ContextUsage) []claude.ContextCategory {
	var parts []claude.ContextCategory
	for _, category := range usage.Categories {
		if category.Tokens <= 0 || category.Kind == "deferred" {
			continue
		}
		if breakdown := usage.MessageBreakdown; category.ID == "messages" && breakdown != nil {
			for _, part := range []claude.ContextCategory{
				{ID: "tool_results", Kind: "used", Tokens: breakdown.ToolResults},
				{ID: "attachments", Kind: "used", Tokens: breakdown.Attachments},
			} {
				if part.Tokens > 0 && part.Tokens <= category.Tokens {
					category.Tokens -= part.Tokens
					parts = append(parts, part)
				}
			}
		}
		if category.Tokens > 0 {
			parts = append(parts, category)
		}
	}
	sort.SliceStable(parts, func(i, j int) bool {
		if (parts[i].Kind == "free") != (parts[j].Kind == "free") {
			return parts[j].Kind == "free"
		}
		return parts[i].Tokens > parts[j].Tokens
	})
	return parts
}

func contextPartName(part claude.ContextCategory) string {
	switch part.ID {
	case "system_prompt":
		return "系统提示"
	case "system_tools":
		return "工具定义"
	case "custom_agents":
		return "子代理"
	case "memory_files":
		return "记忆"
	case "skills":
		return "技能"
	case "messages":
		return "会话"
	case "tool_results":
		return "工具结果"
	case "attachments":
		return "附件"
	case "free_space":
		return "剩余空间"
	case "autocompact_buffer":
		return "压缩预留"
	}
	return part.Name
}

func contextPartTip(part claude.ContextCategory) string {
	return fmt.Sprintf("%s · %d tokens（Claude Code 估算）", contextPartName(part), part.Tokens)
}

func contextPartTone(part claude.ContextCategory) string {
	switch part.ID {
	case "system_prompt", "skills":
		return "purple"
	case "system_tools":
		return "blue"
	case "memory_files", "custom_agents", "attachments":
		return "green"
	case "messages":
		return "indigo"
	case "tool_results":
		return "orange"
	}
	if part.Kind == "free" || part.Kind == "buffer" {
		return "muted"
	}
	return "accent"
}
