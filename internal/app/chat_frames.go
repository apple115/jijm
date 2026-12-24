package app

// line a tool row shows. The host parses the engine's own frames; only these

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/core"
)

var chatSidecarCwd = core.ChatSidecarCwd

func (a *App) appendNoticeFor(c *chatState, text string, isErr bool) {
	text = strings.TrimSpace(stripANSI(text))
	if text == "" {
		return
	}
	c.seq++
	a.appendChatItem(c, ChatItem{
		ID:    fmt.Sprintf("notice:%d", c.seq),
		Kind:  ChatNotice,
		Text:  truncate(text, 4000),
		IsErr: isErr,
	})
}

type sdkBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func decodeBlocks(raw json.RawMessage) []sdkBlock {
	var blocks []sdkBlock
	_ = json.Unmarshal(raw, &blocks)
	return blocks
}

func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []string
	for _, block := range decodeBlocks(raw) {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func toolCommand(name string, input json.RawMessage) string {
	if name == "Bash" {
		var v struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(input, &v) == nil && strings.TrimSpace(v.Command) != "" {
			return truncate(v.Command, 400)
		}
	}
	var buf bytes.Buffer
	if json.Compact(&buf, input) == nil && buf.Len() > 0 {
		return truncate(buf.String(), 300)
	}
	return name
}

func truncate(s string, limit int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
