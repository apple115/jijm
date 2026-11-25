package chatengine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

type AgyEngine struct {
	Path string
}

type agyRPC struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type agyPermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type agyPendingPermission struct {
	rpcID   json.RawMessage
	options []agyPermissionOption
}

type agyConfigOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Category     string `json:"category"`
	CurrentValue string `json:"currentValue"`
	Options      []struct {
		Value       string `json:"value"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"options"`
}

type agySessionResult struct {
	SessionID string `json:"sessionId"`
	Models    *struct {
		CurrentModelID  string `json:"currentModelId"`
		AvailableModels []struct {
			ModelID     string `json:"modelId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableModels"`
	} `json:"models"`
	ConfigOptions []agyConfigOption `json:"configOptions"`
}

type agySession struct {
	*process
	mu           sync.Mutex
	requestID    int
	waiting      map[string]func(agyRPC)
	sessionID    string
	turnID       string
	stopping     bool
	replySeq     int
	replyActive  bool
	replyBuf     strings.Builder
	nextPermID   int
	pendingPerms map[int]agyPendingPermission
	toolStarted  map[string]bool
	toolDone     map[string]bool
}

func (e AgyEngine) Open(ctx context.Context, opts OpenOptions) (Session, error) {
	args := []string{"acp", "--stdio"}
	if opts.PermissionMode == "bypassPermissions" {
		args = append(args, "--dangerously-skip-permissions")
	}
	p, err := startProcess(ctx, Agy, e.Path, args, opts)
	if err != nil {
		return nil, err
	}
	s := &agySession{
		process:      p,
		waiting:      make(map[string]func(agyRPC)),
		pendingPerms: make(map[int]agyPendingPermission),
		toolStarted:  make(map[string]bool),
		toolDone:     make(map[string]bool),
	}
	go p.run(s.read, s.finished)

	openCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var initRes struct {
		AuthMethods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	}
	if err := s.call(openCtx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]string{"name": "jijm", "version": "1"},
	}, &initRes); err != nil {
		p.cancel()
		return nil, err
	}

	if len(initRes.AuthMethods) > 0 {
		methodID := initRes.AuthMethods[0].ID
		for _, m := range initRes.AuthMethods {
			if m.ID == "oauth-personal" {
				methodID = m.ID
				break
			}
		}
		if err := s.call(openCtx, "authenticate", map[string]string{"methodId": methodID}, nil); err != nil {
			p.cancel()
			return nil, err
		}
	}

	cwd := opts.Cwd
	if cwd == "" {
		cwd = "."
	}
	method := "session/new"
	params := map[string]any{
		"cwd":        cwd,
		"mcpServers": []any{},
	}
	if opts.Resume != "" {
		method = "session/resume"
		params["sessionId"] = opts.Resume
	}
	var sessRes agySessionResult
	if err := s.call(openCtx, method, params, &sessRes); err != nil {
		p.cancel()
		return nil, err
	}
	if sessRes.SessionID == "" {
		p.cancel()
		return nil, fmt.Errorf("agy returned an empty session ID")
	}
	s.mu.Lock()
	s.sessionID = sessRes.SessionID
	s.mu.Unlock()

	models, currentModel, effortOptions := agyExtractConfig(sessRes)
	if opts.Model != "" {
		var updated struct {
			ConfigOptions []agyConfigOption `json:"configOptions"`
		}
		if err := s.call(openCtx, "session/set_config_option", map[string]string{
			"sessionId": sessRes.SessionID,
			"configId":  "model",
			"value":     opts.Model,
		}, &updated); err == nil {
			if m, cur, eff := agyExtractConfigOptions(updated.ConfigOptions); len(m) > 0 || cur != "" {
				if len(m) > 0 {
					models = m
				}
				if cur != "" {
					currentModel = cur
				}
				if len(eff) > 0 {
					effortOptions = eff
				}
			} else {
				currentModel = opts.Model
			}
		}
	}
	if opts.Effort != "" {
		effort := agyResolveEffort(opts.Effort, effortOptions)
		if effort != "" {
			_ = s.call(openCtx, "session/set_config_option", map[string]string{
				"sessionId": sessRes.SessionID,
				"configId":  "thought_level",
				"value":     effort,
			}, nil)
		}
	}
	if opts.PermissionMode == "auto" {
		_ = s.call(openCtx, "session/set_config_option", map[string]string{
			"sessionId": sessRes.SessionID,
			"configId":  "mode",
			"value":     "auto",
		}, nil)
	}

	s.emit(Event{Kind: SessionReady, SessionID: sessRes.SessionID})
	if len(models) > 0 {
		s.emit(Event{Kind: ModelList, Models: models})
	}
	if currentModel != "" {
		s.emit(Event{Kind: ModelCurrent, Model: currentModel})
	}
	return s, nil
}

func agyExtractConfig(res agySessionResult) (models []Model, currentModel string, effortOptions []string) {
	models, currentModel, effortOptions = agyExtractConfigOptions(res.ConfigOptions)
	if len(models) == 0 && res.Models != nil {
		for _, m := range res.Models.AvailableModels {
			if m.ModelID != "" {
				models = append(models, Model{ID: m.ModelID, Name: m.Name, Description: m.Description})
			}
		}
		if currentModel == "" {
			currentModel = res.Models.CurrentModelID
		}
	}
	return models, currentModel, effortOptions
}

func agyExtractConfigOptions(opts []agyConfigOption) (models []Model, currentModel string, effortOptions []string) {
	for _, opt := range opts {
		switch opt.ID {
		case "model":
			currentModel = opt.CurrentValue
			for _, choice := range opt.Options {
				if choice.Value != "" {
					models = append(models, Model{ID: choice.Value, Name: choice.Name, Description: choice.Description})
				}
			}
		case "thought_level":
			for _, choice := range opt.Options {
				if choice.Value != "" {
					effortOptions = append(effortOptions, choice.Value)
				}
			}
		}
	}
	return models, currentModel, effortOptions
}

func agyResolveEffort(requested string, available []string) string {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return ""
	}
	if len(available) == 0 {
		if requested == "max" {
			return "xhigh"
		}
		return requested
	}
	for _, opt := range available {
		if opt == requested {
			return opt
		}
	}
	if requested == "max" {
		for _, fallback := range []string{"xhigh", "high"} {
			for _, opt := range available {
				if opt == fallback {
					return opt
				}
			}
		}
	}
	return ""
}

func (s *agySession) request(method string, params any, receive func(agyRPC)) (string, error) {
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
	err = s.write(agyRPC{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: data})
	if err != nil {
		s.forget(id)
	}
	return id, err
}

func (s *agySession) forget(id string) {
	s.mu.Lock()
	delete(s.waiting, id)
	s.mu.Unlock()
}

func (s *agySession) call(ctx context.Context, method string, params any, out any) error {
	reply := make(chan agyRPC, 1)
	id, err := s.request(method, params, func(msg agyRPC) { reply <- msg })
	if err != nil {
		return err
	}
	defer s.forget(id)
	select {
	case result := <-reply:
		if len(result.Error) != 0 && string(result.Error) != "null" {
			return fmt.Errorf("agy %s: %s", method, protocolError(result.Error))
		}
		if out != nil && len(result.Result) != 0 {
			return json.Unmarshal(result.Result, out)
		}
		return nil
	case <-s.ctx.Done():
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *agySession) Send(ctx context.Context, turn TurnInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.turnID != "" {
		s.mu.Unlock()
		return ErrBusy
	}
	sessionID := s.sessionID
	s.turnID, s.stopping = turn.ID, false
	s.replySeq = 0
	s.replyActive = false
	s.replyBuf.Reset()
	s.toolStarted = make(map[string]bool)
	s.toolDone = make(map[string]bool)
	s.mu.Unlock()

	blocks := make([]any, 0, 1+len(turn.Images))
	if prompt := turn.Prompt(); prompt != "" {
		blocks = append(blocks, map[string]string{"type": "text", "text": prompt})
	}
	for _, img := range turn.Images {
		mimeType := img.MediaType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]string{
			"type":     "image",
			"data":     base64.StdEncoding.EncodeToString(img.Data),
			"mimeType": mimeType,
		})
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]string{"type": "text", "text": ""})
	}

	replyID := "as:agy:" + turn.ID
	_, err := s.request("session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}, func(msg agyRPC) {
		if len(msg.Error) != 0 && string(msg.Error) != "null" {
			s.endTurn(turn.ID, replyID, Failed, protocolError(msg.Error))
			return
		}
		var res struct {
			StopReason string `json:"stopReason"`
		}
		_ = json.Unmarshal(msg.Result, &res)
		status := Completed
		switch strings.ToLower(res.StopReason) {
		case "cancelled", "canceled":
			status = Canceled
		case "error":
			status = Failed
		}
		s.endTurn(turn.ID, replyID, status, "")
	})
	if err != nil {
		s.mu.Lock()
		if s.turnID == turn.ID {
			s.turnID = ""
		}
		s.mu.Unlock()
	}
	return err
}

func (s *agySession) Stop(ctx context.Context, turnID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.turnID == "" || turnID != "" && s.turnID != turnID {
		s.mu.Unlock()
		return nil
	}
	s.stopping = true
	sessionID := s.sessionID
	pending := s.drainPendingPermissionsLocked()
	s.mu.Unlock()

	for reqID, perm := range pending {
		_ = s.write(agyRPC{
			JSONRPC: "2.0",
			ID:      perm.rpcID,
			Result:  json.RawMessage(`{"outcome":{"outcome":"cancelled"}}`),
		})
		s.emit(Event{Kind: PermissionExpired, RequestID: reqID})
	}
	params, _ := json.Marshal(map[string]string{"sessionId": sessionID})
	return s.write(agyRPC{JSONRPC: "2.0", Method: "session/cancel", Params: params})
}

func (s *agySession) DecidePermission(requestID int, allow bool) error {
	s.mu.Lock()
	perm, ok := s.pendingPerms[requestID]
	if ok {
		delete(s.pendingPerms, requestID)
	}
	s.mu.Unlock()
	if !ok {
		return errors.New("permission request is no longer pending")
	}
	optionID := pickAgyPermissionOption(perm.options, allow)
	result, err := json.Marshal(map[string]any{
		"outcome": map[string]string{
			"outcome":  "selected",
			"optionId": optionID,
		},
	})
	if err != nil {
		return err
	}
	return s.write(agyRPC{JSONRPC: "2.0", ID: perm.rpcID, Result: result})
}

func pickAgyPermissionOption(options []agyPermissionOption, allow bool) string {
	if len(options) == 0 {
		if allow {
			return "allow"
		}
		return "deny"
	}
	if allow {
		for _, o := range options {
			if o.Kind == "allow_once" {
				return o.OptionID
			}
		}
		for _, o := range options {
			if strings.HasPrefix(o.Kind, "allow") {
				return o.OptionID
			}
		}
		return options[0].OptionID
	}
	for _, o := range options {
		if o.Kind == "reject_once" {
			return o.OptionID
		}
	}
	for _, o := range options {
		if strings.HasPrefix(o.Kind, "reject") {
			return o.OptionID
		}
	}
	return options[len(options)-1].OptionID
}

func (s *agySession) drainPendingPermissionsLocked() map[int]agyPendingPermission {
	if len(s.pendingPerms) == 0 {
		return nil
	}
	out := s.pendingPerms
	s.pendingPerms = make(map[int]agyPendingPermission)
	return out
}

func (s *agySession) read(line []byte) {
	var msg agyRPC
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	if len(msg.ID) != 0 {
		if msg.Method != "" {
			s.handleServerRequest(msg)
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
	if msg.Method == "session/update" {
		s.handleUpdate(msg.Params)
	}
}

func (s *agySession) handleServerRequest(msg agyRPC) {
	if msg.Method != "session/request_permission" {
		_ = s.write(agyRPC{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Error:   json.RawMessage(`{"code":-32601,"message":"Method not found"}`),
		})
		return
	}
	var params struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Name       string          `json:"name"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			RawInput   json.RawMessage `json:"rawInput"`
			Args       json.RawMessage `json:"args"`
		} `json:"toolCall"`
		Options []agyPermissionOption `json:"options"`
	}
	if json.Unmarshal(msg.Params, &params) != nil {
		_ = s.write(agyRPC{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Result:  json.RawMessage(`{"outcome":{"outcome":"cancelled"}}`),
		})
		return
	}
	name := strings.TrimSpace(params.ToolCall.Name)
	if name == "" {
		name = strings.TrimSpace(params.ToolCall.Kind)
	}
	if name == "" {
		name = "tool"
	}
	input := params.ToolCall.RawInput
	if len(input) == 0 || string(input) == "null" {
		input = params.ToolCall.Args
	}
	s.mu.Lock()
	turnID := s.turnID
	s.nextPermID++
	reqID := s.nextPermID
	s.pendingPerms[reqID] = agyPendingPermission{
		rpcID:   append(json.RawMessage(nil), msg.ID...),
		options: append([]agyPermissionOption(nil), params.Options...),
	}
	s.mu.Unlock()
	s.emit(Event{
		Kind:      PermissionRequest,
		TurnID:    turnID,
		RequestID: reqID,
		ToolName:  name,
		Text:      strings.TrimSpace(params.ToolCall.Title),
		Data:      input,
	})
}

func (s *agySession) handleUpdate(raw json.RawMessage) {
	var params struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			Content       json.RawMessage `json:"content"`
			ToolCallID    string          `json:"toolCallId"`
			Name          string          `json:"name"`
			Title         string          `json:"title"`
			Kind          string          `json:"kind"`
			Status        string          `json:"status"`
			RawInput      json.RawMessage `json:"rawInput"`
			Args          json.RawMessage `json:"args"`
			RawOutput     json.RawMessage `json:"rawOutput"`
		} `json:"update"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return
	}
	s.mu.Lock()
	turnID := s.turnID
	s.mu.Unlock()
	if turnID == "" {
		return
	}
	u := params.Update
	switch u.SessionUpdate {
	case "agent_message_chunk":
		var chunk struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &chunk) != nil || chunk.Type != "text" || chunk.Text == "" {
			return
		}
		s.mu.Lock()
		if s.turnID != turnID {
			s.mu.Unlock()
			return
		}
		s.replyActive = true
		s.replyBuf.WriteString(chunk.Text)
		replyID := fmt.Sprintf("as:agy:%s:%d", turnID, s.replySeq)
		s.mu.Unlock()
		s.emit(Event{Kind: TextDelta, TurnID: turnID, ReplyID: replyID, Text: chunk.Text})
	case "tool_call":
		if u.ToolCallID == "" {
			return
		}
		s.flushReply(turnID)
		if !s.markToolStarted(turnID, u.ToolCallID) {
			return
		}
		name := agyToolName(u.Name, u.Title, u.Kind)
		input := agyToolInput(u.RawInput, u.Args, u.Title)
		s.emit(Event{Kind: ToolStart, TurnID: turnID, ToolID: u.ToolCallID, ToolName: name, Data: input})
	case "tool_call_update":
		if u.ToolCallID == "" {
			return
		}
		status := strings.ToLower(strings.TrimSpace(u.Status))
		if status == "in_progress" || status == "pending" {
			if s.markToolStarted(turnID, u.ToolCallID) {
				s.flushReply(turnID)
				s.emit(Event{
					Kind:     ToolStart,
					TurnID:   turnID,
					ToolID:   u.ToolCallID,
					ToolName: agyToolName(u.Name, u.Title, u.Kind),
					Data:     agyToolInput(u.RawInput, u.Args, u.Title),
				})
			}
			return
		}
		if status != "completed" && status != "failed" && status != "error" && status != "cancelled" && status != "canceled" && status != "denied" {
			return
		}
		if s.markToolStarted(turnID, u.ToolCallID) {
			s.flushReply(turnID)
			s.emit(Event{
				Kind:     ToolStart,
				TurnID:   turnID,
				ToolID:   u.ToolCallID,
				ToolName: agyToolName(u.Name, u.Title, u.Kind),
				Data:     agyToolInput(u.RawInput, u.Args, u.Title),
			})
		}
		s.mu.Lock()
		if s.toolDone[u.ToolCallID] {
			s.mu.Unlock()
			return
		}
		s.toolDone[u.ToolCallID] = true
		s.mu.Unlock()
		endStatus := Completed
		if status != "completed" {
			endStatus = Failed
		}
		s.emit(Event{Kind: ToolEnd, TurnID: turnID, ToolID: u.ToolCallID, Status: endStatus, Data: agyToolOutput(u.Content, u.RawOutput)})
	}
}

func (s *agySession) markToolStarted(turnID, toolID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnID != turnID {
		return false
	}
	if s.toolStarted == nil {
		s.toolStarted = make(map[string]bool)
	}
	if s.toolStarted[toolID] {
		return false
	}
	s.toolStarted[toolID] = true
	return true
}

func (s *agySession) flushReply(turnID string) {
	s.mu.Lock()
	if s.turnID != turnID || !s.replyActive {
		s.mu.Unlock()
		return
	}
	replyID := fmt.Sprintf("as:agy:%s:%d", turnID, s.replySeq)
	text := s.replyBuf.String()
	s.replyBuf.Reset()
	s.replyActive = false
	s.replySeq++
	s.mu.Unlock()
	if text == "" {
		s.emit(Event{Kind: TextFlush, TurnID: turnID, ReplyID: replyID})
		return
	}
	s.emit(Event{Kind: TextFinal, TurnID: turnID, ReplyID: replyID, Text: text})
}

func agyToolName(name, title, kind string) string {
	for _, candidate := range []string{name, title, kind} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return "tool"
}

func agyToolInput(rawInput, args json.RawMessage, title string) json.RawMessage {
	if len(rawInput) != 0 && string(rawInput) != "null" {
		return rawInput
	}
	if len(args) != 0 && string(args) != "null" {
		return args
	}
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		b, _ := json.Marshal(map[string]string{"title": trimmed})
		return b
	}
	return json.RawMessage(`{}`)
}

func agyToolOutput(content, rawOutput json.RawMessage) json.RawMessage {
	if len(content) != 0 && string(content) != "null" {
		var items []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Content *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(content, &items) == nil && len(items) > 0 {
			var parts []string
			for _, item := range items {
				if item.Content != nil && item.Content.Text != "" {
					parts = append(parts, item.Content.Text)
				} else if item.Text != "" {
					parts = append(parts, item.Text)
				}
			}
			if len(parts) > 0 {
				b, _ := json.Marshal(strings.Join(parts, "\n"))
				return b
			}
		}
	}
	if len(rawOutput) != 0 && string(rawOutput) != "null" {
		var out struct {
			Output string `json:"output"`
		}
		if json.Unmarshal(rawOutput, &out) == nil && out.Output != "" {
			b, _ := json.Marshal(out.Output)
			return b
		}
		return rawOutput
	}
	return json.RawMessage(`""`)
}

func (s *agySession) endTurn(turnID, replyID string, status Status, errText string) {
	s.flushReply(turnID)
	s.mu.Lock()
	if turnID == "" || turnID != s.turnID {
		s.mu.Unlock()
		return
	}
	sessionID := s.sessionID
	s.turnID, s.stopping = "", false
	s.toolStarted = nil
	pending := s.drainPendingPermissionsLocked()
	s.mu.Unlock()
	for reqID := range pending {
		s.emit(Event{Kind: PermissionExpired, RequestID: reqID})
	}
	s.emit(Event{Kind: TurnEnd, TurnID: turnID, SessionID: sessionID, Status: status, Error: errText})
}

func (s *agySession) finished(err error) {
	s.mu.Lock()
	turnID, stopping := s.turnID, s.stopping
	sessionID := s.sessionID
	pending := s.drainPendingPermissionsLocked()
	waiting := s.waiting
	s.waiting = nil
	s.mu.Unlock()
	for _, receive := range waiting {
		receive(agyRPC{Error: json.RawMessage(`{"message":"agy closed"}`)})
	}
	for reqID := range pending {
		s.emit(Event{Kind: PermissionExpired, RequestID: reqID})
	}
	if turnID == "" {
		return
	}
	s.flushReply(turnID)
	s.mu.Lock()
	if s.turnID == turnID {
		s.turnID = ""
		s.stopping = false
		s.toolStarted = nil
	}
	s.mu.Unlock()
	if stopping {
		s.emit(Event{Kind: TurnEnd, TurnID: turnID, SessionID: sessionID, Status: Canceled})
		return
	}
	message := "agy exited before returning a turn result"
	if err != nil {
		message += ": " + err.Error()
	}
	s.emit(Event{Kind: TurnEnd, TurnID: turnID, SessionID: sessionID, Status: Failed, Error: message})
}

func protocolError(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var detail struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &detail) == nil && detail.Message != "" {
		return detail.Message
	}
	return string(raw)
}
