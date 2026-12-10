package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"jijm/internal/claude"
)

type claudeEngine struct{}

func (claudeEngine) ID() ID { return Claude }

func (claudeEngine) Capabilities() Capabilities {
	return Capabilities{Images: true}
}

func (claudeEngine) Open(ctx context.Context, opts Options) (Turn, error) {
	base := opts.claudeOptions()
	translator := &claudeTranslator{current: map[string]string{}, control: map[int]claudeControl{}}
	if opts.BotChat {
		bot, err := claude.StartBot(ctx, base)
		if err != nil {
			return nil, err
		}
		turn := newMessageTurn(bot, translator.translate)
		turn.decide = func(int, bool) error { return ErrUnsupported }
		return &botTurn{messageTurn: turn, bot: bot}, nil
	}
	session, err := claude.Start(ctx, base)
	if err != nil {
		return nil, err
	}
	translator.model = session
	turn := newMessageTurn(session, translator.translate)
	turn.decide = translator.decide
	turn.answer = translator.answer
	turn.refreshCommands = session.RefreshCapabilities
	return turn, nil
}

type botTurn struct {
	*messageTurn
	bot *claude.BotRunner
}

func (t *botTurn) BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	return t.bot.BotResult(requestID, ok, payload, errText)
}

type claudeControl struct {
	requestID string
	input     json.RawMessage
}

type claudeControlResponder interface {
	RespondControl(requestID string, response any) error
}

type claudeTranslator struct {
	mu         sync.Mutex
	model      claudeControlResponder
	current    map[string]string
	blockIndex map[string]int
	blockKnown map[string]bool
	control    map[int]claudeControl
	seq        int
	result     string
}

func (t *claudeTranslator) decide(requestID int, allow bool) error {
	t.mu.Lock()
	request, ok := t.control[requestID]
	delete(t.control, requestID)
	t.mu.Unlock()
	if !ok {
		return ErrUnsupported
	}
	if t.model == nil {
		return ErrUnsupported
	}
	var response map[string]any
	if allow {
		input := request.input
		if len(input) == 0 || string(input) == "null" {
			input = json.RawMessage(`{}`)
		}
		response = map[string]any{"behavior": "allow", "updatedInput": input}
	} else {
		response = map[string]any{"behavior": "deny", "message": "User denied this tool call"}
	}
	return t.model.RespondControl(request.requestID, response)
}

// answer resolves a pending AskUserQuestion control_request by folding the
// user's answers into updatedInput, matching the Claude CLI permission schema.
func (t *claudeTranslator) answer(requestID int, answers map[string]string) error {
	clean := make(map[string]string, len(answers))
	for question, answer := range answers {
		if question == "" || strings.TrimSpace(answer) == "" {
			continue
		}
		clean[question] = answer
	}
	if len(clean) == 0 {
		return ErrUnsupported
	}
	t.mu.Lock()
	request, ok := t.control[requestID]
	if ok {
		delete(t.control, requestID)
	}
	t.mu.Unlock()
	if !ok || t.model == nil {
		return ErrUnsupported
	}
	updatedInput := map[string]any{}
	if len(request.input) > 0 && string(request.input) != "null" {
		_ = json.Unmarshal(request.input, &updatedInput)
		if updatedInput == nil {
			updatedInput = map[string]any{}
		}
	}
	updatedInput["answers"] = clean
	return t.model.RespondControl(request.requestID, map[string]any{
		"behavior":     "allow",
		"updatedInput": updatedInput,
	})
}

func (t *claudeTranslator) translate(message claude.Message) []Event {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch message.Type {
	case "ready":
		return []Event{{Kind: Started, SessionID: message.SessionID}}
	case "commands":
		return []Event{{Kind: Commands, Commands: portCommands(message.Commands)}}
	case "models":
		return []Event{{Kind: Models, Models: portModels(message.Models)}}
	case "model":
		return []Event{{Kind: ModelCurrent, Model: message.Model}}
	case "permission_request", "question_request":
		return []Event{permissionEvent(message)}
	case "permission_expired":
		return []Event{{Kind: PermissionExpired, RequestID: message.RequestID}}
	case "context_snapshot":
		return []Event{{Kind: Usage, Usage: append(json.RawMessage(nil), message.Event...)}}
	case "turn_end":
		event := endedEvent(message)
		event.Text = t.result
		t.result = ""
		return []Event{event}
	case "bot_request":
		return []Event{{Kind: BotRequest, RequestID: message.RequestID, Op: message.Op, Args: message.Args}}
	case "error":
		return []Event{errorEvent(message)}
	case "event":
		return t.event(message.Event)
	}
	return nil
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

type claudeFrame struct {
	Type             string          `json:"type"`
	UUID             string          `json:"uuid"`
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
		Delta claudeBlock `json:"delta"`
	} `json:"event"`
	RequestID string `json:"request_id"`
	Request   *struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
	} `json:"request"`
}

func (t *claudeTranslator) event(raw json.RawMessage) []Event {
	if len(raw) == 0 {
		return nil
	}
	var frame claudeFrame
	if json.Unmarshal(raw, &frame) != nil {
		return nil
	}
	subagent := frame.IsSidechain || strings.TrimSpace(frame.ParentToolUseID) != ""
	switch frame.Type {
	case "control_request":
		if frame.Request == nil || frame.Request.Subtype != "can_use_tool" {
			return nil
		}
		t.seq++
		requestID := t.seq
		if t.control == nil {
			t.control = map[int]claudeControl{}
		}
		t.control[requestID] = claudeControl{requestID: frame.RequestID, input: frame.Request.Input}
		tool := strings.TrimSpace(frame.Request.ToolName)
		if tool == "" {
			tool = "tool"
		}
		return []Event{{
			Kind:      PermissionRequest,
			RequestID: requestID,
			ToolName:  tool,
			Data:      frame.Request.Input,
		}}
	case "stream_event":
		event := frame.Event
		if event == nil {
			return nil
		}
		switch event.Type {
		case "message_start":
			if t.current == nil {
				t.current = map[string]string{}
			}
			t.current[frame.ParentToolUseID] = event.Message.ID
			delete(t.blockIndex, frame.ParentToolUseID)
			delete(t.blockKnown, frame.ParentToolUseID)
		case "content_block_start":
			if t.blockIndex == nil {
				t.blockIndex = map[string]int{}
				t.blockKnown = map[string]bool{}
			}
			t.blockIndex[frame.ParentToolUseID] = event.Index
			t.blockKnown[frame.ParentToolUseID] = true
		case "message_stop":
			delete(t.current, frame.ParentToolUseID)
			delete(t.blockIndex, frame.ParentToolUseID)
			delete(t.blockKnown, frame.ParentToolUseID)
		case "content_block_delta":
			messageID := t.current[frame.ParentToolUseID]
			if messageID == "" || event.Delta.Type != "text_delta" || event.Delta.Text == "" {
				return nil
			}
			return []Event{{
				Kind:     TextDelta,
				ReplyID:  fmt.Sprintf("as:%s:%d", messageID, event.Index),
				Text:     event.Delta.Text,
				Subagent: subagent,
			}}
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
			return []Event{{Kind: TextFinal, ReplyID: "compact:" + frame.UUID, Text: text, Subagent: subagent}}
		}
		var blocks []claudeBlock
		if json.Unmarshal(frame.Message.Content, &blocks) != nil {
			return nil
		}
		messageID := strings.TrimSpace(frame.Message.ID)
		if messageID == "" {
			messageID = strings.TrimSpace(frame.UUID)
		}
		var events []Event
		for i, block := range blocks {
			switch block.Type {
			case "text":
				if frame.Type == "assistant" {
					index := i
					if len(blocks) == 1 && t.blockKnown[frame.ParentToolUseID] {
						index = t.blockIndex[frame.ParentToolUseID]
					}
					events = append(events, Event{
						Kind:     TextFinal,
						ReplyID:  fmt.Sprintf("as:%s:%d", messageID, index),
						Text:     block.Text,
						Subagent: subagent,
					})
					continue
				}
				// A user frame is never transcript text. The engine puts its
				// own notices there; a task notification becomes a lifecycle
				// event, and anything else is dropped where it always was.
				if note, ok := ParseTaskNotification(block.Text); ok {
					events = append(events, Event{
						Kind:   TaskUpdate,
						ToolID: note.ToolID,
						TaskID: note.TaskID,
						Status: note.Status(),
						Text:   note.Summary,
					})
				}
			case "tool_use":
				events = append(events, Event{
					Kind:     ToolStart,
					ToolID:   block.ID,
					ToolName: block.Name,
					Data:     block.Input,
					Subagent: subagent,
				})
			case "tool_result":
				status := Completed
				if block.IsError {
					status = Failed
				}
				events = append(events, Event{
					Kind:       ToolEnd,
					ToolID:     block.ToolUseID,
					Data:       block.Content,
					Status:     status,
					Structured: frame.ToolUseResult,
				})
			}
		}
		return events
	case "result":
		if text := strings.TrimSpace(frame.Result); text != "" {
			t.result = text
			if frame.IsError {
				return []Event{{Kind: Error, Scope: "models", Error: text, IsError: true}}
			}
		}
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

func (o Options) claudeOptions() claude.Options {
	return claude.Options{
		SSHLogsMCPConfig:     o.SSHLogsMCPConfig,
		Cwd:                  o.Cwd,
		Resume:               o.Resume,
		ForkSession:          o.ForkSession,
		NoSessionPersistence: o.NoSessionPersistence,
		SystemPrompt:         o.SystemPrompt,
		Model:                o.Model,
		Effort:               o.Effort,
		PermissionMode:       o.PermissionMode,
		ChatID:               o.ChatID,
		BotChat:              o.BotChat,
		BotContextProvider:   o.BotContextProvider,
		ClaudePath:           o.ClaudePath,
		Stderr:               o.Stderr,
	}
}
