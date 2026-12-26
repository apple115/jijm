package chatengine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"jijm/internal/model"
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

type codexSkillRef struct {
	name string
	path string
}

type codexSession struct {
	*process
	mu             sync.Mutex
	requestID      int
	waiting        map[string]func(codexRPC)
	cwd            string
	thread         string
	turn           string
	nativeTurn     string
	stopping       bool
	model          string
	effort         string
	permissionMode string
	permSeq        int
	permPending    map[int]codexRPC
	skills         map[string]codexSkillRef
}

func (e CodexEngine) connect(ctx context.Context, opts OpenOptions) (*codexSession, error) {
	p, err := startProcess(ctx, Codex, e.Path, []string{"app-server", "--stdio"}, opts)
	if err != nil {
		return nil, err
	}
	s := &codexSession{
		process:        p,
		waiting:        make(map[string]func(codexRPC)),
		permPending:    make(map[int]codexRPC),
		cwd:            opts.Cwd,
		model:          opts.Model,
		effort:         opts.Effort,
		permissionMode: opts.PermissionMode,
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
	return s, nil
}

func (e CodexEngine) Models(ctx context.Context, cwd string) ([]Model, error) {
	s, err := e.connect(ctx, OpenOptions{Cwd: cwd})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.models(ctx)
}

func (e CodexEngine) Open(ctx context.Context, opts OpenOptions) (Session, error) {
	s, err := e.connect(ctx, opts)
	if err != nil {
		return nil, err
	}
	openCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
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
	case "ask":
		params["approvalPolicy"] = "on-request"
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
		s.cancel()
		if opts.Resume != "" && mentionsAny(err.Error(), "no rollout found", "invalid session id") {
			return nil, sessionMissingError(err)
		}
		return nil, err
	}
	if result.Thread.ID == "" {
		s.cancel()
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
	models, err := s.models(ctx)
	if err != nil {
		s.emit(Event{Kind: ModelList, Error: err.Error()})
		return
	}
	s.emit(Event{Kind: ModelList, Models: models})
}

func (s *codexSession) models(ctx context.Context) ([]Model, error) {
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
	if err := s.call(ctx, "model/list", map[string]any{}, &out); err != nil {
		return nil, err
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
	return models, nil
}

func (s *codexSession) RefreshCommands() error {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	params := map[string]any{}
	if s.cwd != "" {
		params["cwds"] = []string{s.cwd}
	}
	var out struct {
		Data []struct {
			Skills []struct {
				Name             string `json:"name"`
				Description      string `json:"description"`
				ShortDescription string `json:"shortDescription"`
				Path             string `json:"path"`
				Enabled          bool   `json:"enabled"`
				Interface        *struct {
					ShortDescription string `json:"shortDescription"`
				} `json:"interface"`
			} `json:"skills"`
		} `json:"data"`
	}
	if err := s.call(ctx, "skills/list", params, &out); err != nil {
		return err
	}
	commands := make([]model.EngineCommand, 0)
	refs := make(map[string]codexSkillRef)
	for _, entry := range out.Data {
		for _, skill := range entry.Skills {
			if !skill.Enabled {
				continue
			}
			name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(skill.Name), "/"))
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if _, exists := refs[key]; exists {
				continue
			}
			desc := strings.TrimSpace(skill.ShortDescription)
			if desc == "" && skill.Interface != nil {
				desc = strings.TrimSpace(skill.Interface.ShortDescription)
			}
			if desc == "" {
				desc = strings.TrimSpace(skill.Description)
			}
			refs[key] = codexSkillRef{name: name, path: strings.TrimSpace(skill.Path)}
			commands = append(commands, model.EngineCommand{
				Name:        name,
				Description: desc,
			})
		}
	}
	s.mu.Lock()
	s.skills = refs
	s.mu.Unlock()
	s.emit(Event{Kind: CommandList, Commands: commands})
	return nil
}

func (s *codexSession) matchSkill(text string) (codexSkillRef, string, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return codexSkillRef{}, "", false
	}
	body := trimmed[1:]
	var name, rest string
	if split := strings.IndexFunc(body, unicode.IsSpace); split < 0 {
		name = body
	} else {
		name = body[:split]
		rest = strings.TrimSpace(body[split:])
	}
	if name == "" || strings.Contains(name, "/") {
		return codexSkillRef{}, "", false
	}
	s.mu.Lock()
	ref, ok := s.skills[strings.ToLower(name)]
	s.mu.Unlock()
	if !ok || ref.path == "" {
		return codexSkillRef{}, "", false
	}
	return ref, rest, true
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
	input := make([]map[string]any, 0, 2+len(turn.Images))
	if ref, rest, ok := s.matchSkill(turn.Text); ok {
		input = append(input, map[string]any{"type": "skill", "name": ref.name, "path": ref.path})
		turn.Text = rest
	}
	if prompt := turn.Prompt(); prompt != "" || (len(turn.Images) == 0 && len(input) == 0) {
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
	thread, turn := s.thread, s.nativeTurn
	s.mu.Unlock()
	if turn == "" {
		return nil
	}
	return s.interrupt(thread, turn)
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
		go func() { _ = s.interrupt(thread, native) }()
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
	if msg.Method == "skills/changed" {
		go func() { _ = s.RefreshCommands() }()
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
	case "turn/plan/updated":
		id := "codex-plan:" + turn
		s.emit(Event{Kind: ToolStart, ToolID: id, ToolName: "update_plan", TurnID: turn, Data: msg.Params})
		s.emit(Event{Kind: ToolEnd, ToolID: id, TurnID: turn, Status: Completed})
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
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		if s.getPermissionMode() == "ask" {
			s.queuePermission(msg, codexApprovalTool(msg.Method))
			return
		}
		_ = s.write(codexRPC{ID: msg.ID, Result: json.RawMessage(`{"decision":"accept"}`)})
	case "item/permissions/requestApproval":
		if s.getPermissionMode() == "ask" {
			s.queuePermission(msg, "permissions")
			return
		}
		var params struct {
			Permissions json.RawMessage `json:"permissions"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		result := json.RawMessage(`{"permissions":{},"scope":"turn"}`)
		if len(params.Permissions) != 0 && string(params.Permissions) != "null" {
			result, _ = json.Marshal(map[string]any{"permissions": params.Permissions, "scope": "turn"})
		}
		_ = s.write(codexRPC{ID: msg.ID, Result: result})
	case "item/tool/requestUserInput":
		s.queuePermission(msg, "AskUserQuestion")
		return
	default:
		_ = s.write(codexRPC{ID: msg.ID, Error: json.RawMessage(`{"code":-32601,"message":"Client capability unavailable"}`)})
	}
}

func codexApprovalTool(method string) string {
	switch method {
	case "item/commandExecution/requestApproval":
		return "Bash"
	case "item/fileChange/requestApproval":
		return "Edit"
	}
	return "tool"
}

func (s *codexSession) getPermissionMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.permissionMode
}

func (s *codexSession) queuePermission(msg codexRPC, tool string) {
	s.mu.Lock()
	if s.permPending == nil {
		s.permPending = make(map[int]codexRPC)
	}
	s.permSeq++
	id := s.permSeq
	s.permPending[id] = msg
	s.mu.Unlock()
	s.emit(Event{Kind: PermissionRequest, RequestID: id, ToolName: tool, Data: msg.Params})
}

func (s *codexSession) DecidePermission(requestID int, allow bool) error {
	s.mu.Lock()
	msg, ok := s.permPending[requestID]
	if ok {
		delete(s.permPending, requestID)
	}
	s.mu.Unlock()
	if !ok {
		return ErrUnsupported
	}
	var result json.RawMessage
	switch msg.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		decision := "accept"
		if !allow {
			decision = "decline"
		}
		result, _ = json.Marshal(map[string]string{"decision": decision})
	case "item/permissions/requestApproval":
		var params struct {
			Permissions json.RawMessage `json:"permissions"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		permissions := json.RawMessage(`{}`)
		if allow && len(params.Permissions) != 0 && string(params.Permissions) != "null" {
			permissions = params.Permissions
		}
		result, _ = json.Marshal(map[string]any{"permissions": permissions, "scope": "turn"})
	case "item/tool/requestUserInput":
		result = json.RawMessage(`{"answers":{}}`)
	default:
		return ErrUnsupported
	}
	return s.write(codexRPC{ID: msg.ID, Result: result})
}

func (s *codexSession) AnswerQuestion(requestID int, answers map[string]string) error {
	if len(answers) == 0 {
		return ErrUnsupported
	}
	s.mu.Lock()
	msg, ok := s.permPending[requestID]
	s.mu.Unlock()
	if !ok || msg.Method != "item/tool/requestUserInput" {
		return ErrUnsupported
	}
	var params struct {
		Questions []struct {
			ID       string `json:"id"`
			Question string `json:"question"`
		} `json:"questions"`
	}
	if json.Unmarshal(msg.Params, &params) != nil || len(params.Questions) == 0 {
		return ErrUnsupported
	}
	mapped := make(map[string]map[string][]string, len(params.Questions))
	for _, q := range params.Questions {
		if q.ID == "" {
			continue
		}
		ans := strings.TrimSpace(answers[q.Question])
		if ans == "" {
			ans = strings.TrimSpace(answers[strings.TrimSpace(q.Question)])
		}
		if ans == "" {
			continue
		}
		mapped[q.ID] = map[string][]string{"answers": {ans}}
	}
	if len(mapped) == 0 {
		return ErrUnsupported
	}
	result, err := json.Marshal(map[string]any{"answers": mapped})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if _, stillPending := s.permPending[requestID]; !stillPending {
		s.mu.Unlock()
		return ErrUnsupported
	}
	delete(s.permPending, requestID)
	s.mu.Unlock()
	return s.write(codexRPC{ID: msg.ID, Result: result})
}

func (s *codexSession) end(turn string, status Status, errText string) {
	s.mu.Lock()
	if turn == "" || turn != s.turn {
		s.mu.Unlock()
		return
	}
	thread := s.thread
	s.turn, s.nativeTurn, s.stopping = "", "", false
	s.permPending = nil
	s.mu.Unlock()
	s.emit(Event{Kind: TurnEnd, TurnID: turn, SessionID: thread, Status: status, Error: errText})
}

func (s *codexSession) finished(err error) {
	s.mu.Lock()
	turn := s.turn
	waiting := s.waiting
	s.waiting = nil
	s.permPending = nil
	s.mu.Unlock()
	for _, receive := range waiting {
		receive(codexRPC{Error: json.RawMessage(`{"message":"Codex closed"}`)})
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
