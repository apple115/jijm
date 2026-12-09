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
	"sync/atomic"
	"time"

	moegojson "github.com/MoeForge/moego/json"

	"jijm/internal/fsutil"
	"jijm/internal/model"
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
	Type        string           `json:"type"` // ready / commands / models / model / bot_request / title / event / engine_event / turn_end / error / closed
	PID         int              `json:"pid,omitempty"`
	SessionID   string           `json:"session_id,omitempty"`
	Event       json.RawMessage  `json:"event,omitempty"`
	EngineEvent *model.ChatEvent `json:"engine_event,omitempty"`
	Subtype     string           `json:"subtype,omitempty"`
	Errors      []string         `json:"errors,omitempty"`
	IsError     bool             `json:"is_error,omitempty"`
	Error       string           `json:"error,omitempty"`
	Title       string           `json:"title,omitempty"`
	Source      string           `json:"source,omitempty"`
	Queued      *int             `json:"count,omitempty"`
	Commands    []SlashCommand   `json:"commands,omitempty"`
	Models      []ModelInfo      `json:"models,omitempty"`
	Model       string           `json:"model,omitempty"`
	Scope       string           `json:"scope,omitempty"`
	RequestID   int              `json:"request_id,omitempty"`
	Selected    *string          `json:"selected,omitempty"`
	Known       bool             `json:"known,omitempty"`
	Effective   *string          `json:"effective,omitempty"`
	Mode        string           `json:"mode,omitempty"`
	Op          string           `json:"op,omitempty"`
	Args        json.RawMessage  `json:"args,omitempty"`
	Payload     json.RawMessage  `json:"payload,omitempty"`
	OK          bool             `json:"ok,omitempty"`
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
	// BotContextProvider, when set in BotChat mode, is called right before each
	// turn spawns its isolated claude -p process so the bot receives fresh
	// dynamic context (latest project scene, memory core, recent conversation)
	// instead of a stale snapshot frozen at StartBot time. Returning empty keeps
	// the initial SystemPrompt.
	BotContextProvider func() string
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
// --output-format stream-json` process for chat mode.
type ClaudeModel struct {
	opts      Options
	claudeBin string
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	events    chan Message
	doneCh    chan struct{}

	stdinMu sync.Mutex

	mu             sync.Mutex
	closed         bool
	sessionID      string
	currentModel   string
	firstUserText  string
	titleGenerated bool
	titleInFlight  bool
	closeOnce      sync.Once
	interruptSeq   atomic.Uint64
	initSeq        atomic.Uint64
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

// Start spawns one long-lived local claude CLI process (ClaudeModel) for chat mode.
func Start(ctx context.Context, opts Options) (*ClaudeModel, error) {
	bin, err := FindClaude(opts.ClaudePath)
	if err != nil {
		return nil, err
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

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	pendingContext := make(map[string]struct{})
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] != '{' {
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
		if err := moegojson.UnmarshalNoCopy(line, &env); err != nil {
			continue
		}
		raw := json.RawMessage(bytes.Clone(line))

		if env.SessionID != "" {
			env.SessionID = strings.Clone(env.SessionID)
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
					s.noteModel(strings.Clone(env.Model))
				}
			}
			s.emit(Message{Type: "event", Event: raw})

		case "assistant":
			if env.Message != nil && env.Message.Model != "" && env.Message.Model != "<synthetic>" {
				s.noteModel(strings.Clone(env.Message.Model))
			}
			s.emit(Message{Type: "event", Event: raw})

		case "control_response":
			id, usage := DecodeContextUsage(raw)
			if _, ok := pendingContext[id]; ok {
				delete(pendingContext, id)
				if usage != nil && usage.MaxTokens > 0 {
					s.emit(Message{Type: "context_snapshot", Event: raw})
				}
			} else if strings.HasPrefix(id, initControlRequestPrefix) {
				_, subtype, cmds, errMsg := decodeInitControlResponse(raw)
				if subtype == "success" {
					s.emit(Message{Type: "commands", Commands: cmds})
				} else {
					s.emit(Message{Type: "error", Scope: "commands", Error: errMsg})
				}
			} else if !strings.HasPrefix(id, "jijm-interrupt-") {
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
			for i, message := range env.Errors {
				env.Errors[i] = strings.Clone(message)
			}
			s.emit(Message{
				Type:      "turn_end",
				SessionID: env.SessionID,
				Subtype:   strings.Clone(env.Subtype),
				IsError:   isErr,
				Errors:    env.Errors,
			})
			if !isErr && s.opts.AutoTitle {
				s.maybeGenerateTitle(env.SessionID, strings.Clone(env.Result))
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

var unsupportedStreamSlashCommands = map[string]bool{
	"agents":         true,
	"clear":          true,
	"doctor":         true,
	"exit":           true,
	"fast":           true,
	"focus":          true,
	"insights":       true,
	"login":          true,
	"logout":         true,
	"quit":           true,
	"resume":         true,
	"statusline":     true,
	"terminal-setup": true,
	"theme":          true,
	"vim":            true,
}

// IsUnsupportedStreamSlashCommand reports whether a built-in Claude CLI slash
// command has no output or is terminal-TUI-only in stream-json mode.
func IsUnsupportedStreamSlashCommand(name string) bool {
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "/"))
	return unsupportedStreamSlashCommands[key]
}

const initControlRequestPrefix = "jijm-init-"

type initControlResponse struct {
	RequestID string `json:"request_id"`
	Subtype   string `json:"subtype"`
	Error     string `json:"error"`
	Response  struct {
		Commands json.RawMessage `json:"commands"`
	} `json:"response"`
}

func decodeInitControlResponse(raw json.RawMessage) (id, subtype string, cmds []SlashCommand, errMsg string) {
	var frame struct {
		Response initControlResponse `json:"response"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return "", "", nil, "命令加载失败"
	}
	id = frame.Response.RequestID
	subtype = frame.Response.Subtype
	errMsg = strings.TrimSpace(frame.Response.Error)
	if subtype == "success" {
		cmds = parseInitSlashCommands(frame.Response.Response.Commands)
		if cmds == nil {
			cmds = []SlashCommand{}
		}
	} else if errMsg == "" {
		errMsg = "命令加载失败"
	}
	return id, subtype, cmds, errMsg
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
			if name == "" || IsUnsupportedStreamSlashCommand(name) {
				continue
			}
			out = append(out, SlashCommand{Name: name})
		}
		return out
	}
	type wireSlashCommand struct {
		Name              string   `json:"name"`
		Description       string   `json:"description"`
		ArgumentHint      string   `json:"argument_hint"`
		CamelArgumentHint string   `json:"argumentHint"`
		Aliases           []string `json:"aliases"`
		Builtin           bool     `json:"builtin"`
	}
	var objs []wireSlashCommand
	if err := json.Unmarshal(trimmed, &objs); err == nil {
		out := make([]SlashCommand, 0, len(objs))
		for _, cmd := range objs {
			if strings.TrimSpace(cmd.Name) == "" || IsUnsupportedStreamSlashCommand(cmd.Name) {
				continue
			}
			hint := cmd.ArgumentHint
			if hint == "" {
				hint = cmd.CamelArgumentHint
			}
			out = append(out, SlashCommand{
				Name:         cmd.Name,
				Description:  cmd.Description,
				ArgumentHint: hint,
				Aliases:      cmd.Aliases,
				Builtin:      cmd.Builtin,
			})
		}
		return out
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
	s.mu.Unlock()

	raw, err := encodeStreamUserMessage(text, images)
	if err != nil {
		return err
	}
	return s.writeStreamFrame(raw)
}

// encodeStreamUserMessage encodes one user turn in Claude CLI's stream-json
// input format as a single JSON line.
func encodeStreamUserMessage(text string, images []Image) ([]byte, error) {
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
	return json.Marshal(frame)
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

// RefreshCapabilities queries the running Claude CLI process for its slash
// commands via the stream-json initialize control request.
func (s *ClaudeModel) RefreshCapabilities() error {
	id := fmt.Sprintf("%s%d", initControlRequestPrefix, s.initSeq.Add(1))
	frame, err := json.Marshal(map[string]any{
		"type":       "control_request",
		"request_id": id,
		"request":    map[string]string{"subtype": "initialize"},
	})
	if err != nil {
		return err
	}
	return s.writeStreamFrame(frame)
}

// Interrupt sends a stream-json control_request with subtype "interrupt" to
// cancel the current turn without terminating the Claude CLI process.
func (s *ClaudeModel) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := fmt.Sprintf("jijm-interrupt-%d", s.interruptSeq.Add(1))
	frame, err := json.Marshal(map[string]any{
		"type":       "control_request",
		"request_id": id,
		"request":    map[string]string{"subtype": "interrupt"},
	})
	if err != nil {
		return err
	}
	return s.writeStreamFrame(frame)
}

func (s *ClaudeModel) RespondControl(requestID string, response any) error {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return errors.New("claude: empty control request id")
	}
	frame, err := json.Marshal(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response":   response,
		},
	})
	if err != nil {
		return err
	}
	return s.writeStreamFrame(frame)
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
		s.mu.Unlock()
		s.stdinMu.Lock()
		if s.stdin != nil {
			_ = s.stdin.Close()
		}
		s.stdinMu.Unlock()
		go func() {
			select {
			case <-s.doneCh:
			case <-time.After(3 * time.Second):
				if s.cmd != nil && s.cmd.Process != nil {
					_ = s.cmd.Process.Kill()
				}
			}
		}()
	})
	return nil
}

// maybeGenerateTitle spawns a lightweight one-shot `claude -p` call after the
// first successful chat turn when AutoTitle is enabled.
func (s *ClaudeModel) maybeGenerateTitle(sessionID, firstReply string) {
	if !s.opts.AutoTitle {
		return
	}
	s.mu.Lock()
	if s.titleGenerated || s.titleInFlight || s.closed {
		s.mu.Unlock()
		return
	}
	prompt, ok := BuildTitlePrompt(s.firstUserText, firstReply)
	if !ok {
		s.mu.Unlock()
		return
	}
	s.titleInFlight = true
	bin := s.claudeBin
	chatID := s.opts.ChatID
	stderr := s.opts.Stderr
	s.mu.Unlock()

	go func() {
		title := GenerateTitleOneShot(bin, prompt, chatID, stderr)
		s.mu.Lock()
		s.titleInFlight = false
		if title != "" {
			s.titleGenerated = true
		}
		closed := s.closed
		s.mu.Unlock()
		if title == "" || closed {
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

// BuildTitlePrompt builds a rune-safe prompt for one-shot title generation.
func BuildTitlePrompt(firstUserText, firstReply string) (string, bool) {
	prompt := strings.TrimSpace(firstUserText)
	if len([]rune(prompt)) < 10 && strings.TrimSpace(firstReply) != "" {
		prompt = strings.TrimSpace(prompt + "\n" + firstReply)
	}
	if len([]rune(prompt)) < 4 {
		return "", false
	}
	if runes := []rune(prompt); len(runes) > 2000 {
		prompt = string(runes[:2000])
	}
	return prompt, true
}

// GenerateTitleOneShot runs a lightweight `claude -p` call to summarize description into a title.
func GenerateTitleOneShot(claudeBin, description, chatID string, logOut io.Writer) string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "jijm-title-")
	if err != nil {
		logTitleFailure(logOut, chatID, err.Error())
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
		"--effort", "low",
		"--system-prompt", autoTitleSystemPrompt,
	}
	settings, _ := settingsEnvForCLI()
	if fast := strings.TrimSpace(settings["ANTHROPIC_SMALL_FAST_MODEL"]); fast != "" {
		args = append(args, "--model", fast)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, claudeBin, args...)
	cmd.Dir = tmpDir
	cmd.Env = stripEffortEnv(withSettingsEnv(cleanEnv(os.Environ()), settings))
	cmd.Stdin = strings.NewReader("Summarize the following user request into a concise chat title:\n\n" + description)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()
	var resp struct {
		Result  string `json:"result"`
		IsError bool   `json:"is_error"`
	}
	unmarshalErr := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &resp)
	if err != nil || unmarshalErr != nil || resp.IsError {
		detail := strings.TrimSpace(resp.Result)
		if detail == "" {
			detail = strings.TrimSpace(stderr.String())
		}
		if detail == "" && err != nil {
			detail = err.Error()
		}
		if detail == "" && unmarshalErr != nil {
			detail = unmarshalErr.Error()
		}
		logTitleFailure(logOut, chatID, detail)
		return ""
	}
	return cleanGeneratedTitle(resp.Result)
}

func cleanGeneratedTitle(raw string) string {
	title := strings.TrimSpace(raw)
	if nl := strings.IndexAny(title, "\r\n"); nl >= 0 {
		title = strings.TrimSpace(title[:nl])
	}
	title = strings.TrimLeft(title, "# ")
	title = strings.Trim(title, "\"'“”‘’`* ")
	return strings.TrimSpace(title)
}

func logTitleFailure(w io.Writer, chatID, detail string) {
	if w == nil || detail == "" {
		return
	}
	if chatID != "" {
		fmt.Fprintf(w, "claude: auto-title failed (chat=%s): %s\n", chatID, detail)
		return
	}
	fmt.Fprintf(w, "claude: auto-title failed: %s\n", detail)
}
