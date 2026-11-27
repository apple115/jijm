package chatengine

import (
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/claude"
)

type ClaudeEvents struct {
	current map[string]string
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (c *ClaudeEvents) Translate(m claude.Message) []Event {
	switch m.Type {
	case "ready":
		return []Event{{Kind: SessionReady, SessionID: m.SessionID}}
	case "turn_end":
		c.current = nil
		status := Completed
		if m.IsError {
			status = Failed
		}
		return []Event{{Kind: TurnEnd, Status: status, SessionID: m.SessionID, Error: strings.Join(m.Errors, "\n")}}
	case "event":
		return c.read(m.Event)
	}
	return nil
}

func claudeContentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (c *ClaudeEvents) read(raw json.RawMessage) []Event {
	var frame struct {
		Type          string          `json:"type"`
		UUID          string          `json:"uuid"`
		Parent        string          `json:"parent_tool_use_id"`
		Sidechain     bool            `json:"isSidechain"`
		ToolUseResult json.RawMessage `json:"tool_use_result"`
		Message       *struct {
			ID      string          `json:"id"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		IsCompactSummary bool `json:"isCompactSummary"`
		Event            *struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
			Delta claudeBlock `json:"delta"`
		} `json:"event"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return nil
	}
	subagent := frame.Sidechain || frame.Parent != ""
	switch frame.Type {
	case "stream_event":
		ev := frame.Event
		if ev == nil {
			return nil
		}
		switch ev.Type {
		case "message_start":
			if c.current == nil {
				c.current = make(map[string]string)
			}
			c.current[frame.Parent] = ev.Message.ID
		case "message_stop":
			delete(c.current, frame.Parent)
		case "content_block_delta", "content_block_stop":
			messageID := c.current[frame.Parent]
			if messageID == "" {
				return nil
			}
			reply := Event{ReplyID: claudeReplyID(messageID, "", ev.Index), Subagent: subagent}
			if ev.Type == "content_block_stop" {
				reply.Kind = TextFlush
				return []Event{reply}
			}
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
				reply.Kind, reply.Text = TextDelta, ev.Delta.Text
				return []Event{reply}
			}
		}
	case "assistant", "user":
		if frame.Message == nil {
			return nil
		}
		if frame.IsCompactSummary {
			text := claudeContentText(frame.Message.Content)
			if text == "" {
				return nil
			}
			return []Event{{Kind: TextFinal, ReplyID: claudeReplyID("", frame.UUID, 0), Text: text, Subagent: subagent}}
		}
		var blocks []claudeBlock
		if json.Unmarshal(frame.Message.Content, &blocks) != nil {
			return nil
		}
		var events []Event
		for i, block := range blocks {
			switch block.Type {
			case "text":
				if frame.Type == "assistant" {
					events = append(events, Event{Kind: TextFinal, ReplyID: claudeReplyID(frame.Message.ID, frame.UUID, i), Text: block.Text, Subagent: subagent})
				}
			case "tool_use":
				events = append(events, Event{Kind: ToolStart, ToolID: block.ID, ToolName: block.Name, Data: block.Input, Subagent: subagent})
			case "tool_result":
				status := Completed
				if block.IsError {
					status = Failed
				}
				events = append(events, Event{Kind: ToolEnd, ToolID: block.ToolUseID, Data: block.Content, Status: status})
			}
		}
		if len(events) == 1 && events[0].Kind == ToolEnd {
			events[0].Structured = frame.ToolUseResult
		}
		return events
	}
	return nil
}

func claudeReplyID(messageID, uuid string, index int) string {
	if messageID != "" {
		return fmt.Sprintf("as:%s:b%d", messageID, index)
	}
	return fmt.Sprintf("as:%s:%d", uuid, index)
}
