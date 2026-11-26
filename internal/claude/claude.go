// Package claude drives the local Claude Code CLI binary directly over its
// line-delimited stream-json protocol, with no Node sidecar or Agent SDK.
//
// Two runtime modes share one long-lived ClaudeModel process abstraction:
//   - Chat mode: inherits the user's native Claude Code configuration (global
//     MCP servers, OAuth auth, plugins, skills, CLAUDE.md and settings.json)
//     with session persistence (--resume) and auto / bypassPermissions modes.
//   - Bot mode: isolated empty cwd with --tools "", --strict-mcp-config,
//     --setting-sources "", --disable-slash-commands, --no-session-persistence,
//     and a pure-JSON tool call loop ({"calls":[...],"reply":"..."}) bridged
//     to the host's project-scoped bot tools via bot_request / BotResult.
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/fsutil"
)

// ErrUnavailable says the local claude CLI binary cannot be found or started.
var ErrUnavailable = errors.New("claude cli unavailable")

// ErrClosed is returned by commands sent after Close.
var ErrClosed = errors.New("claude session closed")

// SlashCommand describes one command or skill advertised by Claude CLI init.
type SlashCommand struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ArgumentHint string   `json:"argument_hint"`
	Aliases      []string `json:"aliases,omitempty"`
	Builtin      bool     `json:"builtin,omitempty"`
}

// ModelInfo describes one model choice available to the chat composer.
type ModelInfo struct {
	Value         string          `json:"value"`
	DisplayName   string          `json:"display_name"`
	Description   string          `json:"description"`
	ResolvedModel string          `json:"resolved_model,omitempty"`
	Reasoning     *ModelReasoning `json:"reasoning,omitempty"`
}

type ModelReasoning struct {
	Efforts   []string `json:"efforts"`
	IsDefault bool     `json:"is_default,omitempty"`
}

// Message is one frame emitted by ClaudeModel to package app.
type Message struct {
	Type      string          `json:"type"` // ready / commands / models / model / bot_request / title / event / turn_end / error / closed
	PID       int             `json:"pid,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Event     json.RawMessage `json:"event,omitempty"`
	Subtype   string          `json:"subtype,omitempty"`
	Errors    []string        `json:"errors,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Error     string          `json:"error,omitempty"`
	Title     string          `json:"title,omitempty"`
	Source    string          `json:"source,omitempty"`
	Queued    *int            `json:"count,omitempty"`
	Commands  []SlashCommand  `json:"commands,omitempty"`
	Models    []ModelInfo     `json:"models,omitempty"`
	Model     string          `json:"model,omitempty"`
	Scope     string          `json:"scope,omitempty"`
	RequestID int             `json:"request_id,omitempty"`
	Selected  *string         `json:"selected,omitempty"`
	Known     bool            `json:"known,omitempty"`
	Effective *string         `json:"effective,omitempty"`
	Mode      string          `json:"mode,omitempty"`
	Op        string          `json:"op,omitempty"`
	Args      json.RawMessage `json:"args,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	OK        bool            `json:"ok,omitempty"`
}

// Image is one image attached to a user turn.
type Image struct {
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

// Options configures one long-lived ClaudeModel CLI process.
type Options struct {
	// SSHLogsMCPConfig configures the session-scoped SSH log tools.
	SSHLogsMCPConfig string
	// Cwd is the working directory for chat sessions. Bot sessions always run
	// in an isolated temporary empty directory instead.
	Cwd string
	// Resume continues a previous Claude CLI session id (chat mode only).
	Resume string
	// ForkSession passes --fork-session alongside Resume so an ephemeral side
	// query (/btw) branches from the main session without mutating it.
	ForkSession bool
	// NoSessionPersistence passes --no-session-persistence in chat mode so
	// ephemeral side queries (/btw) leave no session file on disk.
	NoSessionPersistence bool
	// SystemPrompt is appended to Claude Code's system prompt in chat mode, or
	// replaces the system prompt completely in bot mode (--system-prompt).
	SystemPrompt string
	// Model overrides the CLI's configured model when set.
	Model string
	// Effort is a per-chat override (low, medium, high, xhigh, max).
	Effort string
	// PermissionMode is "auto" (default) or "bypassPermissions" for chat mode.
	PermissionMode string
	// AutoTitle generates a short title after the first successful chat turn.
	AutoTitle bool
	// ChatID labels diagnostic stderr output.
	ChatID string
	// BotChat runs the isolated brain.ts-style bot protocol instead of chat mode.
	BotChat bool
	// IncludePartial controls --include-partial-messages in chat mode (default true).
	IncludePartial *bool
	// ClaudePath is the explicit path to the local claude CLI binary; empty
	// autodetects via JIJM_CLAUDE, PATH and standard install directories.
	ClaudePath string
	// HCPath is the resolved hc executable; its directory is prepended to PATH
	// so chat sessions can run `hc` even when launched from Finder.
	HCPath string
	// Stderr receives the CLI's stderr logs in chat mode; nil defaults to os.Stderr.
	// Bot mode discards stderr unless explicitly provided.
	Stderr io.Writer
}

// Session aliases ClaudeModel so existing callers keep a clean package name.
type Session = ClaudeModel

// ClaudeModel owns one long-lived local `claude -p --input-format stream-json
// --output-format stream-json` process.
type ClaudeModel struct {
	opts       Options
	claudeBin  string
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	events     chan Message
	doneCh     chan struct{}
	botTempDir string

	stdinMu sync.Mutex

	mu             sync.Mutex
	closed         bool
	sessionID      string
	currentModel   string
	firstUserText  string
	titleGenerated bool
	closeOnce      sync.Once

	// Bot-mode coordination (unused in chat mode).
	botArgs       []string
	botEnv        []string
	botTurns      chan botQueuedTurn
	botPending    map[int]chan BotToolCallResult
	botNextReqID  int
	botTurnCancel context.CancelFunc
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

// Lookup seams replaced by tests.
var (
	fileExists = func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	lookupPath  = exec.LookPath
	userHomeDir = os.UserHomeDir
)

// Find locates the local claude CLI binary with no configured path.
func Find() (string, error) {
	return FindClaude("")
}

// FindClaude locates the local claude CLI binary. JIJM_CLAUDE wins, then the
// configured settings path, then PATH, then standard install directories that
// a Finder-launched app does not inherit on PATH.
func FindClaude(configured string) (string, error) {
	return fsutil.FindExecutable(fsutil.ExecutableSpec{
		Name:        "claude",
		EnvVar:      "JIJM_CLAUDE",
		Configured:  configured,
		FileExists:  fileExists,
		LookPath:    lookupPath,
		UserHomeDir: userHomeDir,
		ExtraCandidates: func(home string) []string {
			if home == "" {
				return nil
			}
			return []string{
				filepath.Join(home, ".claude", "local", "claude"),
				filepath.Join(home, ".local", "bin", "claude"),
			}
		},
		MissingEnvError: func(p, _ string) error {
			return fmt.Errorf("%w: JIJM_CLAUDE=%s 不存在；请在设置里指定 claude 路径（%s）",
				ErrUnavailable, p, claudeSearched())
		},
		MissingConfiguredError: func(p, _ string) error {
			return fmt.Errorf("%w: 设置里的 claude 路径 %s 不存在；请在设置里指定 claude 路径（%s）",
				ErrUnavailable, p, claudeSearched())
		},
		NotFoundError: func(_ string) error {
			return fmt.Errorf("%w: 未找到 claude CLI（%s）；请安装 Claude Code 或在设置里指定 claude 路径",
				ErrUnavailable, claudeSearched())
		},
	})
}

func claudeSearched() string {
	return "已搜索：JIJM_CLAUDE、设置中的 claude 路径、PATH、" + strings.Join(claudeCandidates(), "、")
}

func claudeCandidates() []string {
	return fsutil.StandardExecutableCandidates("claude", userHomeDir, func(home string) []string {
		if home == "" {
			return nil
		}
		return []string{
			filepath.Join(home, ".claude", "local", "claude"),
			filepath.Join(home, ".local", "bin", "claude"),
		}
	})
}

// NormalizePermissionMode clamps stored or supplied chat permission modes to
// the two modes supported by ClaudeModel: "auto" (default) and "bypassPermissions".
func NormalizePermissionMode(mode string) string {
	if strings.TrimSpace(mode) == "bypassPermissions" {
		return "bypassPermissions"
	}
	return "auto"
}

// Start spawns one long-lived local claude CLI process (ClaudeModel).
func Start(ctx context.Context, opts Options) (*ClaudeModel, error) {
	bin, err := FindClaude(opts.ClaudePath)
	if err != nil {
		return nil, err
	}

	if opts.BotChat {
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

		s := &ClaudeModel{
			opts:       opts,
			claudeBin:  bin,
			events:     make(chan Message, 256),
			doneCh:     make(chan struct{}),
			botTempDir: botTempDir,
			botArgs:    args,
			botEnv:     env,
			botTurns:   make(chan botQueuedTurn, 16),
			botPending: make(map[int]chan BotToolCallResult),
		}
		s.emit(Message{Type: "ready"})
		go s.runBotLoop()
		return s, nil
	}

	workDir := opts.Cwd
	args := buildChatArgs(opts)
	// Chat inherits native ~/.claude/settings.json directly. Only strip
	// CLAUDE_CODE_EFFORT_LEVEL when an explicit per-chat effort overrides it.
	baseEnv := cleanEnv(os.Environ())
	if strings.TrimSpace(opts.Effort) != "" {
		baseEnv = stripEffortEnv(baseEnv)
	}
	env := withHCPath(baseEnv, opts.HCPath)

	cmd := exec.CommandContext(ctx, bin, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = env
	if opts.Stderr != nil {
		cmd.Stderr = opts.Stderr
	} else {
		cmd.Stderr = os.Stderr
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("%w: 启动 claude 失败（claude=%s）：%v；请在设置里指定 claude 路径",
			ErrUnavailable, bin, err)
	}

	s := &ClaudeModel{
		opts:      opts,
		claudeBin: bin,
		cmd:       cmd,
		stdin:     stdin,
		events:    make(chan Message, 256),
		doneCh:    make(chan struct{}),
	}

	// Emit initial ready + local model palette immediately so the UI unlocks.
	s.emit(Message{Type: "ready", PID: cmd.Process.Pid})
	s.emit(Message{Type: "models", Models: LocalModels()})
	go s.readChatStdout(stdout)

	return s, nil
}

func buildChatArgs(opts Options) []string {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
	}
	if opts.SSHLogsMCPConfig != "" {
		args = append(args, "--mcp-config", opts.SSHLogsMCPConfig)
	}

	if opts.IncludePartial == nil || *opts.IncludePartial {
		args = append(args, "--include-partial-messages")
	}
	mode := NormalizePermissionMode(opts.PermissionMode)
	args = append(args, "--permission-mode", mode)
	if mode == "bypassPermissions" {
		args = append(args, "--allow-dangerously-skip-permissions")
	}
	if sp := strings.TrimSpace(opts.SystemPrompt); sp != "" {
		args = append(args, "--append-system-prompt", sp)
	}
	if resume := strings.TrimSpace(opts.Resume); resume != "" {
		args = append(args, "--resume", resume)
		if opts.ForkSession {
			args = append(args, "--fork-session")
		}
	}
	if opts.NoSessionPersistence {
		args = append(args, "--no-session-persistence")
	}
	if model := strings.TrimSpace(opts.Model); model != "" {
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(opts.Effort); effort != "" && validEffort(effort) {
		args = append(args, "--effort", effort)
	}
	return args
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

func cleanupDir(dir string) {
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// cleanEnv drops hc's terminal variables and nested Claude Code markers so a
// GUI launched from a Claude/hc terminal does not confuse the child CLI.
func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "HC_") ||
			key == "CLAUDE_CODE_CHILD_SESSION" ||
			key == "CLAUDECODE" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func stripEffortEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if key == effortEnvKey {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// withHCPath puts the resolved hc executable's directory first on PATH so the
// chat agent's `hc ...` works even when jijm was launched by Finder.
func withHCPath(env []string, hcPath string) []string {
	hcPath = strings.TrimSpace(hcPath)
	dir := filepath.Dir(hcPath)
	if hcPath == "" || dir == "." || dir == string(filepath.Separator) {
		return env
	}
	for i, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		if key != "PATH" {
			continue
		}
		if parts := filepath.SplitList(value); len(parts) > 0 && parts[0] == dir {
			return env
		}
		out := append([]string(nil), env...)
		out[i] = "PATH=" + dir + string(os.PathListSeparator) + value
		return out
	}
	return append(env, "PATH="+dir)
}

const effortEnvKey = "CLAUDE_CODE_EFFORT_LEVEL"

func validEffort(level string) bool {
	switch level {
	case "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// settingsEnv reads the env block of Claude Code's ~/.claude/settings.json.
func settingsEnv() map[string]string {
	dir, err := claudeConfigDir()
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return nil
	}
	var settings struct {
		Env map[string]any `json:"env"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil
	}
	out := make(map[string]string, len(settings.Env))
	for key, value := range settings.Env {
		if s, ok := value.(string); ok {
			out[key] = s
		}
	}
	return out
}

func settingsEnvForCLI() (map[string]string, string) {
	env := settingsEnv()
	value, ok := env[effortEnvKey]
	if !ok {
		return env, ""
	}
	delete(env, effortEnvKey)
	if validEffort(value) {
		return env, value
	}
	return env, ""
}

func claudeConfigDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	home, err := userHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

func withSettingsEnv(env []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+len(overrides))
	applied := make(map[string]bool, len(overrides))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if value, ok := overrides[key]; ok {
			out = append(out, key+"="+value)
			applied[key] = true
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		if !applied[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key+"="+overrides[key])
	}
	return out
}

// LocalModels builds the composer's model choices from ~/.claude/settings.json
// plus standard Claude Code aliases, with no SDK control-plane lookup needed.
func LocalModels() []ModelInfo {
	env := settingsEnv()
	return modelsFromSettingsEnv(env)
}

func modelsFromSettingsEnv(env map[string]string) []ModelInfo {
	seen := make(map[string]bool)
	var out []ModelInfo
	add := func(m ModelInfo) {
		val := strings.TrimSpace(m.Value)
		if val == "" || seen[val] {
			return
		}
		seen[val] = true
		m.Value = val
		if m.DisplayName == "" {
			m.DisplayName = val
		}
		out = append(out, m)
	}

	sonnetResolved := strings.TrimSpace(env["ANTHROPIC_DEFAULT_SONNET_MODEL"])
	opusResolved := strings.TrimSpace(env["ANTHROPIC_DEFAULT_OPUS_MODEL"])
	haikuResolved := strings.TrimSpace(env["ANTHROPIC_DEFAULT_HAIKU_MODEL"])
	smallResolved := strings.TrimSpace(env["ANTHROPIC_SMALL_FAST_MODEL"])

	add(ModelInfo{Value: "sonnet", DisplayName: "Sonnet", Description: "默认推荐模型", ResolvedModel: sonnetResolved})
	add(ModelInfo{Value: "opus", DisplayName: "Opus", Description: "高能力深度推理模型", ResolvedModel: opusResolved})
	add(ModelInfo{Value: "haiku", DisplayName: "Haiku", Description: "轻量快速模型", ResolvedModel: haikuResolved})

	for _, id := range []string{opusResolved, sonnetResolved, haikuResolved, smallResolved} {
		if id != "" {
			add(ModelInfo{Value: id, DisplayName: id, Description: "来自 ~/.claude/settings.json"})
		}
	}
	if caps := strings.TrimSpace(env["CLAUDE_CODE_MODEL_CAPABILITIES"]); caps != "" {
		for _, entry := range strings.Split(caps, ";") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			id, _, _ := strings.Cut(entry, "=")
			id = strings.TrimSpace(id)
			if id != "" {
				add(ModelInfo{Value: id, DisplayName: id, Description: "来自 ~/.claude/settings.json"})
			}
		}
	}
	return out
}

// readChatStdout reads Claude CLI's stream-json output in chat mode and maps
// it onto jijm's Message frames.
func (s *ClaudeModel) readChatStdout(r io.Reader) {
	defer close(s.events)
	defer close(s.doneCh)
	defer cleanupDir(s.botTempDir)

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	pendingContext := make(map[string]struct{})
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		var env struct {
			UUID          string          `json:"uuid"`
			NumTurns      int             `json:"num_turns"`
			Type          string          `json:"type"`
			Subtype       string          `json:"subtype"`
			SessionID     string          `json:"session_id"`
			Model         string          `json:"model"`
			IsError       bool            `json:"is_error"`
			Errors        []string        `json:"errors"`
			Result        string          `json:"result"`
			SlashCommands json.RawMessage `json:"slash_commands"`
			Message       *struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		raw := json.RawMessage(append([]byte(nil), line...))

		if env.SessionID != "" {
			s.noteSessionID(env.SessionID)
		}

		switch env.Type {
		case "system":
			if env.Subtype == "init" {
				if env.SessionID != "" {
					s.emit(Message{Type: "ready", SessionID: env.SessionID})
				}
				if cmds := parseInitSlashCommands(env.SlashCommands); cmds != nil {
					s.emit(Message{Type: "commands", Commands: cmds})
				}
				if env.Model != "" {
					s.noteModel(env.Model)
				}
			}
			s.emit(Message{Type: "event", Event: raw})

		case "assistant":
			if env.Message != nil && env.Message.Model != "" && env.Message.Model != "<synthetic>" {
				s.noteModel(env.Message.Model)
			}
			s.emit(Message{Type: "event", Event: raw})

		case "control_response":
			id, usage := DecodeContextUsage(raw)
			if _, ok := pendingContext[id]; ok {
				delete(pendingContext, id)
				if usage != nil && usage.MaxTokens > 0 {
					s.emit(Message{Type: "context_snapshot", Event: raw})
				}
			} else {
				s.emit(Message{Type: "event", Event: raw})
			}

		case "result":
			// The control request reads the live session without adding a
			// slash-command exchange to its transcript.
			if !s.opts.NoSessionPersistence && !env.IsError && env.Subtype == "success" && env.NumTurns > 0 && env.UUID != "" {
				if len(pendingContext) >= 32 {
					clear(pendingContext)
				}
				id := ContextUsageRequestPrefix + env.UUID
				if s.requestContextUsage(id) == nil {
					pendingContext[id] = struct{}{}
				}
			}
			s.emit(Message{Type: "event", Event: raw})
			isErr := env.IsError || (env.Subtype != "" && env.Subtype != "success")
			s.emit(Message{
				Type:      "turn_end",
				SessionID: env.SessionID,
				Subtype:   env.Subtype,
				IsError:   isErr,
				Errors:    env.Errors,
			})
			if !isErr {
				s.maybeGenerateTitle(env.SessionID, env.Result)
			}

		default:
			if env.Type != "" {
				s.emit(Message{Type: "event", Event: raw})
			}
		}
	}
	if err := scanner.Err(); err != nil {
		s.emit(Message{Type: "error", Error: err.Error()})
	}
	_ = s.cmd.Wait()
}

func parseInitSlashCommands(raw json.RawMessage) []SlashCommand {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var names []string
	if err := json.Unmarshal(trimmed, &names); err == nil {
		out := make([]SlashCommand, 0, len(names))
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			out = append(out, SlashCommand{Name: name})
		}
		return out
	}
	var objs []SlashCommand
	if err := json.Unmarshal(trimmed, &objs); err == nil {
		return objs
	}
	return nil
}

func (s *ClaudeModel) noteSessionID(id string) {
	s.mu.Lock()
	s.sessionID = id
	s.mu.Unlock()
}

func (s *ClaudeModel) noteModel(model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	s.mu.Lock()
	changed := s.currentModel != model
	s.currentModel = model
	s.mu.Unlock()
	if changed {
		s.emit(Message{Type: "model", Model: model})
	}
}

// readBotStdout collects each CLI turn result from one per-turn bot process
// and feeds it to executeBotTurn.
func (s *ClaudeModel) readBotStdout(r io.Reader, results chan<- botCLIResult, cmd *exec.Cmd) {
	defer close(results)

	scanner := bufio.NewScanner(r)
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
				s.noteModel(frame.Model)
			}
		case "assistant":
			if frame.Message != nil {
				if frame.Message.Model != "" {
					lastModel = frame.Message.Model
					s.noteModel(frame.Message.Model)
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

// runBotLoop executes queued bot user turns one by one, driving the pure-JSON
// {"calls":[...],"reply":"..."} tool loop against the host's bot tools.
func (s *ClaudeModel) runBotLoop() {
	defer close(s.events)
	defer close(s.doneCh)
	defer cleanupDir(s.botTempDir)

	for turn := range s.botTurns {
		if !s.executeBotTurn(turn) {
			return
		}
	}
}

const botToolCallTimeout = 30 * time.Second

func (s *ClaudeModel) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *ClaudeModel) executeBotTurn(turn botQueuedTurn) bool {
	if s.isClosed() {
		return false
	}

	turnCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(turnCtx, s.claudeBin, s.botArgs...)
	if s.botTempDir != "" {
		cmd.Dir = s.botTempDir
	}
	cmd.Env = s.botEnv
	if s.opts.Stderr != nil {
		cmd.Stderr = s.opts.Stderr
	} else {
		cmd.Stderr = io.Discard
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		s.emit(Message{Type: "error", Error: err.Error()})
		s.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
		return true
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		s.emit(Message{Type: "error", Error: err.Error()})
		s.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
		return true
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		cancel()
		errMsg := fmt.Sprintf("启动 claude 失败（claude=%s）：%v", s.claudeBin, err)
		s.emit(Message{Type: "error", Error: errMsg})
		s.emit(Message{Type: "turn_end", IsError: true, Errors: []string{errMsg}})
		return true
	}

	results := make(chan botCLIResult, 8)
	s.stdinMu.Lock()
	s.stdin = stdin
	s.stdinMu.Unlock()
	s.mu.Lock()
	s.cmd = cmd
	s.botTurnCancel = cancel
	s.mu.Unlock()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		s.readBotStdout(stdout, results, cmd)
	}()

	defer func() {
		cancel()
		s.stdinMu.Lock()
		if s.stdin == stdin {
			s.stdin = nil
		}
		s.stdinMu.Unlock()
		_ = stdin.Close()
		s.mu.Lock()
		if s.cmd == cmd {
			s.cmd = nil
		}
		s.botTurnCancel = nil
		s.mu.Unlock()
		<-readDone
	}()

	if err := s.writeStreamUserMessage(turn.text, turn.images); err != nil {
		s.emit(Message{Type: "error", Error: err.Error()})
		s.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
		return !s.isClosed()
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
				if turnCtx.Err() != nil && !s.isClosed() {
					s.emit(Message{Type: "turn_end", Subtype: "interrupted", IsError: false})
					return true
				}
				if s.isClosed() {
					s.emit(Message{Type: "closed"})
					return false
				}
				s.emit(Message{Type: "turn_end", IsError: true, Errors: []string{"bot process exited before returning a result"}})
				return true
			}
		case <-turnCtx.Done():
			if s.isClosed() {
				s.emit(Message{Type: "closed"})
				return false
			}
			s.emit(Message{Type: "turn_end", Subtype: "interrupted", IsError: false})
			return true
		}
		if res.isError {
			if len(res.raw) > 0 {
				s.emit(Message{Type: "event", Event: res.raw})
			}
			s.emit(Message{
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
			if err := s.writeStreamUserMessage(botFormatRetryPrompt, nil); err != nil {
				s.emit(Message{Type: "error", Error: err.Error()})
				s.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
				return !s.isClosed()
			}
			continue
		}
		if !parsed || len(env.Calls) == 0 || round > MaxBotToolRounds {
			reply := strings.TrimSpace(StripDSML(env.Reply))
			if reply != "" || len(env.Images) > 0 {
				s.emit(Message{
					Type:  "event",
					Event: SynthesizeAssistantEvent(reply, res.model, env.Images),
				})
			}
			s.emit(Message{Type: "turn_end", Subtype: "success"})
			return true
		}

		// If the bot included a short acknowledgement before calling tools,
		// surface it immediately so the user sees progress.
		if pre := strings.TrimSpace(env.Reply); pre != "" {
			s.emit(Message{
				Type:  "event",
				Event: SynthesizeAssistantEvent(pre, res.model, nil),
			})
		}

		results := make([]BotToolCallResult, 0, len(env.Calls))
		for _, call := range env.Calls {
			toolRes, alive := s.invokeBotTool(turnCtx, call)
			if !alive {
				s.emit(Message{Type: "turn_end", Subtype: "interrupted", IsError: false})
				return true
			}
			results = append(results, toolRes)
		}

		nextText := FormatBotToolResults(results, round == MaxBotToolRounds)
		if err := s.writeStreamUserMessage(nextText, nil); err != nil {
			s.emit(Message{Type: "error", Error: err.Error()})
			s.emit(Message{Type: "turn_end", IsError: true, Errors: []string{err.Error()}})
			return !s.isClosed()
		}
	}
	s.emit(Message{Type: "turn_end", Subtype: "success"})
	return true
}

func (s *ClaudeModel) invokeBotTool(ctx context.Context, call BotToolCall) (BotToolCallResult, bool) {
	ch := make(chan BotToolCallResult, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return BotToolCallResult{Tool: call.Tool, OK: false, Error: "session closed"}, false
	}
	s.botNextReqID++
	reqID := s.botNextReqID
	s.botPending[reqID] = ch
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.botPending, reqID)
		s.mu.Unlock()
	}()

	s.emit(Message{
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

// BotResult delivers the host's result for a pending bot_request frame.
func (s *ClaudeModel) BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	ch := s.botPending[requestID]
	s.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case ch <- BotToolCallResult{OK: ok, Payload: payload, Error: errText}:
	default:
	}
	return nil
}

func (s *ClaudeModel) emit(m Message) {
	defer func() { _ = recover() }()
	s.events <- m
}

// Turn queues one user message for the ClaudeModel CLI process.
func (s *ClaudeModel) Turn(ctx context.Context, text string, images ...Image) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.firstUserText == "" && strings.TrimSpace(text) != "" {
		s.firstUserText = strings.TrimSpace(text)
	}
	botMode := s.opts.BotChat
	s.mu.Unlock()

	if botMode {
		select {
		case s.botTurns <- botQueuedTurn{text: text, images: append([]Image(nil), images...)}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.writeStreamUserMessage(text, images)
}

// writeStreamUserMessage encodes one user turn in Claude CLI's stream-json
// input format and writes a single newline-delimited JSON line to stdin.
func (s *ClaudeModel) writeStreamUserMessage(text string, images []Image) error {
	var content any
	if len(images) == 0 {
		content = text
	} else {
		blocks := make([]map[string]any, 0, len(images)+1)
		if text != "" {
			blocks = append(blocks, map[string]any{
				"type": "text",
				"text": text,
			})
		}
		for _, img := range images {
			blocks = append(blocks, map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": img.MediaType,
					"data":       base64.StdEncoding.EncodeToString(img.Data),
				},
			})
		}
		content = blocks
	}
	frame := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	return s.writeStreamFrame(raw)
}

func (s *ClaudeModel) writeStreamFrame(raw []byte) error {
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed || s.stdin == nil {
		return ErrClosed
	}
	_, err := s.stdin.Write(append(raw, '\n'))
	return err
}

// SetModel is a no-op stub kept only for engineSession compatibility; live
// model switches restart the idle ClaudeModel with --resume instead.
func (s *ClaudeModel) SetModel(_ string, _ int) error {
	return nil
}

// Interrupt sends SIGINT to the running Claude CLI process to cancel the
// current turn, and cancels any waiting bot tool loop.
func (s *ClaudeModel) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	closed := s.closed
	cancel := s.botTurnCancel
	cmd := s.cmd
	s.mu.Unlock()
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

// SessionID returns the Claude CLI session id reported by system/init.
func (s *ClaudeModel) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// Events returns the Message stream. It closes when the session ends.
func (s *ClaudeModel) Events() <-chan Message { return s.events }

// Close terminates the ClaudeModel process and releases its resources.
func (s *ClaudeModel) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		cancel := s.botTurnCancel
		botTurns := s.botTurns
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if botTurns != nil {
			close(botTurns)
		}
		s.stdinMu.Lock()
		if s.stdin != nil {
			_ = s.stdin.Close()
		}
		s.stdinMu.Unlock()
		go func() {
			select {
			case <-s.doneCh:
			case <-time.After(3 * time.Second):
				s.mu.Lock()
				cmd := s.cmd
				s.mu.Unlock()
				if cmd != nil && cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			}
		}()
	})
	return nil
}

// maybeGenerateTitle spawns a lightweight one-shot `claude -p` call after the
// first successful chat turn when AutoTitle is enabled.
func (s *ClaudeModel) maybeGenerateTitle(sessionID, firstReply string) {
	if !s.opts.AutoTitle || s.opts.BotChat {
		return
	}
	s.mu.Lock()
	if s.titleGenerated || s.closed {
		s.mu.Unlock()
		return
	}
	prompt := s.firstUserText
	if len(prompt) < 10 && strings.TrimSpace(firstReply) != "" {
		prompt = strings.TrimSpace(prompt + "\n" + firstReply)
	}
	if len([]rune(prompt)) < 4 {
		s.mu.Unlock()
		return
	}
	s.titleGenerated = true
	bin := s.claudeBin
	s.mu.Unlock()

	if len(prompt) > 2000 {
		prompt = prompt[:2000]
	}

	go func() {
		title := generateTitleOneShot(bin, prompt)
		if title == "" {
			return
		}
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return
		}
		s.emit(Message{
			Type:      "title",
			Title:     title,
			SessionID: sessionID,
			Source:    "generated",
		})
	}()
}

const autoTitleSystemPrompt = "Generate a concise chat title (at most 12 words or 24 Chinese characters) summarizing the user's request. Return ONLY the plain title text, with no quotes, no markdown, no prefix, and no trailing punctuation."

func generateTitleOneShot(claudeBin, description string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "jijm-title-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmpDir)

	args := []string{
		"-p",
		"--output-format", "json",
		"--no-session-persistence",
		"--tools", "",
		"--strict-mcp-config",
		"--setting-sources", "",
		"--disable-slash-commands",
		"--permission-mode", "dontAsk",
		"--permission-prompts", "none",
		"--system-prompt", autoTitleSystemPrompt,
	}
	settings, _ := settingsEnvForCLI()
	if fast := strings.TrimSpace(settings["ANTHROPIC_SMALL_FAST_MODEL"]); fast != "" {
		args = append(args, "--model", fast)
	}
	cmd := exec.CommandContext(ctx, claudeBin, args...)
	cmd.Dir = tmpDir
	cmd.Env = stripEffortEnv(withSettingsEnv(cleanEnv(os.Environ()), settings))
	cmd.Stdin = strings.NewReader(description)
	cmd.Stderr = io.Discard

	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	var resp struct {
		Result  string `json:"result"`
		IsError bool   `json:"is_error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &resp); err != nil || resp.IsError {
		return ""
	}
	title := strings.TrimSpace(resp.Result)
	if nl := strings.IndexAny(title, "\r\n"); nl >= 0 {
		title = strings.TrimSpace(title[:nl])
	}
	title = strings.Trim(title, "\"'“”‘’` ")
	return title
}
