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

// BotRunner runs isolated bot turns on demand: each Turn spawns a fresh
// `claude -p` process for that turn's JSON tool loop and exits when done,
// leaving zero processes running while idle.
type BotRunner struct {
	opts       Options
	claudeBin  string
	botTempDir string
	botArgs    []string
	botEnv     []string
	events     chan Message
	doneCh     chan struct{}
	turns      chan botQueuedTurn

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

// StartBot initializes a TurnRunner-backed bot session using Claude Code.
// No claude subprocess is spawned until Turn is called.
func StartBot(_ context.Context, opts Options) (*BotRunner, error) {
	bin, err := FindClaude(opts.ClaudePath)
	if err != nil {
		return nil, err
	}
	botTempDir, err := os.MkdirTemp("", "jijm-bot-")
	if err != nil {
		return nil, fmt.Errorf("%w: 创建 bot 隔离目录失败：%v", ErrUnavailable, err)
	}
	args := buildBotArgs(opts)
	// --setting-sources "" skips ~/.claude/settings.json, so forward its
	// env block explicitly to preserve ANTHROPIC_BASE_URL / auth routing.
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

// Turn queues one bot turn for execution.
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

// SetModel is a no-op stub for engineSession compatibility.
func (r *BotRunner) SetModel(_ string, _ int) error { return nil }

// Events returns the Message stream. It closes when the runner shuts down.
func (r *BotRunner) Events() <-chan Message { return r.events }

// Interrupt cancels the currently running bot turn and its subprocess.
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

// BotResult delivers the host's result for a pending bot_request frame.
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

// Close shuts down the bot runner and any active turn subprocess.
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
	defer func() { _ = recover() }()
	r.events <- m
}

func (r *BotRunner) runLoop() {
	defer close(r.events)
	defer close(r.doneCh)
	defer cleanupDir(r.botTempDir)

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
	cmd := exec.CommandContext(turnCtx, r.claudeBin, r.turnArgs()...)
	if r.botTempDir != "" {
		cmd.Dir = r.botTempDir
	}
	cmd.Env = r.botEnv
	if r.opts.Stderr != nil {
		cmd.Stderr = r.opts.Stderr
	} else {
		cmd.Stderr = io.Discard
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		r.emit(Message{Type: "error", Error: err.Error()})
		r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
		return true
	}
	stdout, err := cmd.StdoutPipe()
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

	results := make(chan botCLIResult, 8)
	r.stdinMu.Lock()
	r.stdin = stdin
	r.stdinMu.Unlock()
	r.mu.Lock()
	r.cmd = cmd
	r.turnCancel = cancel
	r.mu.Unlock()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		r.readStdout(stdout, results, cmd)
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
	const botFormatRetryPrompt = "Invalid output format: do NOT use DSML or XML tool-call tags. Return ONLY a single valid JSON object: {\"calls\":[...],\"reply\":\"...\"}."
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
		if !parsed && len(env.Calls) == 0 && formatRetries < maxFormatRetries && round <= MaxBotToolRounds &&
			((ContainsDSML(res.text) && strings.TrimSpace(env.Reply) == "") || LooksLikeBrokenBotEnvelope(res.text)) {
			formatRetries++
			if err := r.writeUserMessage(botFormatRetryPrompt, nil); err != nil {
				r.emit(Message{Type: "error", Error: err.Error()})
				r.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
				return !r.isClosed()
			}
			continue
		}
		if !parsed || len(env.Calls) == 0 || round > MaxBotToolRounds {
			reply := strings.TrimSpace(StripDSML(env.Reply))
			if reply != "" || len(env.Images) > 0 {
				r.emit(Message{
					Type:  "event",
					Event: SynthesizeAssistantEvent(reply, res.model, env.Images),
				})
			}
			r.emit(Message{Type: "turn_end", Subtype: "success"})
			return true
		}

		// If the bot included a short acknowledgement before calling tools,
		// surface it immediately so the user sees progress.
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

func (r *BotRunner) readStdout(stdout io.Reader, results chan<- botCLIResult, cmd *exec.Cmd) {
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
	_ = cmd.Wait()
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
