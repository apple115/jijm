package claude

import (
	"encoding/json"
	"strings"

	"jijm/internal/model"
)

type StreamKind uint8

const (
	StreamSessionReady StreamKind = iota + 1
	StreamCommands
	StreamModels
	StreamModelCurrent
	StreamPermissionRequest
	StreamPermissionExpired
	StreamUsage
	StreamEngineEvent
	StreamTurnEnd
	StreamBotRequest
	StreamError
	StreamTextDelta
	StreamTextFlush
	StreamTextFinal
	StreamUserText
	StreamToolStart
	StreamToolEnd
	StreamControlRequest
	StreamResult
	StreamTurnStart
)

type StreamFact struct {
	Kind          StreamKind
	SessionID     string
	EngineSession bool
	Commands      []SlashCommand
	Models        []ModelInfo
	Model         string
	RequestID     int
	ToolName      string
	Data          json.RawMessage
	Note          string
	Usage         json.RawMessage
	EngineEvent   *model.ChatEvent
	IsError       bool
	Subtype       string
	Errors        []string
	Error         string
	Scope         string
	Op            string
	Args          json.RawMessage
	Text          string
	MessageID     string
	UUID          string
	Index         int
	BlockIndex    int
	BlockCount    int
	StreamIndex   int
	StreamKnown   bool
	Compact       bool
	Parent        string
	IsSidechain   bool
	ToolID        string
	Structured    json.RawMessage
	ControlID     string
}

type StreamParser struct {
	current    map[string]string
	blockIndex map[string]int
	blockKnown map[string]bool
}

func (p *StreamParser) Parse(message Message) []StreamFact {
	if message.Type == "event" {
		return p.ParseEvent(message.Event)
	}
	return ParseMessage(message)
}

func ParseMessage(message Message) []StreamFact {
	switch message.Type {
	case "ready":
		return []StreamFact{{Kind: StreamSessionReady, SessionID: message.SessionID}}
	case "engine_session":
		return []StreamFact{{Kind: StreamSessionReady, SessionID: message.SessionID, EngineSession: true}}
	case "commands":
		return []StreamFact{{Kind: StreamCommands, Commands: message.Commands}}
	case "models":
		return []StreamFact{{Kind: StreamModels, Models: message.Models}}
	case "model":
		return []StreamFact{{Kind: StreamModelCurrent, Model: message.Model}}
	case "permission_request", "question_request":
		return []StreamFact{permissionFact(message)}
	case "permission_expired":
		return []StreamFact{{Kind: StreamPermissionExpired, RequestID: message.RequestID}}
	case "context_snapshot":
		return []StreamFact{{Kind: StreamUsage, Usage: append(json.RawMessage(nil), message.Event...)}}
	case "engine_event":
		return []StreamFact{{Kind: StreamEngineEvent, EngineEvent: message.EngineEvent}}
	case "turn_end":
		return []StreamFact{{
			Kind:      StreamTurnEnd,
			SessionID: message.SessionID,
			IsError:   message.IsError,
			Subtype:   message.Subtype,
			Errors:    append([]string(nil), message.Errors...),
		}}
	case "bot_request":
		return []StreamFact{{Kind: StreamBotRequest, RequestID: message.RequestID, Op: message.Op, Args: message.Args}}
	case "error":
		return []StreamFact{{Kind: StreamError, Scope: message.Scope, Error: strings.TrimSpace(message.Error), IsError: true}}
	}
	return nil
}

func permissionFact(message Message) StreamFact {
	fact := StreamFact{Kind: StreamPermissionRequest, RequestID: message.RequestID}
	var payload struct {
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
		Note     string          `json:"note"`
		Reason   string          `json:"reason"`
	}
	if len(message.Payload) > 0 {
		_ = json.Unmarshal(message.Payload, &payload)
	}
	fact.ToolName = strings.TrimSpace(payload.ToolName)
	if fact.ToolName == "" {
		fact.ToolName = "tool"
	}
	fact.Data = payload.Input
	fact.Note = strings.TrimSpace(payload.Note)
	if fact.Note == "" {
		fact.Note = strings.TrimSpace(payload.Reason)
	}
	return fact
}

func (p *StreamParser) ClearCurrent() {
	p.current = nil
}

type streamBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type streamFrame struct {
	Type             string          `json:"type"`
	UUID             string          `json:"uuid"`
	State            string          `json:"state"`
	WakeupSource     string          `json:"wakeup_source"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	ParentToolUseID  string          `json:"parent_tool_use_id"`
	IsSidechain      bool            `json:"isSidechain"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	ToolUseResult    json.RawMessage `json:"tool_use_result"`
	Message          *struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Event *struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		Delta streamBlock `json:"delta"`
	} `json:"event"`
	RequestID string `json:"request_id"`
	Request   *struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
	} `json:"request"`
}

func (p *StreamParser) ParseEvent(raw json.RawMessage) []StreamFact {
	if len(raw) == 0 {
		return nil
	}
	var frame streamFrame
	if json.Unmarshal(raw, &frame) != nil {
		return nil
	}
	parent := frame.ParentToolUseID
	switch frame.Type {
	case "command_lifecycle":
		if strings.TrimSpace(frame.State) == "started" {
			return []StreamFact{{
				Kind:    StreamTurnStart,
				Subtype: strings.TrimSpace(frame.WakeupSource),
			}}
		}
	case "control_request":
		if frame.Request == nil || frame.Request.Subtype != "can_use_tool" {
			return nil
		}
		tool := strings.TrimSpace(frame.Request.ToolName)
		if tool == "" {
			tool = "tool"
		}
		return []StreamFact{{
			Kind:        StreamControlRequest,
			ControlID:   frame.RequestID,
			ToolName:    tool,
			Data:        frame.Request.Input,
			Parent:      parent,
			IsSidechain: frame.IsSidechain,
		}}
	case "stream_event":
		event := frame.Event
		if event == nil {
			return nil
		}
		switch event.Type {
		case "message_start":
			if p.current == nil {
				p.current = map[string]string{}
			}
			p.current[parent] = event.Message.ID
			delete(p.blockIndex, parent)
			delete(p.blockKnown, parent)
		case "content_block_start":
			if p.blockIndex == nil {
				p.blockIndex = map[string]int{}
				p.blockKnown = map[string]bool{}
			}
			p.blockIndex[parent] = event.Index
			p.blockKnown[parent] = true
		case "message_stop":
			delete(p.current, parent)
			delete(p.blockIndex, parent)
			delete(p.blockKnown, parent)
		case "content_block_delta":
			messageID := p.current[parent]
			if messageID == "" || event.Delta.Type != "text_delta" || event.Delta.Text == "" {
				return nil
			}
			return []StreamFact{{
				Kind:        StreamTextDelta,
				Text:        event.Delta.Text,
				MessageID:   messageID,
				Index:       event.Index,
				Parent:      parent,
				IsSidechain: frame.IsSidechain,
			}}
		case "content_block_stop":
			messageID := p.current[parent]
			if messageID == "" {
				return nil
			}
			return []StreamFact{{
				Kind:        StreamTextFlush,
				MessageID:   messageID,
				Index:       event.Index,
				Parent:      parent,
				IsSidechain: frame.IsSidechain,
			}}
		}
	case "assistant", "user":
		if frame.Message == nil {
			return nil
		}
		if frame.IsCompactSummary {
			text := contentText(frame.Message.Content)
			if text == "" {
				return nil
			}
			return []StreamFact{{
				Kind:        StreamTextFinal,
				Text:        text,
				UUID:        frame.UUID,
				Compact:     true,
				Parent:      parent,
				IsSidechain: frame.IsSidechain,
			}}
		}
		var blocks []streamBlock
		if json.Unmarshal(frame.Message.Content, &blocks) != nil {
			return nil
		}
		facts := make([]StreamFact, 0, len(blocks))
		for i, block := range blocks {
			switch block.Type {
			case "text":
				if frame.Type == "assistant" {
					facts = append(facts, StreamFact{
						Kind:        StreamTextFinal,
						Text:        block.Text,
						MessageID:   frame.Message.ID,
						UUID:        frame.UUID,
						BlockIndex:  i,
						BlockCount:  len(blocks),
						StreamIndex: p.blockIndex[parent],
						StreamKnown: p.blockKnown[parent],
						Parent:      parent,
						IsSidechain: frame.IsSidechain,
					})
				} else {
					facts = append(facts, StreamFact{
						Kind:        StreamUserText,
						Text:        block.Text,
						Parent:      parent,
						IsSidechain: frame.IsSidechain,
					})
				}
			case "tool_use":
				facts = append(facts, StreamFact{
					Kind:        StreamToolStart,
					ToolID:      block.ID,
					ToolName:    block.Name,
					Data:        block.Input,
					Parent:      parent,
					IsSidechain: frame.IsSidechain,
				})
			case "tool_result":
				facts = append(facts, StreamFact{
					Kind:        StreamToolEnd,
					ToolID:      block.ToolUseID,
					Data:        block.Content,
					IsError:     block.IsError,
					Structured:  frame.ToolUseResult,
					Parent:      parent,
					IsSidechain: frame.IsSidechain,
				})
			}
		}
		return facts
	case "result":
		if text := strings.TrimSpace(frame.Result); text != "" {
			return []StreamFact{{Kind: StreamResult, Text: text, IsError: frame.IsError}}
		}
	}
	return nil
}

func contentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []streamBlock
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
