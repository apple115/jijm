package chatengine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

type CodexEngine struct {
	Path string
}

type codexRPC struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

type codexPendingPerm struct {
	rpcID       json.RawMessage
	method      string
	permissions json.RawMessage
}

type codexSession struct {
	*process
	mu           sync.Mutex
	requestID    int
	waiting      map[string]func(codexRPC)
	thread       string
	turn         string
	nativeTurn   string
	stopping     bool
	model        string
	effort       string
	permSeq      int
	pendingPerms map[int]codexPendingPerm
}

func (e CodexEngine) Open(ctx context.Context, opts OpenOptions) (Session, error) {
	p, err := startProcess(ctx, Codex, e.Path, []string{"app-server", "--stdio"}, opts)
	if err != nil {
		return nil, err
	}
	s := &codexSession{
		process:      p,
		waiting:      make(map[string]func(codexRPC)),
		pendingPerms: make(map[int]codexPendingPerm),
		model:        opts.Model,
		effort:       opts.Effort,
	}
	go p.run(s.read, s.finished)
	openCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if err := s.call(openCtx, "initialize", map[string]any{"clientInfo": map[string]string{"name": "jijm", "title": "jijm", "version": "1"}}, nil); err != nil {
		p.cancel()
		return nil, err
	}
	if err := p.write(codexRPC{Method: "initialized"}); err != nil {
		p.cancel()
		return nil, err
	}
	params := make(map[string]any)
	for key, value := range map[string]string{"cwd": opts.Cwd, "model": opts.Model, "developerInstructions": opts.Instructions} {
		if value != "" {
			params[key] = value
		}
	}
	switch opts.PermissionMode {
	case "bypassPermissions":
		params["approvalPolicy"] = "never"
		params["sandbox"] = "danger-full-access"
	case "auto":
		params["approvalPolicy"] = "on-request"
		params["approvalsReviewer"] = "auto_review"
	}
	method := "thread/start"
	if opts.Resume != "" {
		method = "thread/resume"
		params["threadId"] = opts.Resume
		params["excludeTurns"] = true
	}
	var result struct {
		Model  string `json:"model"`
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := s.call(openCtx, method, params, &result); err != nil {
		p.cancel()
		return nil, err
	}
	if result.Thread.ID == "" {
		p.cancel()
		return nil, fmt.Errorf("Codex returned an empty thread ID")
	}
	s.mu.Lock()
	s.thread = result.Thread.ID
	s.mu.Unlock()
	if result.Model != "" {
		s.emit(Event{Kind: ModelCurrent, Model: result.Model})
	}
	s.emit(Event{Kind: SessionReady, SessionID: result.Thread.ID})
	go s.loadModels()
	return s, nil
}

func (s *codexSession) request(method string, params any, receive func(codexRPC)) (string, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.waiting == nil {
		s.mu.Unlock()
		return "", ErrClosed
	}
	s.requestID++
	id := fmt.Sprint(s.requestID)
	s.waiting[id] = receive
	s.mu.Unlock()
	err = s.write(codexRPC{ID: json.RawMessage(id), Method: method, Params: data})
	if err != nil {
		s.forget(id)
	}
	return id, err
}

func (s *codexSession) forget(id string) {
	s.mu.Lock()
	delete(s.waiting, id)
	s.mu.Unlock()
}

func (s *codexSession) call(ctx context.Context, method string, params any, out any) error {
	reply := make(chan codexRPC, 1)
	id, err := s.request(method, params, func(msg codexRPC) { reply <- msg })
	if err != nil {
		return err
	}
	defer s.forget(id)
	select {
	case result := <-reply:
		if len(result.Error) != 0 && string(result.Error) != "null" {
			return fmt.Errorf("Codex %s: %s", method, protocolError(result.Error))
		}
		if out != nil {
			return json.Unmarshal(result.Result, out)
		}
		return nil
	case <-s.ctx.Done():
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *codexSession) loadModels() {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	var out struct {
		Data []struct {
			Model       string `json:"model"`
			Name        string `json:"displayName"`
			Description string `json:"description"`
			Hidden      bool   `json:"hidden"`
			IsDefault   bool   `json:"isDefault"`
			Efforts     []struct {
				Value string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if err := s.call(ctx, "model/list", map[string]int{"limit": 100}, &out); err != nil {
		s.emit(Event{Kind: ModelList, Error: err.Error()})
		return
	}
	var models []Model
	for _, model := range out.Data {
		if model.Model != "" && !model.Hidden {
			entry := Model{ID: model.Model, Name: model.Name, Description: model.Description, IsDefault: model.IsDefault}
			for _, effort := range model.Efforts {
				if effort.Value != "" {
					entry.ReasoningEfforts = append(entry.ReasoningEfforts, effort.Value)
				}
			}
			models = append(models, entry)
		}
	}
	s.emit(Event{Kind: ModelList, Models: models})
}

func (s *codexSession) Send(ctx context.Context, turn TurnInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.turn != "" {
		s.mu.Unlock()
		return ErrBusy
	}
	thread := s.thread
	s.turn, s.nativeTurn, s.stopping = turn.ID, "", false
	s.mu.Unlock()
	input := make([]map[string]any, 0, 1+len(turn.Images))
	if prompt := turn.Prompt(); prompt != "" || len(turn.Images) == 0 {
		input = append(input, map[string]any{"type": "text", "text": prompt, "text_elements": []any{}})
	}
	for _, image := range turn.Images {
		url := "data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data)
		input = append(input, map[string]any{"type": "image", "url": url})
	}
	params := map[string]any{"threadId": thread, "input": input}
	if s.model != "" {
		params["model"] = s.model
	}
	if s.effort != "" {
		params["effort"] = s.effort
	}
	_, err := s.request("turn/start", params, func(msg codexRPC) {
		if len(msg.Error) != 0 && string(msg.Error) != "null" {
			s.end(turn.ID, Failed, protocolError(msg.Error))
			return
		}
		var started struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Result, &started) == nil {
			s.setNativeTurn(turn.ID, started.Turn.ID)
		}
	})
	if err != nil {
		s.mu.Lock()
		if s.turn == turn.ID {
			s.turn = ""
		}
		s.mu.Unlock()
	}
	return err
}

func (s *codexSession) Stop(ctx context.Context, turnID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.turn == "" || turnID != "" && turnID != s.turn {
		s.mu.Unlock()
		return nil
	}
	s.stopping = true
	activeTurn := s.turn
	thread, turn := s.thread, s.nativeTurn
	pending := s.drainPendingPermsLocked()
	s.mu.Unlock()
	for _, item := range pending {
		_ = s.write(codexRPC{ID: item.perm.rpcID, Result: codexCancelResult(item.perm)})
		s.emit(Event{Kind: PermissionExpired, TurnID: activeTurn, RequestID: item.id})
	}
	if turn == "" {
		return nil
	}
	return s.interrupt(thread, turn)
}

func (s *codexSession) DecidePermission(requestID int, allow bool) error {
	s.mu.Lock()
	pending, ok := s.pendingPerms[requestID]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("permission request %d is no longer pending", requestID)
	}
	delete(s.pendingPerms, requestID)
	s.mu.Unlock()

	result := codexDecisionResult(pending, allow)
	if err := s.write(codexRPC{ID: pending.rpcID, Result: result}); err != nil {
		s.mu.Lock()
		if s.ctx == nil || s.ctx.Err() == nil {
			s.pendingPerms[requestID] = pending
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

type codexDrainedPerm struct {
	id   int
	perm codexPendingPerm
}

func (s *codexSession) drainPendingPermsLocked() []codexDrainedPerm {
	if len(s.pendingPerms) == 0 {
		return nil
	}
	out := make([]codexDrainedPerm, 0, len(s.pendingPerms))
	for id, perm := range s.pendingPerms {
		out = append(out, codexDrainedPerm{id: id, perm: perm})
		delete(s.pendingPerms, id)
	}
	return out
}

func codexDecisionResult(perm codexPendingPerm, allow bool) json.RawMessage {
	switch perm.method {
	case "item/permissions/requestApproval":
		if allow && len(perm.permissions) != 0 && string(perm.permissions) != "null" {
			b, _ := json.Marshal(map[string]any{"permissions": perm.permissions, "scope": "turn"})
			return b
		}
		return json.RawMessage(`{"permissions":{},"scope":"turn"}`)
	default:
		if allow {
			return json.RawMessage(`{"decision":"accept"}`)
		}
		return json.RawMessage(`{"decision":"decline"}`)
	}
}

func codexCancelResult(perm codexPendingPerm) json.RawMessage {
	switch perm.method {
	case "item/permissions/requestApproval":
		return json.RawMessage(`{"permissions":{},"scope":"turn"}`)
	default:
		return json.RawMessage(`{"decision":"cancel"}`)
	}
}

func (s *codexSession) interrupt(thread, turn string) error {
	_, err := s.request("turn/interrupt", map[string]string{"threadId": thread, "turnId": turn}, func(msg codexRPC) {
		if len(msg.Error) != 0 && string(msg.Error) != "null" {
			s.emit(Event{Kind: Failure, Error: protocolError(msg.Error)})
		}
	})
	return err
}

func (s *codexSession) setNativeTurn(turn, native string) {
	if native == "" {
		return
	}
	s.mu.Lock()
	if s.turn != turn || s.nativeTurn != "" {
		s.mu.Unlock()
		return
	}
	s.nativeTurn = native
	thread, stopping := s.thread, s.stopping
	s.mu.Unlock()
	if stopping {
		_ = s.interrupt(thread, native)
	}
}

func (s *codexSession) read(line []byte) {
	var msg codexRPC
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	if len(msg.ID) != 0 {
		if msg.Method != "" {
			s.respond(msg)
			return
		}
		id := string(msg.ID)
		s.mu.Lock()
		receive := s.waiting[id]
		delete(s.waiting, id)
		s.mu.Unlock()
		if receive != nil {
			receive(msg)
		}
		return
	}
	var event struct {
		ThreadID string          `json:"threadId"`
		TurnID   string          `json:"turnId"`
		ItemID   string          `json:"itemId"`
		Delta    string          `json:"delta"`
		Item     json.RawMessage `json:"item"`
		Turn     struct {
			ID     string          `json:"id"`
			Status string          `json:"status"`
			Error  json.RawMessage `json:"error"`
		} `json:"turn"`
	}
	if json.Unmarshal(msg.Params, &event) != nil {
		return
	}
	s.mu.Lock()
	thread, turn, native := s.thread, s.turn, s.nativeTurn
	s.mu.Unlock()
	if thread == "" || thread != event.ThreadID || turn == "" || native != "" && event.TurnID != "" && native != event.TurnID {
		return
	}
	switch msg.Method {
	case "turn/started":
		s.setNativeTurn(turn, event.Turn.ID)
	case "item/agentMessage/delta":
		s.emit(Event{Kind: TextDelta, ReplyID: "as:codex:" + turn + ":" + event.ItemID, TurnID: turn, Text: event.Delta})
	case "item/started", "item/completed":
		s.readItem(turn, event.Item, msg.Method == "item/completed")
	case "turn/completed":
		if native != "" && native != event.Turn.ID {
			return
		}
		status := Failed
		switch event.Turn.Status {
		case "completed":
			status = Completed
		case "interrupted", "canceled":
			status = Canceled
		}
		s.end(turn, status, protocolError(event.Turn.Error))
	}
}

func (s *codexSession) readItem(turnID string, raw json.RawMessage, done bool) {
	var item struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Text    string `json:"text"`
		Command string `json:"command"`
		Status  string `json:"status"`
		Output  string `json:"aggregatedOutput"`
	}
	if json.Unmarshal(raw, &item) != nil || item.ID == "" {
		return
	}
	if item.Type == "agentMessage" && done {
		s.emit(Event{Kind: TextFinal, ReplyID: "as:codex:" + turnID + ":" + item.ID, TurnID: turnID, Text: item.Text})
		return
	}
	var name string
	switch item.Type {
	case "commandExecution":
		name = "Bash"
	case "fileChange":
		name = "Edit"
	case "mcpToolCall", "dynamicToolCall", "webSearch":
		name = item.Type
	default:
		return
	}
	if done {
		status := Completed
		if item.Status == "failed" || item.Status == "declined" {
			status = Failed
		}
		data, _ := json.Marshal(item.Output)
		s.emit(Event{Kind: ToolEnd, ToolID: item.ID, TurnID: turnID, Status: status, Data: data})
		return
	}
	s.emit(Event{Kind: ToolStart, ToolID: item.ID, ToolName: name, TurnID: turnID, Data: raw})
}

func (s *codexSession) respond(msg codexRPC) {
	switch msg.Method {
	case "item/commandExecution/requestApproval":
		var params struct {
			ItemID  string `json:"itemId"`
			Command string `json:"command"`
			Cwd     string `json:"cwd"`
			Reason  string `json:"reason"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		data := msg.Params
		if params.Command != "" {
			data, _ = json.Marshal(map[string]string{"command": params.Command})
		}
		s.queuePermission(msg.ID, msg.Method, nil, params.ItemID, "Bash", params.Reason, data)
	case "item/fileChange/requestApproval":
		var params struct {
			ItemID    string `json:"itemId"`
			GrantRoot string `json:"grantRoot"`
			Reason    string `json:"reason"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		data := msg.Params
		if params.GrantRoot != "" {
			data, _ = json.Marshal(map[string]string{"file_path": params.GrantRoot})
		}
		s.queuePermission(msg.ID, msg.Method, nil, params.ItemID, "Edit", params.Reason, data)
	case "item/permissions/requestApproval":
		var params struct {
			ItemID      string          `json:"itemId"`
			Permissions json.RawMessage `json:"permissions"`
			Reason      string          `json:"reason"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		data := params.Permissions
		if len(data) == 0 {
			data = msg.Params
		}
		s.queuePermission(msg.ID, msg.Method, params.Permissions, params.ItemID, "Permissions", params.Reason, data)
	case "item/tool/requestUserInput":
		_ = s.write(codexRPC{ID: msg.ID, Result: json.RawMessage(`{"answers":{}}`)})
		s.emit(Event{Kind: Failure, Error: "Codex 请求交互式输入，当前聊天暂不支持此操作"})
	default:
		_ = s.write(codexRPC{ID: msg.ID, Error: json.RawMessage(`{"code":-32601,"message":"Client capability unavailable"}`)})
	}
}

func (s *codexSession) queuePermission(rpcID json.RawMessage, method string, perms json.RawMessage, toolID, toolName, reason string, data json.RawMessage) {
	s.mu.Lock()
	turn := s.turn
	s.permSeq++
	reqID := s.permSeq
	if s.pendingPerms == nil {
		s.pendingPerms = make(map[int]codexPendingPerm)
	}
	s.pendingPerms[reqID] = codexPendingPerm{
		rpcID:       rpcID,
		method:      method,
		permissions: perms,
	}
	s.mu.Unlock()
	s.emit(Event{
		Kind:      PermissionRequest,
		TurnID:    turn,
		RequestID: reqID,
		ToolID:    toolID,
		ToolName:  toolName,
		Text:      reason,
		Data:      data,
	})
}

func (s *codexSession) end(turn string, status Status, errText string) {
	s.mu.Lock()
	if turn == "" || turn != s.turn {
		s.mu.Unlock()
		return
	}
	thread := s.thread
	pending := s.drainPendingPermsLocked()
	s.turn, s.nativeTurn, s.stopping = "", "", false
	s.mu.Unlock()
	for _, item := range pending {
		s.emit(Event{Kind: PermissionExpired, TurnID: turn, RequestID: item.id})
	}
	s.emit(Event{Kind: TurnEnd, TurnID: turn, SessionID: thread, Status: status, Error: errText})
}

func (s *codexSession) finished(err error) {
	s.mu.Lock()
	turn := s.turn
	pending := s.drainPendingPermsLocked()
	waiting := s.waiting
	s.waiting = nil
	s.mu.Unlock()
	for _, receive := range waiting {
		receive(codexRPC{Error: json.RawMessage(`{"message":"Codex closed"}`)})
	}
	for _, item := range pending {
		s.emit(Event{Kind: PermissionExpired, TurnID: turn, RequestID: item.id})
	}
	if turn == "" {
		return
	}
	message := "Codex exited before returning a turn result"
	if err != nil {
		message += ": " + err.Error()
	}
	s.end(turn, Failed, message)
}
