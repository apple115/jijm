package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"jijm/internal/core"
	"jijm/internal/model"
)

type claudeEngine struct{}

func (claudeEngine) ID() ID { return Claude }

func (claudeEngine) Capabilities() Capabilities {
	return Capabilities{Images: true}
}

func (claudeEngine) Open(ctx context.Context, opts Options) (Turn, error) {
	if claudeStarter == nil {
		return nil, ErrUnsupported
	}
	base := claudeOptions(opts)
	translator := &claudeTranslator{control: map[int]claudeControl{}}
	if opts.BotChat {
		bot, err := claudeStarter.StartBot(ctx, base)
		if err != nil {
			return nil, err
		}
		turn := newMessageTurn(bot, translator.translate)
		turn.decide = func(int, bool) error { return ErrUnsupported }
		return &botTurn{messageTurn: turn, bot: bot}, nil
	}
	session, err := claudeStarter.Start(ctx, base)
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
	bot core.ClaudeBotSession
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
	mu      sync.Mutex
	model   claudeControlResponder
	parser  core.ClaudeStreamParser
	control map[int]claudeControl
	seq     int
	result  string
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

func (t *claudeTranslator) translate(message model.ClaudeMessage) []Event {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.mapFacts(t.parser.Parse(message))
}

func (t *claudeTranslator) event(raw json.RawMessage) []Event {
	return t.mapFacts(t.parser.ParseEvent(raw))
}

func (t *claudeTranslator) mapFacts(facts []model.StreamFact) []Event {
	var events []Event
	for _, fact := range facts {
		switch fact.Kind {
		case model.StreamSessionReady:
			if !fact.EngineSession {
				events = append(events, Event{Kind: Started, SessionID: fact.SessionID})
			}
		case model.StreamTurnStart:
			events = append(events, Event{Kind: TurnStart, Subtype: fact.Subtype})
		case model.StreamTurnEnd:
			event := endedEvent(fact)
			event.Text = t.result
			t.result = ""
			events = append(events, event)
		case model.StreamTextDelta:
			events = append(events, Event{
				Kind:     TextDelta,
				ReplyID:  fmt.Sprintf("as:%s:%d", fact.MessageID, fact.Index),
				Text:     fact.Text,
				Subagent: engineSubagent(fact),
			})
		case model.StreamTextFinal:
			events = append(events, engineTextFinal(fact))
		case model.StreamUserText:
			if note, ok := ParseTaskNotification(fact.Text); ok {
				events = append(events, Event{
					Kind:   TaskUpdate,
					ToolID: note.ToolID,
					TaskID: note.TaskID,
					Status: note.Status(),
					Text:   note.Summary,
				})
			}
		case model.StreamToolStart:
			events = append(events, Event{
				Kind:     ToolStart,
				ToolID:   fact.ToolID,
				ToolName: fact.ToolName,
				Data:     fact.Data,
				Subagent: engineSubagent(fact),
			})
		case model.StreamToolEnd:
			status := Completed
			if fact.IsError {
				status = Failed
			}
			events = append(events, Event{
				Kind:       ToolEnd,
				ToolID:     fact.ToolID,
				Data:       fact.Data,
				Status:     status,
				Structured: fact.Structured,
			})
		case model.StreamControlRequest:
			t.seq++
			requestID := t.seq
			if t.control == nil {
				t.control = map[int]claudeControl{}
			}
			t.control[requestID] = claudeControl{requestID: fact.ControlID, input: fact.Data}
			events = append(events, Event{
				Kind:      PermissionRequest,
				RequestID: requestID,
				ToolName:  fact.ToolName,
				Data:      fact.Data,
			})
		case model.StreamResult:
			t.result = fact.Text
			if fact.IsError {
				events = append(events, Event{Kind: Error, Scope: "models", Error: fact.Text, IsError: true})
			}
		default:
			if event, ok := translatedEvent(fact); ok {
				events = append(events, event)
			}
		}
	}
	return events
}

func engineSubagent(fact model.StreamFact) bool {
	return fact.IsSidechain || strings.TrimSpace(fact.Parent) != ""
}

func engineTextFinal(fact model.StreamFact) Event {
	if fact.Compact {
		return Event{Kind: TextFinal, ReplyID: "compact:" + fact.UUID, Text: fact.Text, Subagent: engineSubagent(fact)}
	}
	messageID := strings.TrimSpace(fact.MessageID)
	if messageID == "" {
		messageID = strings.TrimSpace(fact.UUID)
	}
	index := fact.BlockIndex
	if fact.BlockCount == 1 && fact.StreamKnown {
		index = fact.StreamIndex
	}
	return Event{
		Kind:     TextFinal,
		ReplyID:  fmt.Sprintf("as:%s:%d", messageID, index),
		Text:     fact.Text,
		Subagent: engineSubagent(fact),
	}
}

func claudeOptions(o Options) core.ClaudeOptions {
	return core.ClaudeOptions{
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
		BoardSocketPath:      o.BoardSocketPath,
		BotChat:              o.BotChat,
		BotContextProvider:   o.BotContextProvider,
		ClaudePath:           o.ClaudePath,
		Stderr:               o.Stderr,
	}
}
