package chatengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
)

func CatalogEffortChoices(models []model.ClaudeModelInfo, model string) []string {
	for _, entry := range models {
		if entry.Reasoning != nil && ((model != "" && entry.Value == model) || (model == "" && entry.Reasoning.IsDefault)) {
			return append([]string{""}, entry.Reasoning.Efforts...)
		}
	}
	return nil
}

func OpenNativeSession(ctx context.Context, id ID, opts core.ClaudeOptions, resume, handoff string) (*MessageSession, error) {
	var engine Engine
	switch id {
	case Agy:
		engine = AgyEngine{}
	case Codex:
		engine = CodexEngine{}
	case Pi:
		engine = PiEngine{}
	default:
		return nil, fmt.Errorf("unsupported chat engine %q", string(id))
	}
	return OpenNativeSessionEngine(ctx, id, engine, opts, resume, handoff)
}

func OpenNativeSessionEngine(ctx context.Context, id ID, engine Engine, opts core.ClaudeOptions, resume, handoff string) (*MessageSession, error) {
	open := OpenOptions{
		Cwd:            opts.Cwd,
		Resume:         resume,
		PermissionMode: opts.PermissionMode,
		Instructions:   strings.TrimSpace(opts.SystemPrompt),
		Stderr:         opts.Stderr,
	}
	switch id {
	case Agy, Codex, Pi:
		open.Model = opts.Model
		open.Effort = opts.Effort
	default:
		return nil, fmt.Errorf("unsupported chat engine %q", string(id))
	}
	session, err := engine.Open(ctx, open)
	if err != nil {
		return nil, err
	}
	ms := NewMessageSession(session, handoff)
	return ms, nil
}

type MessageSession struct {
	session    Session
	events     chan model.ClaudeMessage
	turnPrefix string
	queueWake  chan struct{}

	mu      sync.Mutex
	closed  bool
	turnSeq int
	turnID  string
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
		events:     make(chan model.ClaudeMessage, 256),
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

func engineQueuedMessage(depth int) model.ClaudeMessage {
	n := depth
	return model.ClaudeMessage{Type: "queued", Queued: &n}
}

func engineToolID(turnID, toolID string) string {
	if turnID == "" || toolID == "" {
		return toolID
	}
	return turnID + ":" + toolID
}

func (o *MessageSession) Turn(ctx context.Context, text string, images ...model.ClaudeImage) error {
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

func (o *MessageSession) DecidePermission(requestID int, allow bool) error {
	session, ok := o.session.(PermissionSession)
	if !ok {
		return ErrUnsupported
	}
	return session.DecidePermission(requestID, allow)
}

func (o *MessageSession) AnswerQuestion(requestID int, answers map[string]string) error {
	session, ok := o.session.(QuestionSession)
	if !ok {
		return ErrUnsupported
	}
	return session.AnswerQuestion(requestID, answers)
}

func (o *MessageSession) RefreshModels() {
	switch session := o.session.(type) {
	case *codexSession:
		session.loadModels()
	case *piSession:
		session.loadModels()
	}
}

func (o *MessageSession) RefreshCommands() error {
	if refresher, ok := o.session.(interface{ RefreshCommands() error }); ok {
		return refresher.RefreshCommands()
	}
	return model.ErrEngineUnsupported
}

func (o *MessageSession) Close() error {
	o.mu.Lock()
	o.closed = true
	o.queue = nil
	o.mu.Unlock()
	return o.session.Close()
}

func (o *MessageSession) Events() <-chan model.ClaudeMessage { return o.events }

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

func (o *MessageSession) emit(m model.ClaudeMessage) {
	defer func() { _ = recover() }()
	o.events <- m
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

func (o *MessageSession) translateTurnEnd(event Event) []model.ClaudeMessage {
	subtype := "success"
	if event.Status != Completed {
		subtype = "error_during_execution"
		if event.Status == Canceled {
			subtype = "interrupted"
		}
	}
	end := model.ClaudeMessage{Type: "turn_end", Subtype: subtype, IsError: event.Status != Completed}
	if end.IsError && event.Error != "" {
		end.Errors = []string{event.Error}
	}
	return []model.ClaudeMessage{end}
}

func (o *MessageSession) translate(event Event) []model.ClaudeMessage {
	switch event.Kind {
	case SessionReady:
		if event.SessionID == "" {
			return []model.ClaudeMessage{{Type: "ready"}}
		}
		return []model.ClaudeMessage{
			{Type: "engine_session", SessionID: event.SessionID},
			{Type: "ready"},
		}
	case TextDelta, TextFlush, TextFinal, ToolStart, ToolEnd:
		ev := event
		if ev.Kind == ToolStart || ev.Kind == ToolEnd {
			ev.ToolID = engineToolID(event.TurnID, event.ToolID)
			if ev.Kind == ToolEnd && len(ev.Data) == 0 {
				ev.Data = json.RawMessage(`""`)
			}
		}
		return []model.ClaudeMessage{{Type: "engine_event", EngineEvent: &ev}}
	case TurnEnd:
		o.mu.Lock()
		if o.turnID == event.TurnID {
			o.turnID = ""
		}
		o.mu.Unlock()
		return o.translateTurnEnd(event)
	case ModelList:
		if event.Error != "" {
			return []model.ClaudeMessage{{Type: "error", Scope: "models", Error: event.Error}}
		}
		var models []model.ClaudeModelInfo
		for _, m := range event.Models {
			info := model.ClaudeModelInfo{Value: m.ID, DisplayName: m.Name, Description: m.Description}
			if m.ReasoningEfforts != nil || m.IsDefault {
				info.Reasoning = &model.ClaudeModelReasoning{Efforts: m.ReasoningEfforts, IsDefault: m.IsDefault}
			}
			models = append(models, info)
		}
		return []model.ClaudeMessage{{Type: "models", Models: models}}
	case ModelCurrent:
		if event.Model == "" {
			return nil
		}
		return []model.ClaudeMessage{{Type: "model", Model: event.Model}}
	case CommandList:
		commands := make([]model.ClaudeSlashCommand, 0, len(event.Commands))
		for _, command := range event.Commands {
			commands = append(commands, model.ClaudeSlashCommand{
				Name:         command.Name,
				Description:  command.Description,
				ArgumentHint: command.ArgumentHint,
				Aliases:      append([]string(nil), command.Aliases...),
				Builtin:      command.Builtin,
			})
		}
		return []model.ClaudeMessage{{Type: "commands", Commands: commands}}
	case PermissionRequest:
		payload, err := json.Marshal(map[string]any{
			"tool_name": event.ToolName,
			"input":     event.Data,
			"note":      event.Note,
		})
		if err != nil {
			return nil
		}
		return []model.ClaudeMessage{{Type: "permission_request", RequestID: event.RequestID, Payload: payload}}
	case PermissionExpired:
		return []model.ClaudeMessage{{Type: "permission_expired", RequestID: event.RequestID}}
	case Failure:
		return []model.ClaudeMessage{{Type: "error", Scope: "engine_notice", Error: event.Error}}
	}
	return nil
}
