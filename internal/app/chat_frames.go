package app

// The engine frames the app still reads: a tool result's content and the
// line a tool row shows. The host parses the engine's own frames; only these
// two shapes of data reach this side, inside a projected chat row.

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

// logTurnUsage appends one grep-able line per result frame to the sidecar log.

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

// contentText reads a tool_result content, which is either a string or
// an array of text blocks.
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

// toolCommand is the line the human needs: the actual command for Bash,
// compact JSON for anything else.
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

// sidecarLog is the file the sidecars write their stderr to. Opening is
// lazy so a test with a stubbed sidecar never touches the log directory;
