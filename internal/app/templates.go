package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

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
	TemplateClaudeContent = `---
description: jijm worker: Claude Code
command: claude
---
You are a worker in a jijm run. Stay strictly within the assigned scope.
Do not start other agents unless the task explicitly allows it.
End your turn with a concise result. If the result is long, write RESULT.md
in the current directory and end your turn.
`

	// codex must be --no-daemon: otherwise its commands run outside hc.
	TemplateCodexContent = `---
description: jijm worker: Codex
command: codex --no-daemon
---
You are a worker in a jijm run. Stay strictly within the assigned scope.
Do not start other agents unless the task explicitly allows it.
End your turn with a concise result. If the result is long, write RESULT.md
in the current directory and end your turn.
`

	// pi must stay an interactive TUI, so no -p.
	TemplatePiContent = `---
description: jijm worker: pi
command: pi
---
You are a worker in a jijm run. Stay strictly within the assigned scope.
Do not start other agents unless the task explicitly allows it.
End your turn with a concise result. If the result is long, write RESULT.md
in the current directory and end your turn.
`
)

// templateKinds is the order precheck and install walk.
var templateKinds = []TemplateKind{TemplateClaude, TemplateCodex, TemplatePi}

// TemplateFileClient is the part of hc the template check needs. *hc.Client
// satisfies it; tests use a fake with no process.
type TemplateFileClient interface {
	FileRead(ctx context.Context, on, path string) (string, error)
	FileWrite(ctx context.Context, on, path, content string) error
}

// TemplatePath is where one template lives under home. hc does not expand
// ~ in file.read/file.write, so home must already be the target machine's
// absolute home directory; it is never guessed here.
func TemplatePath(home string, kind TemplateKind) string {
	return filepath.Join(home, ".config", "herdr-core", "templates", "jijm-"+string(kind)+".md")
}

// TemplateContent returns the built-in template for kind, or "" for a kind
// this milestone does not know.
func TemplateContent(kind TemplateKind) string {
	switch kind {
	case TemplateClaude:
		return TemplateClaudeContent
	case TemplateCodex:
		return TemplateCodexContent
	case TemplatePi:
		return TemplatePiContent
	default:
		return ""
	}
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

// InstallTemplates writes the templates that are missing on on. It only
// runs when a person explicitly asks to install: a remote machine's config
// is never changed silently (docs/architecture.md 8.5). If any read fails
// it stops before writing, so a flaky connection cannot half-install. It
// returns the kinds it wrote, which may be partial on a write error.
func InstallTemplates(ctx context.Context, files TemplateFileClient, on, home string) ([]TemplateKind, error) {
	precheck := PrecheckTemplates(ctx, files, on, home)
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
		content := TemplateContent(status.Kind)
		if content == "" {
			continue
		}
		if err := files.FileWrite(ctx, on, status.Path, content); err != nil {
			return installed, fmt.Errorf("write template %s: %w", status.Path, err)
		}
		installed = append(installed, status.Kind)
	}
	return installed, nil
}
