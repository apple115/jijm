package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const botToolCallTimeout = 30 * time.Second

type BotRunner struct {
	opts         Options
	claudeBin    string
	botTempDir   string
	botArgs      []string
	botEnv       []string
	events       chan Message
	eventsMu     sync.RWMutex
	eventsClosed bool
	doneCh       chan struct{}
	turns        chan botQueuedTurn

	stdinMu sync.Mutex
	stdin   io.WriteCloser

	mu         sync.Mutex
	closed     bool
	cmd        *exec.Cmd
	turnCancel context.CancelFunc
	pending    map[int]chan BotToolCallResult
	nextReqID  int
	closeOnce  sync.Once
}

type botQueuedTurn struct {
	text   string
	images []Image
}

type botCLIResult struct {
	text    string
	model   string
	subtype string
	isError bool
	errors  []string
	raw     json.RawMessage
}

func StartBot(_ context.Context, opts Options) (*BotRunner, error) {
	bin := strings.TrimSpace(opts.ClaudePath)
	if currentExternalLauncher() == nil {
		found, err := FindClaude(opts.ClaudePath)
		if err != nil {
			return nil, err
		}
		bin = found
	} else if bin == "" {
		bin = "claude"
	}
	botTempDir, err := os.MkdirTemp("", "jijm-bot-")
	if err != nil {
		return nil, fmt.Errorf("%w: 创建 bot 隔离目录失败：%v", ErrUnavailable, err)
	}
	args := buildBotArgs(opts)

	settings, inheritedEffort := settingsEnvForCLI()
	if opts.Effort == "" && inheritedEffort != "" {
		args = append(args, "--effort", inheritedEffort)
	}
	env := stripEffortEnv(withSettingsEnv(cleanEnv(os.Environ()), settings))

	r := &BotRunner{
		opts:       opts,
		claudeBin:  bin,
		botTempDir: botTempDir,
		botArgs:    args,
		botEnv:     env,
		events:     make(chan Message, 256),
		doneCh:     make(chan struct{}),
		turns:      make(chan botQueuedTurn, 16),
		pending:    make(map[int]chan BotToolCallResult),
	}
	r.emit(Message{Type: "ready"})
	go r.runLoop()
	return r, nil
}

func buildBotArgs(opts Options) []string {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--tools", "",
		"--strict-mcp-config",
		"--setting-sources", "",
		"--disable-slash-commands",
		"--no-session-persistence",
		"--permission-mode", "dontAsk",
		"--permission-prompts", "none",
	}
	if sp := strings.TrimSpace(opts.SystemPrompt); sp != "" {
		args = append(args, "--system-prompt", sp)
	}
	if model := strings.TrimSpace(opts.Model); model != "" {
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(opts.Effort); effort != "" && validEffort(effort) {
		args = append(args, "--effort", effort)
	}
	return args
}

func (r *BotRunner) Turn(ctx context.Context, text string, images ...Image) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.isClosed() {
		return ErrClosed
	}
	select {
	case r.turns <- botQueuedTurn{text: text, images: append([]Image(nil), images...)}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *BotRunner) SetModel(_ string, _ int) error { return nil }

func (r *BotRunner) Events() <-chan Message { return r.events }

func (r *BotRunner) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	closed := r.closed
	cancel := r.turnCancel
	cmd := r.cmd
	r.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(os.Interrupt)
	}
	return nil
}

func (r *BotRunner) BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrClosed
	}
	ch := r.pending[requestID]
	r.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case ch <- BotToolCallResult{OK: ok, Payload: payload, Error: errText}:
	default:
	}
	return nil
}

func (r *BotRunner) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		cancel := r.turnCancel
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		close(r.turns)
		r.stdinMu.Lock()
		if r.stdin != nil {
			_ = r.stdin.Close()
		}
		r.stdinMu.Unlock()
		go func() {
			select {
			case <-r.doneCh:
			case <-time.After(3 * time.Second):
				r.mu.Lock()
				cmd := r.cmd
				r.mu.Unlock()
				if cmd != nil && cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			}
		}()
	})
	return nil
}

func (r *BotRunner) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

func (r *BotRunner) emit(m Message) {
	r.eventsMu.RLock()
	defer r.eventsMu.RUnlock()
	if r.eventsClosed {
		return
	}
	select {
	case r.events <- m:
	case <-r.doneCh:
	}
}

func (r *BotRunner) runLoop() {
	defer cleanupDir(r.botTempDir)
	defer func() {
		close(r.doneCh)
		r.eventsMu.Lock()
		r.eventsClosed = true
		close(r.events)
		r.eventsMu.Unlock()
	}()

	for turn := range r.turns {
		if !r.executeTurn(turn) {
			return
		}
	}
}

func (r *BotRunner) writeUserMessage(text string, images []Image) error {
	raw, err := encodeStreamUserMessage(text, images)
	if err != nil {
		return err
	}
	r.stdinMu.Lock()
	defer r.stdinMu.Unlock()
	if r.isClosed() || r.stdin == nil {
		return ErrClosed
	}
	_, err = r.stdin.Write(append(raw, '\n'))
	return err
}

func (r *BotRunner) turnArgs() []string {
	args := r.botArgs
	if r.opts.BotContextProvider == nil {
		return args
	}
	fresh := strings.TrimSpace(r.opts.BotContextProvider())
	if fresh == "" {
		return args
	}
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out)-1; i++ {
		if out[i] == "--system-prompt" {
			out[i+1] = fresh
			return out
		}
	}
	return append(out, "--system-prompt", fresh)
}

func (r *BotRunner) executeTurn(turn botQueuedTurn) bool {
	if r.isClosed() {
		return false
	}

	turnCtx, cancel := context.WithCancel(context.Background())
	var (
		cmd    *exec.Cmd
		stdin  io.WriteCloser
		stdout io.ReadCloser
		ext    *ExternalProcess
		err    error
	)
	if launcher := currentExternalLauncher(); launcher != nil {
		e, handled, lerr := launcher(turnCtx, r.opts, r.turnArgs(), r.botEnv)
		if handled {
			if lerr != nil {
				cancel()
				errMsg := fmt.Sprintf("启动 claude 失败（claude=%s）：%v", r.claudeBin, lerr)
				r.emit(Message{Type: "error", Error: errMsg})
				r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{errMsg}})
				return true
			}
			ext = e
			stdin = ext.Stdin
			stdout = ext.Stdout
		}
	}
	if ext == nil {
		cmd = exec.CommandContext(turnCtx, r.claudeBin, r.turnArgs()...)
		if r.botTempDir != "" {
			cmd.Dir = r.botTempDir
		}
		cmd.Env = r.botEnv
		if r.opts.Stderr != nil {
			cmd.Stderr = r.opts.Stderr
		} else {
			cmd.Stderr = io.Discard
		}

		stdin, err = cmd.StdinPipe()
		if err != nil {
			cancel()
			r.emit(Message{Type: "error", Error: err.Error()})
			r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
			return true
		}
		stdout, err = cmd.StdoutPipe()
		if err != nil {
			_ = stdin.Close()
			cancel()
			r.emit(Message{Type: "error", Error: err.Error()})
			r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
			return true
		}
		if err := cmd.Start(); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			cancel()
			errMsg := fmt.Sprintf("启动 claude 失败（claude=%s）：%v", r.claudeBin, err)
			r.emit(Message{Type: "error", Error: errMsg})
			r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{errMsg}})
			return true
		}
	}

	results := make(chan botCLIResult, 8)
	r.stdinMu.Lock()
	r.stdin = stdin
	r.stdinMu.Unlock()
	r.mu.Lock()
	r.cmd = cmd
	r.turnCancel = cancel
	r.mu.Unlock()

	waitFn := func() error {
		if ext != nil {
			return ext.Wait()
		}
		if cmd != nil {
			return cmd.Wait()
		}
		return nil
	}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		r.readStdout(stdout, results, waitFn)
	}()

	defer func() {
		cancel()
		r.stdinMu.Lock()
		if r.stdin == stdin {
			r.stdin = nil
		}
		r.stdinMu.Unlock()
		_ = stdin.Close()
		r.mu.Lock()
		if r.cmd == cmd {
			r.cmd = nil
		}
		r.turnCancel = nil
		r.mu.Unlock()
		<-readDone
	}()

	if err := r.writeUserMessage(turn.text, turn.images); err != nil {
		r.emit(Message{Type: "error", Error: err.Error()})
		r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
		return !r.isClosed()
	}

	const maxFormatRetries = 2
	formatRetries := 0

	for round := 1; round <= MaxBotToolRounds+1; round++ {
		var (
			res botCLIResult
			ok  bool
		)
		select {
		case res, ok = <-results:
			if !ok {
				if turnCtx.Err() != nil && !r.isClosed() {
					r.emit(Message{Type: "turn_end", Subtype: "interrupted", IsError: false})
					return true
				}
				if r.isClosed() {
					r.emit(Message{Type: "closed"})
					return false
				}
				r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{"bot process exited before returning a result"}})
				return true
			}
		case <-turnCtx.Done():
			if r.isClosed() {
				r.emit(Message{Type: "closed"})
				return false
			}
			r.emit(Message{Type: "turn_end", Subtype: "interrupted", IsError: false})
			return true
		}
		if res.isError {
			if len(res.raw) > 0 {
				r.emit(Message{Type: "event", Event: res.raw})
			}
			r.emit(Message{
				Type:    "turn_end",
				Subtype: res.subtype,
				IsError: true,
				Errors:  res.errors,
			})
			return true
		}

		env, parsed := ParseBotEnvelope(res.text)
		brokenEnvelope := !parsed && LooksLikeBrokenBotEnvelope(res.text)
		if !parsed && len(env.Calls) == 0 && formatRetries < maxFormatRetries && round <= MaxBotToolRounds &&
			((ContainsDSML(res.text) && strings.TrimSpace(env.Reply) == "") || brokenEnvelope) {
			formatRetries++
			if err := r.writeUserMessage(botFormatRetryMessage(res.text), nil); err != nil {
				r.emit(Message{Type: "error", Error: err.Error()})
				r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
				return !r.isClosed()
			}
			continue
		}
		if brokenEnvelope {
			errMsg := "bot tool call failed: invalid JSON envelope"
			if reason := botEnvelopeParseError(res.text); reason != "" {
				errMsg += " (" + reason + ")"
			}
			r.emit(Message{
				Type:    "turn_end",
				Subtype: "error",
				IsError: true,
				Errors:  []string{errMsg},
			})
			return true
		}
		if !parsed || len(env.Calls) == 0 || round > MaxBotToolRounds {
			reply := strings.TrimSpace(StripDSML(env.Reply))
			endMsg := Message{Type: "turn_end", Subtype: "success"}
			if reply != "" || len(env.Images) > 0 {
				r.emit(Message{
					Type:  "event",
					Event: SynthesizeAssistantEvent(reply, res.model, env.Images),
				})
			} else {
				endMsg.Silence = strings.TrimSpace(env.Silence)
				endMsg.HoldNote = strings.TrimSpace(env.HoldNote)
			}
			r.emit(endMsg)
			return true
		}

		if pre := strings.TrimSpace(env.Reply); pre != "" {
			r.emit(Message{
				Type:  "event",
				Event: SynthesizeAssistantEvent(pre, res.model, nil),
			})
		}

		toolResults := make([]BotToolCallResult, 0, len(env.Calls))
		for _, call := range env.Calls {
			toolRes, alive := r.invokeTool(turnCtx, call)
			if !alive {
				r.emit(Message{Type: "turn_end", Subtype: "interrupted", IsError: false})
				return true
			}
			toolResults = append(toolResults, toolRes)
		}

		nextText := FormatBotToolResults(toolResults, round == MaxBotToolRounds)
		if err := r.writeUserMessage(nextText, nil); err != nil {
			r.emit(Message{Type: "error", Error: err.Error()})
			r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
			return !r.isClosed()
		}
	}
	r.emit(Message{Type: "turn_end", Subtype: "success"})
	return true
}

func (r *BotRunner) readStdout(stdout io.Reader, results chan<- botCLIResult, waitFn func() error) {
	defer close(results)

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var lastAssistantText string
	var lastModel string

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		var frame struct {
			Type    string   `json:"type"`
			Subtype string   `json:"subtype"`
			Model   string   `json:"model"`
			Result  string   `json:"result"`
			IsError bool     `json:"is_error"`
			Errors  []string `json:"errors"`
			Message *struct {
				Model   string `json:"model"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			continue
		}
		switch frame.Type {
		case "system":
			if frame.Subtype == "init" && frame.Model != "" {
				lastModel = frame.Model
				r.emit(Message{Type: "model", Model: frame.Model})
			}
		case "assistant":
			if frame.Message != nil {
				if frame.Message.Model != "" {
					lastModel = frame.Message.Model
					r.emit(Message{Type: "model", Model: frame.Message.Model})
				}
				var parts []string
				for _, b := range frame.Message.Content {
					if b.Type == "text" && b.Text != "" {
						parts = append(parts, b.Text)
					}
				}
				if len(parts) > 0 {
					lastAssistantText = strings.Join(parts, "\n")
				}
			}
		case "result":
			text := frame.Result
			if strings.TrimSpace(text) == "" {
				text = lastAssistantText
			}
			lastAssistantText = ""
			isErr := frame.IsError || (frame.Subtype != "" && frame.Subtype != "success")
			results <- botCLIResult{
				text:    text,
				model:   lastModel,
				subtype: frame.Subtype,
				isError: isErr,
				errors:  frame.Errors,
				raw:     json.RawMessage(append([]byte(nil), line...)),
			}
		}
	}
	if waitFn != nil {
		_ = waitFn()
	}
}

func (r *BotRunner) invokeTool(ctx context.Context, call BotToolCall) (BotToolCallResult, bool) {
	ch := make(chan BotToolCallResult, 1)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return BotToolCallResult{Tool: call.Tool, OK: false, Error: "session closed"}, false
	}
	r.nextReqID++
	reqID := r.nextReqID
	r.pending[reqID] = ch
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		delete(r.pending, reqID)
		r.mu.Unlock()
	}()

	r.emit(Message{
		Type:      "bot_request",
		RequestID: reqID,
		Op:        call.Tool,
		Args:      call.Args,
	})

	timer := time.NewTimer(botToolCallTimeout)
	defer timer.Stop()

	select {
	case res := <-ch:
		res.Tool = call.Tool
		return res, true
	case <-ctx.Done():
		return BotToolCallResult{Tool: call.Tool, OK: false, Error: "interrupted"}, false
	case <-timer.C:
		return BotToolCallResult{Tool: call.Tool, OK: false, Error: "bot tool call timed out"}, true
	}
}
