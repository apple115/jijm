package chatengine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// PiEngine runs Pi's long-lived RPC mode. Pi keeps its own native session per
// working directory; jijm only stores the session id and replays a handoff
// when the engine has not seen the chat's recent rows.
type PiEngine struct {
	Path string
}

type piRPC struct {
	ID      json.RawMessage `json:"id,omitempty"`
	Type    string          `json:"type,omitempty"`
	Command string          `json:"command,omitempty"`
	Success *bool           `json:"success,omitempty"`
	Error   string          `json:"error,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type piModel struct {
	ID               string                     `json:"id"`
	Name             string                     `json:"name"`
	Provider         string                     `json:"provider"`
	Reasoning        bool                       `json:"reasoning"`
	ThinkingLevelMap map[string]json.RawMessage `json:"thinkingLevelMap"`
	ContextWindow    int                        `json:"contextWindow"`
	Type             string                     `json:"type"`
}

type piMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
}

type piPendingUI struct {
	requestID string
	method    string
	question  string
}

type piSession struct {
	*process
	mu        sync.Mutex
	requestID int
	waiting   map[string]func(piRPC)

	sessionID    string
	turnID       string
	stopping     bool
	currentModel string

	replyID     string
	replyBuf    strings.Builder
	replyOpen   bool
	replySeq    int
	hadReply    bool
	lastStop    string
	lastError   string
	toolStarted map[string]bool
	toolDone    map[string]bool

	permissionMode string
	permSeq        int
	permPending    map[int]piPendingUI
}

// piMissingSessionWarning is the stderr line Pi prints when --session-id
// names a session this project does not have. Pi then starts an empty session
// under that id instead of failing, which jijm must not mistake for a resume.
const piMissingSessionWarning = "no project session found with id"

// piResumeWatch tees Pi's stderr, keeps it readable for the host log, and
// notes that one warning so Open can report a session the engine lost.
type piResumeWatch struct {
	dst  io.Writer
	mu   sync.Mutex
	line strings.Builder
	lost bool
}

func (w *piResumeWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	for _, b := range p {
		if b != '\n' {
			w.line.WriteByte(b)
			continue
		}
		if mentionsAny(w.line.String(), piMissingSessionWarning) {
			w.lost = true
		}
		w.line.Reset()
	}
	w.mu.Unlock()
	if w.dst != nil {
		return w.dst.Write(p)
	}
	return len(p), nil
}

func (w *piResumeWatch) missing() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lost || mentionsAny(w.line.String(), piMissingSessionWarning)
}

func (e PiEngine) Open(ctx context.Context, opts OpenOptions) (Session, error) {
	return e.open(ctx, opts, []string{"--mode", "rpc"})
}

// Pi's RPC only exposes a startup snapshot. Read a new one without resuming,
// saving or interrupting the chat (even if its selected model was removed).
func (e PiEngine) Models(ctx context.Context, cwd string) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s, err := e.open(ctx, OpenOptions{Cwd: cwd}, []string{"--mode", "rpc", "--no-session"})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	for ev := range s.Events() {
		if ev.Kind == ModelList {
			if ev.Error != "" {
				return nil, fmt.Errorf("Pi: %s", ev.Error)
			}
			return ev.Models, nil
		}
	}
	return nil, ErrClosed
}

func (e PiEngine) open(ctx context.Context, opts OpenOptions, args []string) (Session, error) {
	resuming := opts.Resume != ""
	if resuming {
		args = append(args, "--session-id", opts.Resume)
	}
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	if opts.Effort != "" {
		args = append(args, "--thinking", opts.Effort)
	}
	if opts.Instructions != "" {
		args = append(args, "--append-system-prompt", opts.Instructions)
	}
	if opts.PermissionMode == "bypassPermissions" {
		args = append(args, "--approve")
	}
	var resumeWatch *piResumeWatch
	if resuming {
		resumeWatch = &piResumeWatch{dst: opts.Stderr}
		opts.Stderr = resumeWatch
	}
	p, err := startProcess(ctx, Pi, e.Path, args, opts)
	if err != nil {
		return nil, err
	}
	s := &piSession{
		process:        p,
		waiting:        make(map[string]func(piRPC)),
		permPending:    make(map[int]piPendingUI),
		permissionMode: opts.PermissionMode,
		toolStarted:    make(map[string]bool),
		toolDone:       make(map[string]bool),
	}
	go p.run(s.read, s.finished)

	openCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var state struct {
		SessionID     string   `json:"sessionId"`
		SessionFile   string   `json:"sessionFile"`
		MessageCount  int      `json:"messageCount"`
		ThinkingLevel string   `json:"thinkingLevel"`
		Model         *piModel `json:"model"`
	}
	if err := s.call(openCtx, "get_state", nil, &state); err != nil {
		p.cancel()
		return nil, err
	}
	if state.SessionID == "" {
		p.cancel()
		return nil, fmt.Errorf("Pi returned an empty session ID")
	}
	// Pi can create an empty session under the requested ID. Its stderr
	// warning may lag get_state, but the new file doesn't exist until a turn
	// is saved. An existing empty file is still a valid session.
	missing := resumeWatch.missing()
	if resuming && state.MessageCount == 0 && state.SessionFile != "" {
		_, err := os.Stat(state.SessionFile)
		missing = missing || os.IsNotExist(err)
	}
	if missing {
		p.cancel()
		return nil, sessionMissingError(fmt.Errorf("Pi session %s is not in %s", opts.Resume, opts.Cwd))
	}
	s.mu.Lock()
	s.sessionID = state.SessionID
	if state.Model != nil {
		s.currentModel = piModelValue(*state.Model)
	}
	current := s.currentModel
	s.mu.Unlock()
	if current != "" {
		s.emit(Event{Kind: ModelCurrent, Model: current})
	}
	s.emit(Event{Kind: SessionReady, SessionID: state.SessionID})
	go s.loadModels()
	return s, nil
}

func piModelValue(model piModel) string {
	if model.ID == "" {
		return ""
	}
	if model.Provider == "" || strings.HasPrefix(model.ID, model.Provider+"/") {
		return model.ID
	}
	return model.Provider + "/" + model.ID
}

// piModelEfforts mirrors Pi's getSupportedThinkingLevels: the basic levels
// are available on every reasoning model, while xhigh and max only exist when
// the model maps them explicitly. A null mapping removes a level.
func piModelEfforts(model piModel) []string {
	if !model.Reasoning {
		return nil
	}
	levels := []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
	efforts := make([]string, 0, len(levels))
	for _, level := range levels {
		raw, mapped := model.ThinkingLevelMap[level]
		if mapped && string(raw) == "null" {
			continue
		}
		if (level == "xhigh" || level == "max") && !mapped {
			continue
		}
		efforts = append(efforts, level)
	}
	return efforts
}

func (s *piSession) loadModels() {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	var out struct {
		Models []piModel `json:"models"`
	}
	if err := s.call(ctx, "get_available_models", nil, &out); err != nil {
		s.emit(Event{Kind: ModelList, Error: err.Error()})
		return
	}
	s.mu.Lock()
	current := s.currentModel
	s.mu.Unlock()
	models := make([]Model, 0, len(out.Models))
	for _, model := range out.Models {
		value := piModelValue(model)
		if value == "" || model.Type != "" && model.Type != "chat" {
			continue
		}
		entry := Model{
			ID:               value,
			Name:             model.Name,
			Description:      model.Provider,
			ReasoningEfforts: piModelEfforts(model),
			IsDefault:        value == current,
		}
		models = append(models, entry)
	}
	s.emit(Event{Kind: ModelList, Models: models})
}

func (s *piSession) request(command string, params map[string]any, receive func(piRPC)) (string, error) {
	payload := make(map[string]any, len(params)+2)
	for key, value := range params {
		payload[key] = value
	}
	payload["type"] = command
	s.mu.Lock()
	if s.waiting == nil {
		s.mu.Unlock()
		return "", ErrClosed
	}
	s.requestID++
	id := fmt.Sprintf("%d", s.requestID)
	payload["id"] = id
	s.waiting[id] = receive
	s.mu.Unlock()
	err := s.write(payload)
	if err != nil {
		s.mu.Lock()
		delete(s.waiting, id)
		s.mu.Unlock()
	}
	return id, err
}

func (s *piSession) call(ctx context.Context, command string, params map[string]any, out any) error {
	reply := make(chan piRPC, 1)
	id, err := s.request(command, params, func(msg piRPC) { reply <- msg })
	if err != nil {
		return err
	}
	defer func() {
		s.mu.Lock()
		delete(s.waiting, id)
		s.mu.Unlock()
	}()
	select {
	case msg := <-reply:
		if msg.Success != nil && !*msg.Success {
			return fmt.Errorf("Pi %s: %s", command, msg.Error)
		}
		if msg.Success == nil && msg.Error != "" {
			return fmt.Errorf("Pi %s: %s", command, msg.Error)
		}
		if out != nil && len(msg.Data) != 0 && string(msg.Data) != "null" {
			return json.Unmarshal(msg.Data, out)
		}
		return nil
	case <-s.ctx.Done():
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *piSession) Send(ctx context.Context, turn TurnInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.waiting == nil {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.turnID != "" {
		s.mu.Unlock()
		return ErrBusy
	}
	s.turnID = turn.ID
	s.stopping = false
	s.replyID, s.replyOpen, s.replySeq, s.hadReply = "", false, 0, false
	s.replyBuf.Reset()
	s.lastStop, s.lastError = "", ""
	s.toolStarted = make(map[string]bool)
	s.toolDone = make(map[string]bool)
	s.mu.Unlock()

	params := map[string]any{"message": turn.Prompt()}
	if len(turn.Images) > 0 {
		images := make([]map[string]string, 0, len(turn.Images))
		for _, image := range turn.Images {
			mimeType := image.MediaType
			if mimeType == "" {
				mimeType = "image/png"
			}
			images = append(images, map[string]string{
				"type":     "image",
				"data":     base64.StdEncoding.EncodeToString(image.Data),
				"mimeType": mimeType,
			})
		}
		params["images"] = images
	}
	_, err := s.request("prompt", params, func(msg piRPC) {
		if msg.Success != nil && !*msg.Success {
			s.endTurn(turn.ID, Failed, msg.Error)
			return
		}
		var data struct {
			Disposition string `json:"disposition"`
		}
		_ = json.Unmarshal(msg.Data, &data)
		if data.Disposition == "handled" {
			s.endTurn(turn.ID, Completed, "")
		}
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

func (s *piSession) Stop(ctx context.Context, turnID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.turnID == "" || turnID != "" && turnID != s.turnID {
		s.mu.Unlock()
		return nil
	}
	s.stopping = true
	s.mu.Unlock()
	_, err := s.request("abort", nil, func(msg piRPC) {
		if msg.Success != nil && !*msg.Success {
			s.emit(Event{Kind: Failure, Error: "Pi abort: " + msg.Error})
		}
	})
	return err
}

func (s *piSession) read(line []byte) {
	var envelope struct {
		ID   json.RawMessage `json:"id"`
		Type string          `json:"type"`
	}
	if json.Unmarshal(line, &envelope) != nil {
		return
	}
	if envelope.Type == "extension_ui_request" {
		s.answerExtensionUI(line)
		return
	}
	if envelope.Type == "response" {
		if len(envelope.ID) == 0 {
			var msg piRPC
			if json.Unmarshal(line, &msg) == nil && msg.Error != "" {
				s.emit(Event{Kind: Failure, Error: "Pi: " + msg.Error})
			}
			return
		}
		key := strings.Trim(string(envelope.ID), `"`)
		s.mu.Lock()
		receive := s.waiting[key]
		delete(s.waiting, key)
		s.mu.Unlock()
		if receive != nil {
			var msg piRPC
			if json.Unmarshal(line, &msg) == nil {
				receive(msg)
			}
		}
		return
	}
	s.handleEvent(line)
}

func (s *piSession) answerExtensionUI(line []byte) {
	var request struct {
		ID          string   `json:"id"`
		Method      string   `json:"method"`
		Title       string   `json:"title"`
		Placeholder string   `json:"placeholder"`
		Options     []string `json:"options"`
	}
	if json.Unmarshal(line, &request) != nil || request.ID == "" {
		return
	}
	switch request.Method {
	case "select", "input", "editor":
		question := strings.TrimSpace(request.Title)
		if question == "" {
			question = strings.TrimSpace(request.Placeholder)
		}
		if question == "" {
			question = "Input"
		}
		options := make([]map[string]string, 0, len(request.Options))
		for _, opt := range request.Options {
			if label := strings.TrimSpace(opt); label != "" {
				options = append(options, map[string]string{"label": label})
			}
		}
		payload, err := json.Marshal(map[string]any{
			"questions": []map[string]any{{
				"question": question,
				"options":  options,
			}},
		})
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.permPending == nil {
			s.permPending = make(map[int]piPendingUI)
		}
		s.permSeq++
		id := s.permSeq
		s.permPending[id] = piPendingUI{requestID: request.ID, method: request.Method, question: question}
		s.mu.Unlock()
		s.emit(Event{
			Kind:      PermissionRequest,
			RequestID: id,
			ToolName:  "AskUserQuestion",
			Data:      payload,
		})
		return
	case "confirm":
		s.mu.Lock()
		if s.permissionMode == "ask" {
			if s.permPending == nil {
				s.permPending = make(map[int]piPendingUI)
			}
			s.permSeq++
			id := s.permSeq
			s.permPending[id] = piPendingUI{requestID: request.ID, method: request.Method}
			s.mu.Unlock()
			s.emit(Event{
				Kind:      PermissionRequest,
				RequestID: id,
				ToolName:  request.Method,
				Data:      append(json.RawMessage(nil), line...),
			})
			return
		}
		s.mu.Unlock()
		_ = s.write(map[string]any{
			"type":      "extension_ui_response",
			"id":        request.ID,
			"cancelled": true,
		})
	}
}

func (s *piSession) DecidePermission(requestID int, allow bool) error {
	s.mu.Lock()
	pending, ok := s.permPending[requestID]
	delete(s.permPending, requestID)
	s.mu.Unlock()
	if !ok {
		return ErrUnsupported
	}
	if pending.method == "confirm" {
		return s.write(map[string]any{
			"type":      "extension_ui_response",
			"id":        pending.requestID,
			"confirmed": allow,
		})
	}
	return s.write(map[string]any{
		"type":      "extension_ui_response",
		"id":        pending.requestID,
		"cancelled": true,
	})
}

func (s *piSession) AnswerQuestion(requestID int, answers map[string]string) error {
	s.mu.Lock()
	pending, ok := s.permPending[requestID]
	s.mu.Unlock()
	if !ok || (pending.method != "select" && pending.method != "input" && pending.method != "editor") {
		return ErrUnsupported
	}
	ans := strings.TrimSpace(answers[pending.question])
	if ans == "" {
		return ErrUnsupported
	}
	s.mu.Lock()
	if _, stillPending := s.permPending[requestID]; !stillPending {
		s.mu.Unlock()
		return ErrUnsupported
	}
	delete(s.permPending, requestID)
	s.mu.Unlock()
	return s.write(map[string]any{
		"type":  "extension_ui_response",
		"id":    pending.requestID,
		"value": ans,
	})
}

func (s *piSession) handleEvent(line []byte) {
	var event struct {
		Type                  string     `json:"type"`
		Aborted               bool       `json:"aborted"`
		Message               *piMessage `json:"message"`
		AssistantMessageEvent *struct {
			Type         string `json:"type"`
			ContentIndex int    `json:"contentIndex"`
			Delta        string `json:"delta"`
			Content      string `json:"content"`
		} `json:"assistantMessageEvent"`
		ToolCallID string          `json:"toolCallId"`
		ToolName   string          `json:"toolName"`
		Args       json.RawMessage `json:"args"`
		Result     json.RawMessage `json:"result"`
		IsError    bool            `json:"isError"`
		Success    *bool           `json:"success"`
		FinalError string          `json:"finalError"`
		Error      string          `json:"error"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	turnID, ok := s.liveTurn()
	if !ok {
		return
	}
	switch event.Type {
	case "turn_start", "thinking_start", "thinking_delta", "compaction_start":
		s.emit(Event{Kind: TextFlush, TurnID: turnID})
	case "message_start":
		if event.Message != nil && event.Message.Role == "assistant" {
			s.mu.Lock()
			if s.turnID == turnID {
				s.hadReply = false
			}
			s.mu.Unlock()
		}
	case "message_update":
		if event.AssistantMessageEvent == nil {
			return
		}
		update := event.AssistantMessageEvent
		switch update.Type {
		case "text_start":
			s.finishReply(turnID, "")
			s.startReply(turnID)
		case "text_delta":
			s.appendText(turnID, update.Delta)
		case "text_end":
			s.finishReply(turnID, update.Content)
		case "thinking_start", "thinking_delta":
			s.emit(Event{Kind: TextFlush, TurnID: turnID})
		}
	case "message_end":
		if event.Message == nil || event.Message.Role != "assistant" {
			return
		}
		s.mu.Lock()
		replyOpen := s.turnID == turnID && s.replyOpen
		s.mu.Unlock()
		if replyOpen {
			s.finishReply(turnID, piMessageText(event.Message.Content))
		}
		s.mu.Lock()
		var finals []Event
		if s.turnID == turnID {
			s.lastStop = event.Message.StopReason
			if event.Message.StopReason == "error" || event.Message.StopReason == "aborted" {
				s.lastError = strings.TrimSpace(event.Message.ErrorMessage)
				if s.lastError == "" {
					s.lastError = "Pi 返回了 " + event.Message.StopReason
				}
			} else {
				s.lastError = ""
			}
			if !s.hadReply {
				texts := piTextBlocks(event.Message.Content)
				s.hadReply = len(texts) > 0
				for _, text := range texts {
					s.replySeq++
					id := fmt.Sprintf("as:pi:%s:%d", turnID, s.replySeq)
					if text != "" {
						finals = append(finals, Event{Kind: TextFinal, TurnID: turnID, ReplyID: id, Text: text})
					}
				}
			}
		}
		s.mu.Unlock()
		for _, final := range finals {
			s.emit(final)
		}
	case "tool_execution_start":
		if event.ToolCallID == "" {
			return
		}
		s.finishReply(turnID, "")
		s.mu.Lock()
		if s.turnID != turnID || s.toolStarted[event.ToolCallID] {
			s.mu.Unlock()
			return
		}
		s.toolStarted[event.ToolCallID] = true
		s.mu.Unlock()
		name := piToolName(event.ToolName)
		data := event.Args
		if len(data) == 0 || string(data) == "null" {
			data = json.RawMessage(`{}`)
		}
		s.emit(Event{Kind: ToolStart, TurnID: turnID, ToolID: event.ToolCallID, ToolName: name, Data: data})
	case "tool_execution_end":
		if event.ToolCallID == "" {
			return
		}
		s.mu.Lock()
		if s.turnID != turnID || s.toolDone[event.ToolCallID] {
			s.mu.Unlock()
			return
		}
		s.toolDone[event.ToolCallID] = true
		s.mu.Unlock()
		status := Completed
		if event.IsError {
			status = Failed
		}
		s.emit(Event{Kind: ToolEnd, TurnID: turnID, ToolID: event.ToolCallID, Data: piToolResult(event.Result), Status: status})
	case "auto_retry_end":
		if event.Success != nil && !*event.Success && event.FinalError != "" {
			s.mu.Lock()
			if s.turnID == turnID {
				s.lastError = event.FinalError
			}
			s.mu.Unlock()
		}
	case "extension_error":
		s.emit(Event{Kind: Failure, Error: "Pi extension: " + event.Error})
	case "agent_settled":
		s.settle(turnID, event.Aborted)
	}
}

func (s *piSession) liveTurn() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnID == "" {
		return "", false
	}
	return s.turnID, true
}

func (s *piSession) startReply(turnID string) {
	s.mu.Lock()
	if s.turnID != turnID {
		s.mu.Unlock()
		return
	}
	s.replySeq++
	s.replyID = fmt.Sprintf("as:pi:%s:%d", turnID, s.replySeq)
	s.replyOpen = true
	s.hadReply = true
	s.replyBuf.Reset()
	s.mu.Unlock()
}

func (s *piSession) appendText(turnID, delta string) {
	if delta == "" {
		return
	}
	var replyID string
	s.mu.Lock()
	if s.turnID != turnID {
		s.mu.Unlock()
		return
	}
	if !s.replyOpen {
		s.replySeq++
		s.replyID = fmt.Sprintf("as:pi:%s:%d", turnID, s.replySeq)
		s.replyOpen = true
		s.replyBuf.Reset()
	}
	s.hadReply = true
	s.replyBuf.WriteString(delta)
	replyID = s.replyID
	s.mu.Unlock()
	s.emit(Event{Kind: TextDelta, TurnID: turnID, ReplyID: replyID, Text: delta})
}

func (s *piSession) finishReply(turnID, text string) {
	s.mu.Lock()
	if s.turnID != turnID {
		s.mu.Unlock()
		return
	}
	if !s.replyOpen {
		if text == "" {
			s.mu.Unlock()
			return
		}
		s.replySeq++
		s.replyID = fmt.Sprintf("as:pi:%s:%d", turnID, s.replySeq)
		s.hadReply = true
	}
	replyID := s.replyID
	if text == "" {
		text = s.replyBuf.String()
	}
	s.replyOpen = false
	s.replyBuf.Reset()
	s.mu.Unlock()
	if text == "" {
		s.emit(Event{Kind: TextFlush, TurnID: turnID, ReplyID: replyID})
		return
	}
	s.emit(Event{Kind: TextFinal, TurnID: turnID, ReplyID: replyID, Text: text})
}

func (s *piSession) settle(turnID string, aborted bool) {
	s.mu.Lock()
	if s.turnID != turnID {
		s.mu.Unlock()
		return
	}
	stopping, lastError, lastStop := s.stopping, s.lastError, s.lastStop
	s.mu.Unlock()
	status := Completed
	errText := ""
	switch {
	case stopping:
		status = Canceled
	case aborted:
		status = Failed
		errText = "Pi 中止了本轮"
	case lastError != "":
		status = Failed
		errText = lastError
	case lastStop == "error":
		status = Failed
		errText = "Pi 返回了错误"
	}
	s.endTurn(turnID, status, errText)
}

func (s *piSession) endTurn(turnID string, status Status, errText string) {
	if turnID == "" {
		return
	}
	s.finishReply(turnID, "")
	s.mu.Lock()
	if s.turnID != turnID {
		s.mu.Unlock()
		return
	}
	sessionID := s.sessionID
	s.turnID = ""
	s.stopping = false
	s.replyOpen = false
	s.replyBuf.Reset()
	s.hadReply = false
	s.lastStop, s.lastError = "", ""
	s.toolStarted = nil
	s.toolDone = nil
	s.mu.Unlock()
	s.emit(Event{Kind: TurnEnd, TurnID: turnID, SessionID: sessionID, Status: status, Error: errText})
}

func (s *piSession) finished(err error) {
	s.mu.Lock()
	turnID, stopping := s.turnID, s.stopping
	waiting := s.waiting
	s.waiting = nil
	s.permPending = nil
	s.mu.Unlock()
	for _, receive := range waiting {
		receive(piRPC{Error: "Pi closed"})
	}
	if turnID == "" {
		return
	}
	if stopping {
		s.endTurn(turnID, Canceled, "")
		return
	}
	message := "Pi exited before returning a turn result"
	if err != nil {
		message += ": " + err.Error()
	}
	s.endTurn(turnID, Failed, message)
}

func piMessageText(raw json.RawMessage) string {
	return strings.Join(piTextBlocks(raw), "\n")
}

func piTextBlocks(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if text == "" {
			return nil
		}
		return []string{text}
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var texts []string
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	return texts
}

func piToolResult(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`""`)
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &result) == nil && len(result.Content) > 0 {
		parts := make([]string, 0, len(result.Content))
		for _, block := range result.Content {
			if block.Text != "" {
				parts = append(parts, block.Text)
			}
		}
		if len(parts) > 0 {
			data, _ := json.Marshal(strings.Join(parts, "\n"))
			return data
		}
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return raw
	}
	return json.RawMessage(`""`)
}

func piToolName(name string) string {
	switch strings.ToLower(name) {
	case "bash":
		return "Bash"
	case "read":
		return "Read"
	case "edit":
		return "Edit"
	case "write":
		return "Write"
	case "grep":
		return "Grep"
	case "find":
		return "Glob"
	case "ls":
		return "LS"
	case "codemode":
		return "CodeMode"
	}
	if name == "" {
		return "tool"
	}
	return name
}
