package engine

import (
	"context"
	"strings"

	"jijm/internal/core"
	"jijm/internal/model"
)

type messageSession interface {
	Turn(ctx context.Context, text string, images ...model.ClaudeImage) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan model.ClaudeMessage
}

type translateFunc func(model.ClaudeMessage) []Event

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
	converted := make([]model.ClaudeImage, 0, len(images))
	for _, image := range images {
		converted = append(converted, model.ClaudeImage{MediaType: image.MediaType, Data: image.Data})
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

func nativeTranslate(message model.ClaudeMessage) []Event {
	var events []Event
	for _, fact := range core.ParseClaudeMessage(message) {
		switch fact.Kind {
		case model.StreamSessionReady:
			events = append(events, Event{Kind: Started, SessionID: fact.SessionID, EngineSession: fact.EngineSession})
		case model.StreamTurnEnd:
			events = append(events, endedEvent(fact))
		case model.StreamEngineEvent:
			events = append(events, engineEvent(fact.EngineEvent)...)
		default:
			if event, ok := translatedEvent(fact); ok {
				events = append(events, event)
			}
		}
	}
	return events
}

func translatedEvent(fact model.StreamFact) (Event, bool) {
	switch fact.Kind {
	case model.StreamCommands:
		return Event{Kind: Commands, Commands: portCommands(fact.Commands)}, true
	case model.StreamModels:
		return Event{Kind: Models, Models: portModels(fact.Models)}, true
	case model.StreamModelCurrent:
		return Event{Kind: ModelCurrent, Model: fact.Model}, true
	case model.StreamPermissionRequest:
		return Event{Kind: PermissionRequest, RequestID: fact.RequestID, ToolName: fact.ToolName, Data: fact.Data, Note: fact.Note}, true
	case model.StreamPermissionExpired:
		return Event{Kind: PermissionExpired, RequestID: fact.RequestID}, true
	case model.StreamUsage:
		return Event{Kind: Usage, Usage: fact.Usage}, true
	case model.StreamBotRequest:
		return Event{Kind: BotRequest, RequestID: fact.RequestID, Op: fact.Op, Args: fact.Args}, true
	case model.StreamError:
		if fact.Scope == "commands" || fact.Scope == "models" {
			return Event{Kind: Error, Scope: fact.Scope, Error: fact.Error, IsError: true}, true
		}
		return Event{Kind: Notice, Text: fact.Error, IsError: true}, true
	}
	return Event{}, false
}

func endedEvent(fact model.StreamFact) Event {
	return Event{
		Kind:      Ended,
		SessionID: fact.SessionID,
		IsError:   fact.IsError,
		Subtype:   fact.Subtype,
		Errors:    fact.Errors,
		Silence:   fact.Silence,
		HoldNote:  fact.HoldNote,
	}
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

func portModels(models []model.ClaudeModelInfo) []Model {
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

func portCommands(commands []model.ClaudeSlashCommand) []Command {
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
