package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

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
