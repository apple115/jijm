package chatengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"jijm/internal/claude"
)

// CodexEffortChoices returns the advertised choices for the selected model.
// An empty model uses the catalog default when no effective ID is known.
func CodexEffortChoices(models []claude.ModelInfo, model string) []string {
	for _, entry := range models {
		if entry.Reasoning != nil && ((model != "" && entry.Value == model) || (model == "" && entry.Reasoning.IsDefault)) {
			return append([]string{""}, entry.Reasoning.Efforts...)
		}
	}
	return nil
}

func OpenNativeSession(ctx context.Context, id ID, opts claude.Options, resume, handoff string) (*MessageSession, error) {
	open := OpenOptions{
		Cwd:            opts.Cwd,
		Resume:         resume,
		PermissionMode: opts.PermissionMode,
		Instructions:   strings.TrimSpace(opts.SystemPrompt),
		Stderr:         opts.Stderr,
	}
	var engine Engine
	switch id {
	case Agy:
		open.Model = opts.Model
		open.Effort = opts.Effort
		engine = AgyEngine{}
	case Codex:
		open.Model = opts.Model
		open.Effort = opts.Effort
		engine = CodexEngine{}
	default:
		return nil, fmt.Errorf("unsupported chat engine %q", string(id))
	}
	session, err := engine.Open(ctx, open)
	if err != nil {
		return nil, err
	}
	return NewMessageSession(session, handoff), nil
}

type MessageSession struct {
	session    Session
	events     chan claude.Message
	turnPrefix string
	queueWake  chan struct{}

	mu      sync.Mutex
	closed  bool
	turnSeq int
	turnID  string
	reply   string
	handoff string
	queue   []TurnInput
}

func newEngineTurnPrefix() string {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("%x", time.Now().UnixNano())
}

func NewMessageSession(session Session, handoff string) *MessageSession {
	sidecar := &MessageSession{
		session:    session,
		events:     make(chan claude.Message, 256),
		turnPrefix: newEngineTurnPrefix(),
		queueWake:  make(chan struct{}, 1),
		handoff:    handoff,
	}
	go sidecar.forward()
	return sidecar
}

func (o *MessageSession) nextTurnIDLocked() string {
	o.turnSeq++
	return fmt.Sprintf("engine-%s-%d", o.turnPrefix, o.turnSeq)
}

func (o *MessageSession) wakeQueue() {
	select {
	case o.queueWake <- struct{}{}:
	default:
	}
}

func engineQueuedMessage(depth int) claude.Message {
	n := depth
	return claude.Message{Type: "queued", Queued: &n}
}

func engineToolID(turnID, toolID string) string {
	if turnID == "" || toolID == "" {
		return toolID
	}
	return turnID + ":" + toolID
}

func (o *MessageSession) Turn(ctx context.Context, text string, images ...claude.Image) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	converted := make([]Image, 0, len(images))
	for _, image := range images {
		converted = append(converted, Image{MediaType: image.MediaType, Data: image.Data})
	}
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return ErrClosed
	}
	turn := TurnInput{
		ID:      o.nextTurnIDLocked(),
		Text:    text,
		Handoff: o.handoff,
		Images:  converted,
	}
	o.handoff = ""
	if o.turnID != "" {
		o.queue = append(o.queue, turn)
		o.mu.Unlock()
		o.wakeQueue()
		return nil
	}
	o.turnID = turn.ID
	o.mu.Unlock()
	if err := o.session.Send(ctx, turn); err != nil {
		o.mu.Lock()
		if o.turnID == turn.ID {
			o.turnID = ""
		}
		if o.handoff == "" {
			o.handoff = turn.Handoff
		}
		wake := !o.closed && len(o.queue) > 0
		o.mu.Unlock()
		if wake {
			o.wakeQueue()
		}
		return err
	}
	return nil
}

func (o *MessageSession) Interrupt(ctx context.Context) error {
	o.mu.Lock()
	turnID := o.turnID
	o.mu.Unlock()
	return o.session.Stop(ctx, turnID)
}

func (o *MessageSession) SetModel(string, int) error { return nil }

func (o *MessageSession) RefreshModels() {
	if session, ok := o.session.(*codexSession); ok {
		session.loadModels()
	}
}

func (o *MessageSession) DecidePermission(requestID int, allow bool) error {
	responder, ok := o.session.(PermissionResponder)
	if !ok {
		return errors.New("当前引擎不支持权限决定")
	}
	return responder.DecidePermission(requestID, allow)
}

func (o *MessageSession) Close() error {
	o.mu.Lock()
	o.closed = true
	o.queue = nil
	o.mu.Unlock()
	return o.session.Close()
}

func (o *MessageSession) Events() <-chan claude.Message { return o.events }

func (o *MessageSession) forward() {
	defer func() {
		o.mu.Lock()
		o.closed = true
		o.queue = nil
		o.mu.Unlock()
		close(o.events)
	}()
	src := o.session.Events()
	for {
		select {
		case event, ok := <-src:
			if !ok {
				return
			}
			if event.Kind == TurnEnd {
				o.handleTurnEnd(event)
				continue
			}
			for _, message := range o.translate(event) {
				o.events <- message
			}
		case <-o.queueWake:
			o.syncQueue()
		}
	}
}

func (o *MessageSession) syncQueue() {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	if o.turnID != "" {
		depth := len(o.queue)
		o.mu.Unlock()
		o.events <- engineQueuedMessage(depth)
		return
	}
	if len(o.queue) == 0 {
		o.mu.Unlock()
		return
	}
	next := o.queue[0]
	o.queue = o.queue[1:]
	o.turnID = next.ID
	queuedAfter := len(o.queue)
	o.mu.Unlock()
	o.dispatchQueuedTurn(next, queuedAfter)
}

func (o *MessageSession) handleTurnEnd(event Event) {
	o.mu.Lock()
	var (
		queuedBefore int
		queuedAfter  int
		next         TurnInput
		hasNext      bool
	)
	if o.turnID == event.TurnID {
		o.turnID = ""
		o.reply = ""
		queuedBefore = len(o.queue)
		if !o.closed && queuedBefore > 0 {
			next = o.queue[0]
			o.queue = o.queue[1:]
			o.turnID = next.ID
			queuedAfter = len(o.queue)
			hasNext = true
		}
	}
	o.mu.Unlock()

	if hasNext {
		o.events <- engineQueuedMessage(queuedBefore)
	}
	for _, message := range o.translateTurnEnd(event) {
		o.events <- message
	}
	if hasNext {
		o.dispatchQueuedTurn(next, queuedAfter)
	}
}

func (o *MessageSession) dispatchQueuedTurn(next TurnInput, queuedAfter int) {
	sendCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := o.session.Send(sendCtx, next)
	cancel()
	if err != nil {
		o.mu.Lock()
		if o.turnID == next.ID {
			o.turnID = ""
		}
		o.queue = nil
		o.mu.Unlock()
		o.events <- engineQueuedMessage(0)
		for _, message := range o.translateTurnEnd(Event{
			Kind:   TurnEnd,
			TurnID: next.ID,
			Status: Failed,
			Error:  err.Error(),
		}) {
			o.events <- message
		}
		return
	}
	o.events <- engineQueuedMessage(queuedAfter)
	o.mu.Lock()
	currentDepth := len(o.queue)
	o.mu.Unlock()
	if currentDepth != queuedAfter {
		o.events <- engineQueuedMessage(currentDepth)
	}
}

func (o *MessageSession) translateTurnEnd(event Event) []claude.Message {
	subtype := "success"
	if event.Status != Completed {
		subtype = "error_during_execution"
		if event.Status == Canceled {
			subtype = "interrupted"
		}
	}
	result, _ := json.Marshal(map[string]any{
		"type": "result", "subtype": subtype, "is_error": event.Status != Completed,
		"result": event.Error,
	})
	end := claude.Message{Type: "turn_end", Subtype: subtype, IsError: event.Status != Completed}
	if end.IsError && event.Error != "" {
		end.Errors = []string{event.Error}
	}
	return []claude.Message{{Type: "event", Event: result}, end}
}

func (o *MessageSession) translate(event Event) []claude.Message {
	switch event.Kind {
	case SessionReady:
		if event.SessionID == "" {
			return []claude.Message{{Type: "ready"}}
		}
		return []claude.Message{
			{Type: "engine_session", SessionID: event.SessionID},
			{Type: "ready"},
		}
	case TextDelta:
		events := o.announceReply(event.ReplyID)
		delta, _ := json.Marshal(map[string]any{
			"type": "stream_event",
			"event": map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": event.Text},
			},
		})
		return append(events, claude.Message{Type: "event", Event: delta})
	case TextFlush:
		events := o.announceReply(event.ReplyID)
		stop, _ := json.Marshal(map[string]any{
			"type":  "stream_event",
			"event": map[string]any{"type": "content_block_stop", "index": 0},
		})
		return append(events, claude.Message{Type: "event", Event: stop})
	case TextFinal:
		frame, _ := json.Marshal(map[string]any{
			"type": "assistant",
			"uuid": event.ReplyID,
			"message": map[string]any{
				"id":      event.ReplyID,
				"role":    "assistant",
				"content": []any{map[string]any{"type": "text", "text": event.Text}},
			},
		})
		return []claude.Message{{Type: "event", Event: frame}}
	case ToolStart:
		toolID := engineToolID(event.TurnID, event.ToolID)
		frame, _ := json.Marshal(map[string]any{
			"type": "assistant",
			"uuid": "tool:" + toolID,
			"message": map[string]any{
				"role": "assistant",
				"content": []any{map[string]any{
					"type": "tool_use", "id": toolID, "name": event.ToolName, "input": event.Data,
				}},
			},
		})
		return []claude.Message{{Type: "event", Event: frame}}
	case ToolEnd:
		toolID := engineToolID(event.TurnID, event.ToolID)
		content := event.Data
		if len(content) == 0 {
			content = json.RawMessage(`""`)
		}
		frame, _ := json.Marshal(map[string]any{
			"type": "user",
			"message": map[string]any{
				"role": "user",
				"content": []any{map[string]any{
					"type": "tool_result", "tool_use_id": toolID, "content": content, "is_error": event.Status == Failed,
				}},
			},
			"tool_use_result": content,
		})
		return []claude.Message{{Type: "event", Event: frame}}
	case TurnEnd:
		o.mu.Lock()
		if o.turnID == event.TurnID {
			o.turnID = ""
			o.reply = ""
		}
		o.mu.Unlock()
		return o.translateTurnEnd(event)
	case ModelList:
		if event.Error != "" {
			return []claude.Message{{Type: "error", Scope: "models", Error: event.Error}}
		}
		var models []claude.ModelInfo
		for _, model := range event.Models {
			info := claude.ModelInfo{Value: model.ID, DisplayName: model.Name, Description: model.Description}
			if model.ReasoningEfforts != nil || model.IsDefault {
				info.Reasoning = &claude.ModelReasoning{Efforts: model.ReasoningEfforts, IsDefault: model.IsDefault}
			}
			models = append(models, info)
		}
		return []claude.Message{{Type: "models", Models: models}}
	case ModelCurrent:
		if event.Model == "" {
			return nil
		}
		return []claude.Message{{Type: "model", Model: event.Model}}
	case PermissionRequest:
		toolID := engineToolID(event.TurnID, event.ToolID)
		payload, _ := json.Marshal(map[string]any{
			"tool_name":   event.ToolName,
			"tool_use_id": toolID,
			"input":       event.Data,
			"note":        event.Text,
		})
		return []claude.Message{{
			Type:      "permission_request",
			RequestID: event.RequestID,
			Payload:   payload,
		}}
	case PermissionExpired:
		return []claude.Message{{
			Type:      "permission_expired",
			RequestID: event.RequestID,
		}}
	case Failure:
		return []claude.Message{{Type: "error", Scope: "engine_notice", Error: event.Error}}
	}
	return nil
}

func (o *MessageSession) announceReply(reply string) []claude.Message {
	if reply == "" {
		return nil
	}
	o.mu.Lock()
	changed := o.reply != reply
	o.reply = reply
	o.mu.Unlock()
	if !changed {
		return nil
	}
	start, _ := json.Marshal(map[string]any{
		"type":  "stream_event",
		"event": map[string]any{"type": "message_start", "message": map[string]any{"id": reply}},
	})
	return []claude.Message{{Type: "event", Event: start}}
}
