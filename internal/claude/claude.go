// Package claude owns the Claude Agent SDK sidecar process.
//
// The Go side speaks a minimal line-delimited JSON protocol with a Node
// sidecar (sidecar/main.mjs) that wraps the official
// @anthropic-ai/claude-agent-sdk. The sidecar forwards every SDK message
// verbatim; mapping those messages to UI items happens in package app
// (docs/architecture.md 4.3).
package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrUnavailable says the sidecar cannot start: no Node, no script, or no
// SDK dependency installed.
var ErrUnavailable = errors.New("claude sidecar unavailable")

// ErrClosed is returned by commands sent after Close.
var ErrClosed = errors.New("claude session closed")

// SlashCommand describes one command available in the SDK session.
type SlashCommand struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ArgumentHint string   `json:"argument_hint"`
	Aliases      []string `json:"aliases,omitempty"`
	Builtin      bool     `json:"builtin,omitempty"`
}

// ModelInfo describes one model choice reported by the SDK.
type ModelInfo struct {
	Value         string `json:"value"`
	DisplayName   string `json:"display_name"`
	Description   string `json:"description"`
	ResolvedModel string `json:"resolved_model,omitempty"`
}

// Message is one frame from the sidecar. Commands and Models frames replace
// the previous capability lists, including when their lists are empty.
type Message struct {
	Type      string          `json:"type"` // ready / queued / commands / models / model / permission_mode / permission_request / question_request / permission_expired / browser_open / browser_request / browser_result / computer_request / computer_result / event / turn_end / error / closed
	PID       int             `json:"pid,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Event     json.RawMessage `json:"event,omitempty"`
	Subtype   string          `json:"subtype,omitempty"`
	// Errors is the SDK's error list from a turn_end frame, so a failed
	// turn still has text when the result event was empty.
	Errors  []string `json:"errors,omitempty"`
	IsError bool     `json:"is_error,omitempty"`
	Error   string   `json:"error,omitempty"`
	// Queued is the sidecar input queue depth from a "queued" frame. It is
	// nil on every other frame, so a depth of zero is distinguishable.
	Queued   *int           `json:"count,omitempty"`
	Commands []SlashCommand `json:"commands,omitempty"`
	Models   []ModelInfo    `json:"models,omitempty"`
	Model    string         `json:"model,omitempty"`
	// Scope identifies a failed capability lookup or set_model request;
	// an empty scope retains the existing session/turn error semantics.
	Scope     string            `json:"scope,omitempty"`
	RequestID int               `json:"request_id,omitempty"`
	Selected  *string           `json:"selected,omitempty"`
	Known     bool              `json:"known,omitempty"`
	Effective *string           `json:"effective,omitempty"`
	Servers   []MCPServerStatus `json:"servers,omitempty"`
	// Mode is the acknowledged permission mode from a permission_mode frame.
	Mode string `json:"mode,omitempty"`
	// A permission_request carries the tool the SDK wants to run, its input,
	// and the SDK's own prompt/reason. A permission_expired carries the id of
	// a request the person can no longer answer.
	ToolName       string          `json:"tool_name,omitempty"`
	Input          json.RawMessage `json:"input,omitempty"`
	Prompt         string          `json:"prompt,omitempty"`
	DecisionReason string          `json:"decision_reason,omitempty"`
	BlockedPath    string          `json:"blocked_path,omitempty"`
	// Questions is the parsed AskUserQuestion input on a question_request.
	// The person's answers go back through AnswerQuestion.
	Questions []Question `json:"questions,omitempty"`
	// URL is the page the built-in browser tool asked to open in the
	// Browser tab.
	URL string `json:"url,omitempty"`
	// A computer_request or browser_request carries one call to a built-in
	// MCP server: the operation, its JSON arguments, and the request id the
	// answer must echo. A computer_result or browser_result carries the Go
	// side's answer.
	Op      string          `json:"op,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	OK      bool            `json:"ok,omitempty"`
}

// Question is one AskUserQuestion question forwarded by the sidecar. The
// tool's own input carries these fields; answers are filled by the host.
type Question struct {
	Header      string           `json:"header"`
	Question    string           `json:"question"`
	MultiSelect bool             `json:"multiSelect"`
	Options     []QuestionOption `json:"options"`
}

// QuestionOption is one choice in a Question.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Image is one image attached to a user turn. Data is the file's bytes;
// encoding/json writes them as base64, which is what the Messages API's
// image block wants in source.data.
type Image struct {
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

type command struct {
	Type         string `json:"type"`
	Cwd          string `json:"cwd,omitempty"`
	Resume       string `json:"resume,omitempty"`
	SystemPrompt string `json:"system_prompt,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`
	// InheritedEffort is the configured environment effort for a chat with no
	// per-chat override. It travels here instead of the environment because
	// the SDK ranks CLAUDE_CODE_EFFORT_LEVEL above the session flag, which
	// would freeze every later effort change.
	InheritedEffort string `json:"inherited_effort,omitempty"`
	PermissionMode  string `json:"permission_mode,omitempty"`
	// Mode is the set_permission_mode argument. PermissionMode is the startup
	// value; keeping them separate stops a runtime change from starting a new
	// conversation with the old mode.
	Mode     string `json:"mode,omitempty"`
	Behavior string `json:"behavior,omitempty"`
	// Answers answers one question_request, keyed by question text. Each
	// value is one option label, a comma-separated multi-select list, or
	// the person's free text.
	Answers       map[string]string          `json:"answers,omitempty"`
	RequestID     int                        `json:"request_id,omitempty"`
	Text          string                     `json:"text,omitempty"`
	Images        []Image                    `json:"images,omitempty"`
	MCPServers    map[string]MCPServerConfig `json:"mcp_servers,omitempty"`
	ManagedSkills []ManagedSkill             `json:"managed_skills,omitempty"`
	Server        string                     `json:"server,omitempty"`
	// OK, Payload and Error answer one computer_request or browser_request.
	// OK is a pointer so a false answer is still written; every other
	// command omits it.
	OK      *bool           `json:"ok,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// Options configures a session.
type Options struct {
	// Cwd is the orchestrator's working directory and the default project
	// for workers it starts.
	Cwd string
	// Resume continues a previous SDK session id.
	Resume string
	// SystemPrompt is appended to the claude_code preset.
	SystemPrompt string
	// Model overrides the CLI's configured model when set.
	Model string
	// Effort is a per-chat override; empty inherits the runtime configuration.
	Effort string
	// PermissionMode is a per-chat startup mode (dontAsk, default, acceptEdits,
	// plan or auto). Empty means dontAsk.
	PermissionMode string
	// Managed capabilities are explicit jijm project configuration, never Claude settings.
	MCPServers    map[string]MCPServerConfig
	ManagedSkills []ManagedSkill
	// NodePath is the Node executable from settings; empty means autodetect
	// (JIJM_NODE, PATH and the usual install directories, see FindNode).
	NodePath string
	// SidecarPath is sidecar/main.mjs from settings; empty means autodetect
	// (JIJM_SIDECAR, the app bundle and the development tree, see
	// FindSidecar).
	SidecarPath string
	// HCPath is the hc executable the shell resolved. Its directory is put
	// first on the sidecar's PATH so the agent's `hc ...` works even when
	// jijm was started by Finder with a minimal PATH.
	HCPath string
	// Stderr receives the sidecar's logs; nil means os.Stderr.
	Stderr io.Writer
}

// Session is one long-lived Claude Agent SDK query.
type Session struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	events chan Message
	doneCh chan struct{}

	mu        sync.Mutex
	closed    bool
	sessionID string
	closeOnce sync.Once
}

// Lookup seams. Tests replace them to describe a machine without touching
// the real filesystem, PATH or HOME.
var (
	fileExists = func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	lookupPath     = exec.LookPath
	userHomeDir    = os.UserHomeDir
	executablePath = os.Executable
	workingDir     = os.Getwd
)

// Find locates sidecar/main.mjs with no configured path. It is FindSidecar
// without settings, kept for callers that only probe the development tree.
func Find() (string, error) {
	return FindSidecar("")
}

// FindSidecar locates sidecar/main.mjs. JIJM_SIDECAR wins, then the path
// saved in settings, then the app bundle layout derived from
// os.Executable(), then the development tree (the working directory and its
// parents). The error lists every location it searched, so a launch from
// Finder, where cwd is "/" and PATH is minimal, says what to fix.
func FindSidecar(configured string) (string, error) {
	if p := strings.TrimSpace(os.Getenv("JIJM_SIDECAR")); p != "" {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("%w: JIJM_SIDECAR=%s 不存在；请在设置里指定 sidecar 路径（%s）",
			ErrUnavailable, p, sidecarSearched())
	}
	if p := strings.TrimSpace(configured); p != "" {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("%w: 设置里的 sidecar 路径 %s 不存在；请在设置里指定 sidecar 路径（%s）",
			ErrUnavailable, p, sidecarSearched())
	}
	for _, p := range sidecarCandidates() {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("%w: 未找到 sidecar/main.mjs（%s）；请在设置里指定 sidecar 路径，或设置 JIJM_SIDECAR",
		ErrUnavailable, sidecarSearched())
}

// sidecarSearched names every location FindSidecar tries, for error
// messages.
func sidecarSearched() string {
	return "已搜索：JIJM_SIDECAR、设置中的 sidecar 路径、" + strings.Join(sidecarCandidates(), "、")
}

// sidecarCandidates is the packaged layout first, then the development
// tree. A macOS .app keeps resources in Contents/Resources, next to
// Contents/MacOS; elsewhere mygo puts them beside the executable.
func sidecarCandidates() []string {
	var out []string
	if exe, err := executablePath(); err == nil {
		dir := filepath.Dir(exe)
		out = append(out,
			filepath.Join(dir, "..", "Resources", "sidecar", "main.mjs"),
			filepath.Join(dir, "Resources", "sidecar", "main.mjs"),
			filepath.Join(dir, "sidecar", "main.mjs"),
		)
	}
	if wd, err := workingDir(); err == nil {
		out = append(out, walkUp(wd, "sidecar/main.mjs")...)
	}
	return out
}

// FindNode resolves the Node executable. JIJM_NODE wins, then the path saved
// in settings, then PATH, then the directories a Finder-launched app does
// not inherit (/opt/homebrew/bin and friends), then nvm and fnm versions
// newest first. An explicit path that does not exist is an error rather than
// a silent fallback; the not-found error lists every location searched and
// how to set one in settings.
func FindNode(configured string) (string, error) {
	if p := strings.TrimSpace(os.Getenv("JIJM_NODE")); p != "" {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("%w: JIJM_NODE=%s 不存在；请在设置里指定 Node 路径（%s）",
			ErrUnavailable, p, nodeSearched())
	}
	if p := strings.TrimSpace(configured); p != "" {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("%w: 设置里的 Node 路径 %s 不存在；请在设置里指定 Node 路径（%s）",
			ErrUnavailable, p, nodeSearched())
	}
	if p, err := lookupPath("node"); err == nil && p != "" {
		return p, nil
	}
	for _, p := range nodeCandidates() {
		if fileExists(p) {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("%w: 未找到 node（%s）；请在设置里指定 Node 路径，或设置 JIJM_NODE",
		ErrUnavailable, nodeSearched())
}

// nodeSearched names every location FindNode tries, for error messages.
func nodeSearched() string {
	return "已搜索：JIJM_NODE、设置中的 Node 路径、PATH、" + strings.Join(nodeCandidates(), "、")
}

// nodeCandidates is the fixed install directories, then the Node versions
// installed by nvm and fnm, newest first.
func nodeCandidates() []string {
	var out []string
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
		out = append(out, filepath.Join(dir, "node"))
	}
	home, _ := userHomeDir()
	if home != "" {
		out = append(out,
			filepath.Join(home, ".local", "bin", "node"),
			filepath.Join(home, "bin", "node"),
		)
	}
	out = append(out, "/usr/bin/node")
	if home != "" {
		out = append(out, versionManagerNodes(home)...)
	}
	return out
}

// versionManagerNodes lists node under the usual nvm and fnm layouts,
// newest version first so the most recently installed runtime wins.
func versionManagerNodes(home string) []string {
	var out []string
	for _, pattern := range []string{
		filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "node"),
		filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin", "node"),
	} {
		matches, _ := filepath.Glob(pattern)
		if len(matches) == 0 {
			// Keep the pattern in the list so the not-found error says
			// where nvm and fnm would live.
			out = append(out, pattern)
			continue
		}
		sort.SliceStable(matches, func(i, j int) bool {
			return versionGreater(versionInPath(matches[i]), versionInPath(matches[j]))
		})
		out = append(out, matches...)
	}
	return out
}

// versionInPath finds the "v1.2.3" segment of an nvm/fnm path.
func versionInPath(p string) string {
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if len(seg) > 1 && seg[0] == 'v' && seg[1] >= '0' && seg[1] <= '9' {
			return seg
		}
	}
	return ""
}

// versionGreater compares dotted version strings numerically, so v20 beats
// v9.
func versionGreater(a, b string) bool {
	as := strings.Split(strings.TrimPrefix(a, "v"), ".")
	bs := strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		ai, aerr := strconv.Atoi(as[i])
		bi, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if ai != bi {
				return ai > bi
			}
		default:
			if as[i] != bs[i] {
				return as[i] > bs[i]
			}
		}
	}
	return len(as) > len(bs)
}

// walkUp looks for rel in dir and its parents, so a dev build finds the
// sidecar when started from a subdirectory.
func walkUp(dir, rel string) []string {
	var out []string
	for i := 0; i < 4; i++ {
		out = append(out, filepath.Join(dir, rel))
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return out
}

// Start spawns the sidecar and sends start. The session stays alive until
// Close or until the SDK process ends; Events closes when it does.
func Start(ctx context.Context, opts Options) (*Session, error) {
	sidecar, err := FindSidecar(opts.SidecarPath)
	if err != nil {
		return nil, err
	}
	node, err := FindNode(opts.NodePath)
	if err != nil {
		return nil, err
	}
	// The SDK is a Node package beside the script; a missing node_modules
	// gives a clear "npm install" error from Node itself.

	cmd := exec.CommandContext(ctx, node, sidecar)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	settings, inheritedEffort := settingsEnvForSidecar()
	cmd.Env = withHCPath(
		withForcedPersistence(withSettingsEnv(cleanEnv(os.Environ()), settings)),
		opts.HCPath,
	)
	cmd.Stderr = opts.Stderr
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: 启动 sidecar 失败（node=%s，sidecar=%s）：%v；请在设置里指定 Node/sidecar 路径",
			ErrUnavailable, node, sidecar, err)
	}

	s := &Session{
		cmd:    cmd,
		stdin:  stdin,
		events: make(chan Message, 256),
		doneCh: make(chan struct{}),
	}
	go s.read(stdout)

	if err := s.write(command{
		Type:            "start",
		Cwd:             opts.Cwd,
		Resume:          opts.Resume,
		SystemPrompt:    opts.SystemPrompt,
		Model:           opts.Model,
		Effort:          opts.Effort,
		InheritedEffort: inheritedEffort,
		PermissionMode:  opts.PermissionMode,
		MCPServers:      opts.MCPServers,
		ManagedSkills:   opts.ManagedSkills,
	}); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// cleanEnv drops hc's terminal variables so a GUI launched from an hc
// terminal does not make the sidecar believe it is a worker
// (docs/architecture.md 4.4). It also drops CLAUDE_CODE_CHILD_SESSION: an
// inherited value tells Claude it is a nested run and turns transcript
// saving off, which leaves a resume with no history.
func cleanEnv(env []string) []string {
	out := env[:0]
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "HC_") || key == "CLAUDE_CODE_CHILD_SESSION" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// withHCPath puts the resolved hc executable's directory first on PATH, so
// the sidecar's `hc` is the same binary the shell talks to. It does nothing
// without an absolute executable path or when that directory is already
// first.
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

// forcedPersistenceEnv keeps the orchestrator's transcript persistable for
// the next resume. A value the user settings already set wins.
const forcedPersistenceEnv = "CLAUDE_CODE_FORCE_SESSION_PERSISTENCE"

func withForcedPersistence(env []string) []string {
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if key == forcedPersistenceEnv {
			return env
		}
	}
	return append(env, forcedPersistenceEnv+"=1")
}

// settingsEnv reads the env block of Claude Code's user settings. Auth is
// configured there rather than in the keychain on proxy setups, and the
// sidecar's isolation mode (settingSources: ['project'] in main.mjs) keeps the
// spawned CLI from reading the user settings file itself, which would leave it
// "Not logged in".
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

// effortEnvKey is the settings env key whose value the Agent SDK ranks above
// the session's effort flag.
const effortEnvKey = "CLAUDE_CODE_EFFORT_LEVEL"

// validEffort reports whether level is one of the SDK's effort levels.
func validEffort(level string) bool {
	switch level {
	case "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// settingsEnvForSidecar returns the settings overlay without
// CLAUDE_CODE_EFFORT_LEVEL, plus that key's value when it is a valid effort.
// The SDK gives the environment variable precedence over the session flag, so
// passing it through would pin the effort: every set_effort would report the
// configured value. The value travels in the start command instead, where the
// sidecar applies it as an ordinary session effort. Other keys pass through.
func settingsEnvForSidecar() (map[string]string, string) {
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

// claudeConfigDir is ~/.claude unless CLAUDE_CONFIG_DIR relocates it.
func claudeConfigDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

// withSettingsEnv overlays Claude Code's configured env on the sidecar's
// environment. Configured values win, so the orchestrator uses the same auth
// and model routing as the CLI; keys the config does not mention pass
// through untouched.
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
	// Sorted so the child's environment does not depend on map order.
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

func (s *Session) read(r io.Reader) {
	defer close(s.events)
	defer close(s.doneCh)
	scanner := bufio.NewScanner(r)
	// One assistant message can carry a large tool result; the default
	// 64 KiB token limit is too small for a terminal read.
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var m Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			s.emit(Message{Type: "error", Error: "sidecar sent an invalid frame: " + err.Error()})
			continue
		}
		if m.Type == "" {
			continue
		}
		if m.Type == "ready" && m.SessionID != "" {
			s.mu.Lock()
			s.sessionID = m.SessionID
			s.mu.Unlock()
		}
		s.emit(m)
	}
	if err := scanner.Err(); err != nil {
		s.emit(Message{Type: "error", Error: err.Error()})
	}
	_ = s.cmd.Wait()
}

func (s *Session) emit(m Message) {
	defer func() { _ = recover() }() // a closed channel after shutdown
	s.events <- m
}

// Turn queues one user message for the orchestrator. Text may be empty
// when images are attached: the sidecar builds an image-only message.
func (s *Session) Turn(ctx context.Context, text string, images ...Image) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.write(command{Type: "turn", Text: text, Images: images})
}

// SetModel requests a model for subsequent turns. requestID correlates the
// asynchronous acknowledgement: success arrives as a model frame and failure
// as an error scoped to set_model, both carrying the same id.
func (s *Session) SetModel(model string, requestID int) error {
	return s.write(command{Type: "set_model", Model: model, RequestID: requestID})
}

// SetEffort requests a session-scoped setting. The correlated effort frame
// reports acknowledgement and, when available, the SDK's actual applied value.
func (s *Session) SetEffort(effort string, requestID int) error {
	return s.write(command{Type: "set_effort", Effort: effort, RequestID: requestID})
}

// SetPermissionMode changes the live session's permission mode without
// restarting it. Success is the correlated permission_mode frame; failure is
// an error scoped to set_permission_mode.
func (s *Session) SetPermissionMode(mode string, requestID int) error {
	return s.write(command{Type: "set_permission_mode", Mode: mode, RequestID: requestID})
}

// DecidePermission answers one pending permission_request. allow approves only
// that call; deny rejects it. Both are single-use and create no rule.
func (s *Session) DecidePermission(requestID int, allow bool) error {
	behavior := "deny"
	if allow {
		behavior = "allow"
	}
	return s.write(command{Type: "permission_decision", RequestID: requestID, Behavior: behavior})
}

// AnswerQuestion answers one AskUserQuestion request. The answers map is
// keyed by question text; the sidecar folds it into the tool's updatedInput.
// Like DecidePermission, the answer is single-use and correlated by id.
func (s *Session) AnswerQuestion(requestID int, answers map[string]string) error {
	return s.write(command{Type: "question_answer", RequestID: requestID, Answers: answers})
}

// ComputerResult answers one computer_request. ok reports whether the
// operation succeeded, payload is its JSON result and errText explains a
// failure. Like DecidePermission, the answer is single-use and correlated by
// the request id.
func (s *Session) ComputerResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	return s.write(command{Type: "computer_result", RequestID: requestID, OK: &ok, Payload: payload, Error: errText})
}

// BrowserResult answers one browser_request. ok reports whether the operation
// succeeded, payload is its JSON result and errText explains a failure. Like
// ComputerResult, the answer is single-use and correlated by the request id.
func (s *Session) BrowserResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	return s.write(command{Type: "browser_result", RequestID: requestID, OK: &ok, Payload: payload, Error: errText})
}

// Interrupt stops the current turn. The session and live workers remain.
func (s *Session) Interrupt(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.write(command{Type: "interrupt"})
}

// SessionID is the SDK session id, empty until system/init arrives.
func (s *Session) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// Events is the sidecar's frame stream. It closes when the process ends.
func (s *Session) Events() <-chan Message { return s.events }

func (s *Session) write(cmd command) error {
	raw, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	_, err = s.stdin.Write(append(raw, '\n'))
	return err
}

// Close asks the sidecar to end the SDK query and closes its stdin. It does
// not wait: the GUI must not freeze while a child exits.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		err = s.write(command{Type: "close"})
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		_ = s.stdin.Close()
		go func() {
			select {
			case <-s.doneCh:
			case <-time.After(3 * time.Second):
				if s.cmd.Process != nil {
					_ = s.cmd.Process.Kill()
				}
			}
		}()
	})
	return err
}
