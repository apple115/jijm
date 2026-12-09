package engine

import (
	"context"
	"encoding/json"
	"strings"

	"jijm/internal/claude"
	"jijm/internal/model"
)

type messageSession interface {
	Turn(ctx context.Context, text string, images ...claude.Image) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan claude.Message
}

type translateFunc func(claude.Message) []Event

type messageTurn struct {
	session         messageSession
	events          chan Event
	translate       translateFunc
	decide          func(requestID int, allow bool) error
	answer          func(requestID int, answers map[string]string) error
	refresh         func()
	refreshCommands func() error
}

func newMessageTurn(session messageSession, translate translateFunc) *messageTurn {
	t := &messageTurn{session: session, events: make(chan Event, 256), translate: translate}
	go t.forward()
	return t
}

func (t *messageTurn) forward() {
	defer close(t.events)
	for message := range t.session.Events() {
		if t.translate == nil {
			continue
		}
		for _, event := range t.translate(message) {
			if event.Kind == 0 {
				continue
			}
			t.events <- event
		}
	}
}

func (t *messageTurn) Send(ctx context.Context, text string, images ...Image) error {
	converted := make([]claude.Image, 0, len(images))
	for _, image := range images {
		converted = append(converted, claude.Image{MediaType: image.MediaType, Data: image.Data})
	}
	return t.session.Turn(ctx, text, converted...)
}

func (t *messageTurn) Interrupt(ctx context.Context) error { return t.session.Interrupt(ctx) }

func (t *messageTurn) Decide(requestID int, allow bool) error {
	if t.decide == nil {
		return ErrUnsupported
	}
	return t.decide(requestID, allow)
}

func (t *messageTurn) Answer(requestID int, answers map[string]string) error {
	if t.answer == nil {
		return ErrUnsupported
	}
	return t.answer(requestID, answers)
}

func (t *messageTurn) RefreshModels() {
	if t.refresh != nil {
		t.refresh()
	}
}

func (t *messageTurn) RefreshCommands() error {
	if t.refreshCommands == nil {
		return ErrUnsupported
	}
	return t.refreshCommands()
}

func (t *messageTurn) Events() <-chan Event { return t.events }

func (t *messageTurn) Close() error { return t.session.Close() }

func nativeTranslate(message claude.Message) []Event {
	switch message.Type {
	case "ready":
		return []Event{{Kind: Started, SessionID: message.SessionID}}
	case "engine_session":
		return []Event{{Kind: Started, SessionID: message.SessionID, EngineSession: true}}
	case "commands":
		return []Event{{Kind: Commands, Commands: portCommands(message.Commands)}}
	case "models":
		return []Event{{Kind: Models, Models: portModels(message.Models)}}
	case "model":
		return []Event{{Kind: ModelCurrent, Model: message.Model}}
	case "title":
		return []Event{{Kind: Title, Text: message.Title}}
	case "permission_request", "question_request":
		return []Event{permissionEvent(message)}
	case "permission_expired":
		return []Event{{Kind: PermissionExpired, RequestID: message.RequestID}}
	case "context_snapshot":
		return []Event{{Kind: Usage, Usage: append(json.RawMessage(nil), message.Event...)}}
	case "engine_event":
		return engineEvent(message.EngineEvent)
	case "turn_end":
		return []Event{endedEvent(message)}
	case "bot_request":
		return []Event{{Kind: BotRequest, RequestID: message.RequestID, Op: message.Op, Args: message.Args}}
	case "error":
		return []Event{errorEvent(message)}
	}
	return nil
}

func permissionEvent(message claude.Message) Event {
	event := Event{Kind: PermissionRequest, RequestID: message.RequestID}
	var payload struct {
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
		Note     string          `json:"note"`
		Reason   string          `json:"reason"`
	}
	if len(message.Payload) > 0 {
		_ = json.Unmarshal(message.Payload, &payload)
	}
	event.ToolName = strings.TrimSpace(payload.ToolName)
	if event.ToolName == "" {
		event.ToolName = "tool"
	}
	event.Data = payload.Input
	event.Note = strings.TrimSpace(payload.Note)
	if event.Note == "" {
		event.Note = strings.TrimSpace(payload.Reason)
	}
	return event
}

func endedEvent(message claude.Message) Event {
	return Event{
		Kind:      Ended,
		SessionID: message.SessionID,
		IsError:   message.IsError,
		Subtype:   message.Subtype,
		Errors:    append([]string(nil), message.Errors...),
	}
}

func errorEvent(message claude.Message) Event {
	text := strings.TrimSpace(message.Error)
	switch message.Scope {
	case "commands", "models":
		return Event{Kind: Error, Scope: message.Scope, Error: text, IsError: true}
	}
	return Event{Kind: Notice, Text: text, IsError: true}
}

func engineEvent(event *model.ChatEvent) []Event {
	if event == nil {
		return nil
	}
	switch event.Kind {
	case model.TextDelta:
		return []Event{{Kind: TextDelta, ReplyID: nativeReplyID(event.ReplyID), Text: event.Text, Subagent: event.Subagent}}
	case model.TextFinal:
		return []Event{{Kind: TextFinal, ReplyID: nativeReplyID(event.ReplyID), Text: event.Text, Subagent: event.Subagent}}
	case model.ToolStart:
		return []Event{{Kind: ToolStart, ToolID: event.ToolID, ToolName: event.ToolName, Data: event.Data, Subagent: event.Subagent}}
	case model.ToolEnd:
		return []Event{{Kind: ToolEnd, ToolID: event.ToolID, Data: event.Data, Status: event.Status, Structured: event.Structured}}
	}
	return nil
}

func nativeReplyID(replyID string) string {
	return "as:" + strings.TrimSpace(replyID) + ":0"
}

func portModels(models []claude.ModelInfo) []Model {
	if len(models) == 0 {
		return nil
	}
	out := make([]Model, 0, len(models))
	for _, model := range models {
		entry := Model{
			Value:         model.Value,
			DisplayName:   model.DisplayName,
			Description:   model.Description,
			ResolvedModel: model.ResolvedModel,
		}
		if model.Reasoning != nil {
			entry.Efforts = append([]string(nil), model.Reasoning.Efforts...)
			entry.Default = model.Reasoning.IsDefault
		}
		out = append(out, entry)
	}
	return out
}

func portCommands(commands []claude.SlashCommand) []Command {
	if len(commands) == 0 {
		return nil
	}
	out := make([]Command, 0, len(commands))
	for _, command := range commands {
		out = append(out, Command{
			Name:         command.Name,
			Description:  command.Description,
			ArgumentHint: command.ArgumentHint,
			Aliases:      append([]string(nil), command.Aliases...),
			Builtin:      command.Builtin,
		})
	}
	return out
}
