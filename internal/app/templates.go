package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/hc"
)

// TemplateKind is a worker template name. The file is jijm-<kind>.md in
// hc's templates directory (docs/architecture.md 4.4).
type TemplateKind string

const (
	TemplateClaude TemplateKind = "claude"
	TemplateCodex  TemplateKind = "codex"
	TemplatePi     TemplateKind = "pi"
)

// The built-in templates. The body is the worker contract; the front
// matter is what hc merges with the task into the first message.
const (
	templateClaudeDescription = "jijm worker: Claude Code"
	templateCodexDescription  = "jijm worker: Codex"
	templatePiDescription     = "jijm worker: pi"

	templateBody = `You are a worker in a jijm run. Stay strictly within the assigned scope.
Do not start other agents unless the task explicitly allows it.
End your turn with a concise result. If the result is long, write RESULT.md
in the current directory and end your turn.
`
)

// The built-in commands are for preview and tests only. Install writes a
// resolved absolute path instead (TemplateContentForCommand).
const (
	TemplateClaudeContent = "---\ndescription: " + templateClaudeDescription + "\ncommand: claude\n---\n" + templateBody

	// codex must be --no-daemon: otherwise its commands run outside hc.
	TemplateCodexContent = "---\ndescription: " + templateCodexDescription + "\ncommand: codex --no-daemon\n---\n" + templateBody

	// pi must stay an interactive TUI, so no -p.
	TemplatePiContent = "---\ndescription: " + templatePiDescription + "\ncommand: pi\n---\n" + templateBody
)

// templateKinds is the order precheck and install walk.
var templateKinds = []TemplateKind{TemplateClaude, TemplateCodex, TemplatePi}

// TemplateFileClient is the part of hc the template check needs. *hc.Client
// satisfies it; tests use a fake with no process.
type TemplateFileClient interface {
	FileRead(ctx context.Context, on, path string) (string, error)
	FileWrite(ctx context.Context, on, path, content string) error
}

// TemplateClient is the part of hc installing templates needs: file access
// plus machine.exec to resolve each agent's absolute path. *hc.Client
// satisfies it; tests use a fake with no process.
type TemplateClient interface {
	TemplateFileClient
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

// TemplatePath is where one template lives under home. hc does not expand
// ~ in file.read/file.write, so home must already be the target machine's
// absolute home directory; it is never guessed here.
func TemplatePath(home string, kind TemplateKind) string {
	return filepath.Join(home, ".config", "herdr-core", "templates", "jijm-"+string(kind)+".md")
}

// TemplateContent returns the built-in template for kind with its bare
// command, or "" for a kind this milestone does not know. It is preview
// and test content; install writes TemplateContentForCommand instead.
func TemplateContent(kind TemplateKind) string {
	return TemplateContentForCommand(kind, templateDefaultCommand(kind))
}

// TemplateContentForCommand returns the built-in template for kind with
// command in its front matter. The description and body never change:
// only the command line carries the resolved absolute agent path.
func TemplateContentForCommand(kind TemplateKind, command string) string {
	description := templateDescription(kind)
	if description == "" || command == "" {
		return ""
	}
	return "---\ndescription: " + description + "\ncommand: " + command + "\n---\n" + templateBody
}

// templateAgent is the program each template runs. It is what
// machine.exec resolves; the kinds happen to share their agent's name.
func templateAgent(kind TemplateKind) string {
	switch kind {
	case TemplateClaude, TemplateCodex, TemplatePi:
		return string(kind)
	default:
		return ""
	}
}

// templateDefaultCommand is the bare command the built-in preview uses.
func templateDefaultCommand(kind TemplateKind) string {
	switch kind {
	case TemplateClaude:
		return "claude"
	case TemplateCodex:
		return "codex --no-daemon"
	case TemplatePi:
		return "pi"
	default:
		return ""
	}
}

func templateDescription(kind TemplateKind) string {
	switch kind {
	case TemplateClaude:
		return templateClaudeDescription
	case TemplateCodex:
		return templateCodexDescription
	case TemplatePi:
		return templatePiDescription
	default:
		return ""
	}
}

// templateResolveLine finds an agent outside hc's minimal PATH
// (/usr/bin:/bin:/usr/sbin:/sbin). The assignment covers the usual
// per-user installers and Homebrew's prefixes before the inherited PATH.
func templateResolveLine(agent string) string {
	return `PATH="$HOME/.local/bin:$HOME/bin:$HOME/.npm-global/bin:$HOME/.bun/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"; command -v ` + agent
}

// templatePathForCommand shell-quotes a resolved path only when it needs
// it, so a plain path stays readable in the template.
func templatePathForCommand(path string) string {
	if !strings.ContainsAny(path, " \t\n\"'") {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// templateMachineName names on in an error. An empty on is this machine.
func templateMachineName(on string) string {
	if on == "" {
		return "this machine"
	}
	return on
}

// resolveTemplateCommand asks on's shell for the agent's absolute path. A
// nonzero exit, a signal, a timeout or empty output means the agent is not
// installed, and install must not write a template for it.
func resolveTemplateCommand(ctx context.Context, client TemplateClient, on string, kind TemplateKind) (string, error) {
	agent := templateAgent(kind)
	if agent == "" {
		return "", fmt.Errorf("resolve template %s: unknown kind", kind)
	}
	result, err := client.Exec(ctx, hc.ExecSpec{On: on, Line: templateResolveLine(agent)})
	if err != nil {
		return "", fmt.Errorf("resolve %s on %s: %w", kind, templateMachineName(on), err)
	}
	path := strings.TrimSpace(result.Stdout)
	if result.TimedOut {
		return "", fmt.Errorf("resolve %s on %s: timed out", kind, templateMachineName(on))
	}
	if result.Code == nil {
		return "", fmt.Errorf("resolve %s on %s: command -v ended without an exit code", kind, templateMachineName(on))
	}
	if *result.Code != 0 || path == "" {
		return "", fmt.Errorf("resolve %s on %s: %s not found", kind, templateMachineName(on), agent)
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("resolve %s on %s: %q is not an absolute path", kind, templateMachineName(on), path)
	}
	return path, nil
}

// TemplateStatus is one kind's precheck outcome. Missing means hc reported
// the file absent; Err is any other read failure, so an unreachable
// machine is not mistaken for an uninstalled template.
type TemplateStatus struct {
	Kind    TemplateKind
	Path    string
	Content string
	Missing bool
	Err     error
}

// TemplatePrecheck is every template's status on one machine. On is the
// machine the check ran against; empty means this one.
type TemplatePrecheck struct {
	On       string
	Statuses []TemplateStatus
}

// Missing returns the kinds that are not installed.
func (p TemplatePrecheck) Missing() []TemplateKind {
	var kinds []TemplateKind
	for _, status := range p.Statuses {
		if status.Missing {
			kinds = append(kinds, status.Kind)
		}
	}
	return kinds
}

// PrecheckTemplates reads every jijm template on on without writing
// anything. An empty on is this machine; a non-empty on is passed to hc
// unchanged. home is the target machine's absolute home, obtained by the
// caller (os.UserHomeDir locally, $HOME over machine.exec remotely). A read
// failure is returned in its status, not as an error: the caller shows it
// beside the missing templates.
func PrecheckTemplates(ctx context.Context, files TemplateFileClient, on, home string) TemplatePrecheck {
	precheck := TemplatePrecheck{On: on}
	for _, kind := range templateKinds {
		status := TemplateStatus{Kind: kind, Path: TemplatePath(home, kind)}
		content, err := files.FileRead(ctx, on, status.Path)
		switch {
		case err == nil:
			status.Content = content
		case templateFileMissing(err):
			status.Missing = true
		default:
			status.Err = err
		}
		precheck.Statuses = append(precheck.Statuses, status)
	}
	return precheck
}

// hc puts the file error kind in data; message is human-readable text.
// Keep the legacy exact message when no structured kind is available.
func templateFileMissing(err error) bool {
	var rpc *hc.RPCError
	if !errors.As(err, &rpc) || rpc == nil {
		return false
	}
	var data struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(rpc.Data, &data) == nil && data.Kind != "" {
		return data.Kind == "not_found"
	}
	return rpc.Message == "not_found"
}

// InstallTemplates writes the templates that are missing on on. Each
// command is first resolved to an absolute path with machine.exec, because
// hc's PATH is minimal; an agent that cannot be found writes nothing and
// fails the install. It only runs when a person explicitly asks to install:
// a remote machine's config is never changed silently
// (docs/architecture.md 8.5). If any read fails it stops before writing, so
// a flaky connection cannot half-install. It returns the kinds it wrote,
// which may be partial on a resolve or write error.
func InstallTemplates(ctx context.Context, client TemplateClient, on, home string) ([]TemplateKind, error) {
	precheck := PrecheckTemplates(ctx, client, on, home)
	for _, status := range precheck.Statuses {
		if status.Err != nil {
			return nil, fmt.Errorf("read template %s: %w", status.Path, status.Err)
		}
	}
	var installed []TemplateKind
	for _, status := range precheck.Statuses {
		if !status.Missing {
			continue
		}
		command, err := resolveTemplateCommand(ctx, client, on, status.Kind)
		if err != nil {
			return installed, err
		}
		command = templatePathForCommand(command)
		if status.Kind == TemplateCodex {
			command += " --no-daemon"
		}
		content := TemplateContentForCommand(status.Kind, command)
		if content == "" {
			continue
		}
		if err := client.FileWrite(ctx, on, status.Path, content); err != nil {
			return installed, fmt.Errorf("write template %s: %w", status.Path, err)
		}
		installed = append(installed, status.Kind)
	}
	return installed, nil
}

// The local machine gets its own key so a remote that happens to be called
// "local" cannot share its precheck (docs/architecture.md 4.5).
const localTemplateKey = "\x00local"

// remoteHomeLine asks a remote shell for its home. hc does not expand ~,
// so the template path is always built from the target machine's own
// $HOME; a missing answer is an error, never a guessed path.
const remoteHomeLine = `printf %s "$HOME"`

// installTimeout covers InstallTemplates' own read pass plus up to three
// writes: a cold remote may exceed the read timeout, while a partial
// install must still be reported (docs/architecture.md 4.5).
const installTimeout = 30 * time.Second

// templateCheckState is one machine's cached template precheck. Every
// field is plain data, owned by the UI thread.
type templateCheckState struct {
	precheck   TemplatePrecheck
	home       string
	homeErr    string
	loading    bool
	installing bool
	checked    bool
	at         time.Time
	selected   TemplateKind
	// installErr is an install failure kept in the details pane. It stays
	// until the next explicit install or refresh, not for a toast's four
	// seconds.
	installErr string
}

// templateSummary is a precheck sorted into the three states the UI draws.
type templateSummary struct {
	Installed []TemplateKind
	Missing   []TemplateKind
	Failed    []TemplateKind
}

func (s templateSummary) hasIssue() bool {
	return len(s.Missing) > 0 || len(s.Failed) > 0
}

// canInstall is true only when there is something missing and no read
// failure: InstallTemplates refuses to write after a failed read.
func (s templateSummary) canInstall() bool {
	return len(s.Missing) > 0 && len(s.Failed) == 0
}

// templateKindState is what one row of the modal shows.
type templateKindState int

const (
	templateInstalled templateKindState = iota
	templateMissing
	templateFailed
)

// summarizePrecheck partitions a precheck. A home failure makes every kind
// unreadable, including when there are no statuses to partition.
func summarizePrecheck(precheck TemplatePrecheck, homeErr string) templateSummary {
	var summary templateSummary
	if homeErr != "" && len(precheck.Statuses) == 0 {
		summary.Failed = append(summary.Failed, templateKinds...)
		return summary
	}
	for _, status := range precheck.Statuses {
		switch {
		case homeErr != "" || status.Err != nil:
			summary.Failed = append(summary.Failed, status.Kind)
		case status.Missing:
			summary.Missing = append(summary.Missing, status.Kind)
		default:
			summary.Installed = append(summary.Installed, status.Kind)
		}
	}
	return summary
}

func kindState(status TemplateStatus, homeErr string) templateKindState {
	switch {
	case homeErr != "" || status.Err != nil:
		return templateFailed
	case status.Missing:
		return templateMissing
	default:
		return templateInstalled
	}
}

// installEnabled is the install button's rule: something is missing, no
// read failed, and neither a check nor an install is in flight.
func installEnabled(summary templateSummary, loading, installing bool) bool {
	return !loading && !installing && summary.canInstall()
}

// templateButtonState is how a machine row's template button looks. It is
// never hidden: a clean machine keeps a muted button so the modal and a
// manual precheck stay reachable.
type templateButtonState int

const (
	templateButtonClean templateButtonState = iota
	templateButtonWarning
	templateButtonDanger
)

func templateButtonStateFor(summary templateSummary, checked bool) templateButtonState {
	if !checked {
		return templateButtonClean
	}
	switch {
	case len(summary.Failed) > 0:
		return templateButtonDanger
	case len(summary.Missing) > 0:
		return templateButtonWarning
	default:
		return templateButtonClean
	}
}

// cleanHome turns what os.UserHomeDir or $HOME said into the absolute path
// TemplatePath joins with. An empty or relative answer is an error; it is
// never replaced with a guess.
func cleanHome(raw string) (string, error) {
	home := strings.TrimSpace(raw)
	if home == "" {
		return "", errors.New("empty home")
	}
	home = filepath.Clean(home)
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("home %q is not absolute", home)
	}
	return home, nil
}

// homeFromExec reads machine.exec's answer to remoteHomeLine. A nonzero
// exit, a signal (nil Code) and a timeout are failures, not empty homes.
func homeFromExec(result hc.ExecResult, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if result.TimedOut {
		return "", errors.New("home lookup timed out")
	}
	if result.Code == nil {
		return "", errors.New("home lookup ended without an exit code")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return "", fmt.Errorf("home lookup exited %d: %s", *result.Code, msg)
		}
		return "", fmt.Errorf("home lookup exited %d", *result.Code)
	}
	return cleanHome(result.Stdout)
}

func remoteHome(ctx context.Context, client execCaller, on string) (string, error) {
	return homeFromExec(client.Exec(ctx, hc.ExecSpec{On: on, Line: remoteHomeLine}))
}

// emptyPrecheck names every kind so a home failure still has rows to draw.
func emptyPrecheck(on string) TemplatePrecheck {
	precheck := TemplatePrecheck{On: on}
	for _, kind := range templateKinds {
		precheck.Statuses = append(precheck.Statuses, TemplateStatus{Kind: kind})
	}
	return precheck
}

func machineTemplateKey(m Machine) string {
	if m.Local {
		return localTemplateKey
	}
	return m.Name
}

func templateOn(key string) string {
	if key == localTemplateKey {
		return ""
	}
	return key
}

func kindList(kinds []TemplateKind) string {
	names := make([]string, len(kinds))
	for i, kind := range kinds {
		names[i] = "jijm-" + string(kind)
	}
	return strings.Join(names, ", ")
}

func templateIssueTip(summary templateSummary) string {
	var parts []string
	if len(summary.Missing) > 0 {
		parts = append(parts, "缺失 "+kindList(summary.Missing))
	}
	if len(summary.Failed) > 0 {
		parts = append(parts, "读取失败 "+kindList(summary.Failed))
	}
	return strings.Join(parts, "；")
}

// installResultText reports an install's outcome. A partial install is a
// failure that names what was written before it stopped.
func installResultText(installed []TemplateKind, err error) (text string, isErr bool) {
	switch {
	case err != nil && len(installed) > 0:
		return "模板安装失败（已安装 " + kindList(installed) + "）：" + err.Error(), true
	case err != nil:
		return "模板安装失败：" + err.Error(), true
	case len(installed) == 0:
		return "模板已安装", false
	default:
		return "模板已安装：" + kindList(installed), false
	}
}

func installTip(summary templateSummary, loading, installing bool) string {
	switch {
	case installing:
		return "安装中"
	case loading:
		return "预检中"
	case len(summary.Failed) > 0:
		return "读取失败：" + kindList(summary.Failed)
	case len(summary.Missing) == 0:
		return "已安装"
	default:
		return "安装 " + kindList(summary.Missing)
	}
}

// templateState returns the cached check for key, creating an empty one.
// It runs on the UI thread only.
func (a *App) templateState(key string) *templateCheckState {
	state := a.templates[key]
	if state == nil {
		state = &templateCheckState{}
		a.templates[key] = state
	}
	return state
}

// precheckAllTemplates checks this machine and every connected remote once.
// A machine already in the cache keeps its result until a person refreshes
// or installs.
func (a *App) precheckAllTemplates() {
	if a.hc == nil {
		return
	}
	for _, m := range a.machines {
		if !m.Local && m.State != "connected" {
			continue
		}
		key := machineTemplateKey(m)
		if _, ok := a.templates[key]; ok {
			continue
		}
		a.precheckTemplates(key)
	}
}

// precheckTemplates resolves the machine's home and reads the three
// templates in the background. Only plain data crosses to the goroutine;
// the result lands on the UI thread through submit.
func (a *App) precheckTemplates(key string) {
	client := a.hc
	if client == nil {
		return
	}
	state := a.templateState(key)
	if state.loading || state.installing {
		return
	}
	state.loading = true
	on := templateOn(key)
	local := key == localTemplateKey

	go func() {
		var home string
		var homeErr error
		if local {
			home, homeErr = os.UserHomeDir()
			if homeErr == nil {
				home, homeErr = cleanHome(home)
			}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
			home, homeErr = remoteHome(ctx, client, on)
			cancel()
		}

		var precheck TemplatePrecheck
		if homeErr == nil {
			ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
			precheck = PrecheckTemplates(ctx, client, on, home)
			cancel()
		}

		a.submit(func() {
			state := a.templateState(key)
			state.loading = false
			state.checked = true
			state.at = time.Now()
			if homeErr != nil {
				state.home = ""
				state.homeErr = homeErr.Error()
				state.precheck = emptyPrecheck(on)
				return
			}
			state.home = home
			state.homeErr = ""
			state.precheck = precheck
		})
	}()
}

// openTemplates shows one machine's modal and starts a precheck, including
// for a machine that is not connected: the failure lands in the modal
// instead of leaving it stale. Precheck only reads; it never writes.
func (a *App) openTemplates(key string) {
	a.templateModalOn = key
	a.templateModalOpen = true
	a.templateState(key).installErr = ""
	a.precheckTemplates(key)
}

// installTemplates writes only the missing files, and only after this
// explicit click. A successful or failed install is reported with a toast
// and followed by a fresh precheck.
func (a *App) installTemplates(key string) {
	client := a.hc
	state := a.templates[key]
	if client == nil || state == nil || state.loading || state.installing ||
		state.home == "" || state.homeErr != "" {
		return
	}
	summary := summarizePrecheck(state.precheck, state.homeErr)
	if !summary.canInstall() {
		return
	}

	on, home := templateOn(key), state.home
	state.installing = true
	state.installErr = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
		defer cancel()
		installed, err := InstallTemplates(ctx, client, on, home)
		a.submit(func() {
			if state := a.templates[key]; state != nil {
				state.installing = false
			}
			text, isErr := installResultText(installed, err)
			if state := a.templates[key]; state != nil && isErr {
				state.installErr = text
			}
			a.notify(text, isErr)
			a.precheckTemplates(key)
		})
	}()
}
