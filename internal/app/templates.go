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

type TemplateKind string

const (
	TemplateClaude TemplateKind = "claude"
	TemplateCodex  TemplateKind = "codex"
	TemplatePi     TemplateKind = "pi"
)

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

const (
	TemplateClaudeContent = "---\ndescription: " + templateClaudeDescription + "\ncommand: claude\n---\n" + templateBody

	TemplateCodexContent = "---\ndescription: " + templateCodexDescription + "\ncommand: codex --no-daemon\n---\n" + templateBody

	TemplatePiContent = "---\ndescription: " + templatePiDescription + "\ncommand: pi\n---\n" + templateBody
)

var templateKinds = []TemplateKind{TemplateClaude, TemplateCodex, TemplatePi}

type TemplateFileClient interface {
	FileRead(ctx context.Context, on, path string) (string, error)
	FileWrite(ctx context.Context, on, path, content string) error
}

type TemplateClient interface {
	TemplateFileClient
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

func TemplatePath(home string, kind TemplateKind) string {
	return filepath.Join(home, ".config", "herdr-core", "templates", "jijm-"+string(kind)+".md")
}

func TemplateContentForCommand(kind TemplateKind, command string) string {
	description := templateDescription(kind)
	if description == "" || command == "" {
		return ""
	}
	return "---\ndescription: " + description + "\ncommand: " + command + "\n---\n" + templateBody
}

func templateAgent(kind TemplateKind) string {
	switch kind {
	case TemplateClaude, TemplateCodex, TemplatePi:
		return string(kind)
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

func templateResolveLine(agent string) string {
	return `PATH="$HOME/.local/bin:$HOME/bin:$HOME/.npm-global/bin:$HOME/.bun/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"; command -v ` + agent
}

func templatePathForCommand(path string) string {
	if !strings.ContainsAny(path, " \t\n\"'") {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func templateMachineName(on string) string {
	if on == "" {
		return "this machine"
	}
	return on
}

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

type TemplateStatus struct {
	Kind    TemplateKind
	Path    string
	Content string
	Missing bool
	Err     error
}

type TemplatePrecheck struct {
	On       string
	Statuses []TemplateStatus
}

func (p TemplatePrecheck) Missing() []TemplateKind {
	var kinds []TemplateKind
	for _, status := range p.Statuses {
		if status.Missing {
			kinds = append(kinds, status.Kind)
		}
	}
	return kinds
}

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

const localTemplateKey = "\x00local"

const remoteHomeLine = `printf %s "$HOME"`

const installTimeout = 30 * time.Second

type templateCheckState struct {
	precheck   TemplatePrecheck
	home       string
	homeErr    string
	loading    bool
	installing bool
	checked    bool
	at         time.Time
	selected   TemplateKind

	installErr string
}

type templateSummary struct {
	Installed []TemplateKind
	Missing   []TemplateKind
	Failed    []TemplateKind
}

func (s templateSummary) canInstall() bool {
	return len(s.Missing) > 0 && len(s.Failed) == 0
}

type templateKindState int

const (
	templateInstalled templateKindState = iota
	templateMissing
	templateFailed
)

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

func installEnabled(summary templateSummary, loading, installing bool) bool {
	return !loading && !installing && summary.canInstall()
}

type templateButtonState int

const (
	templateButtonClean templateButtonState = iota
	templateButtonWarning
	templateButtonDanger
)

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

func (a *App) templateState(key string) *templateCheckState {
	state := a.templates[key]
	if state == nil {
		state = &templateCheckState{}
		a.templates[key] = state
	}
	return state
}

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
