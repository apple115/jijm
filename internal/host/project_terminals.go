package host

import (
	"context"
	"strings"
)

// ProjectTerminalAddressPrefix marks a terminal.attach run_id that targets a
// project terminal's raw hc address instead of a worker run id.
const ProjectTerminalAddressPrefix = "term:"

// ProjectTerminalInfo describes one project-scoped terminal living on a host.
type ProjectTerminalInfo struct {
	Address   string `json:"address"`
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	PresetID  string `json:"preset_id,omitempty"`
	Status    string `json:"status"`
	Cwd       string `json:"cwd,omitempty"`
	StartedAt int64  `json:"started_at,omitempty"`
}

// CreateProjectTerminalReq starts a new project-scoped login shell terminal.
// When Command is non-empty, the host executes it inside that login shell so
// exiting or pressing Ctrl+C returns to the shell prompt.
type CreateProjectTerminalReq struct {
	Name     string `json:"name,omitempty"`
	Command  string `json:"command,omitempty"`
	PresetID string `json:"preset_id,omitempty"`
}

// ProjectTerminalReadResult is a plain-text screen + history snapshot of a
// project terminal.
type ProjectTerminalReadResult struct {
	Address   string `json:"address"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ProjectTerminalSendReq delivers explicit user input (text+Enter or named
// keys) to a project terminal.
type ProjectTerminalSendReq struct {
	Address string   `json:"address"`
	Text    string   `json:"text,omitempty"`
	Keys    []string `json:"keys,omitempty"`
}

// ProjectTerminals is the project-scoped terminal domain served by a Host.
type ProjectTerminals interface {
	Supported() bool
	List(ctx context.Context, project ProjectRef) ([]ProjectTerminalInfo, error)
	Create(ctx context.Context, project ProjectRef, req CreateProjectTerminalReq) (ProjectTerminalInfo, error)
	Read(ctx context.Context, project ProjectRef, address string, lines int) (ProjectTerminalReadResult, error)
	Send(ctx context.Context, project ProjectRef, req ProjectTerminalSendReq) error
	Rename(ctx context.Context, project ProjectRef, address, name string) error
	Close(ctx context.Context, project ProjectRef, address string) error
}

// ProjectTerminalsBackend is the host-local implementation supplied by the
// desktop app or headless jijm-host.
type ProjectTerminalsBackend interface {
	ListProjectTerminals(ctx context.Context, project ProjectRef) ([]ProjectTerminalInfo, error)
	CreateProjectTerminal(ctx context.Context, project ProjectRef, req CreateProjectTerminalReq) (ProjectTerminalInfo, error)
	ReadProjectTerminal(ctx context.Context, project ProjectRef, address string, lines int) (ProjectTerminalReadResult, error)
	SendProjectTerminal(ctx context.Context, project ProjectRef, req ProjectTerminalSendReq) error
	RenameProjectTerminal(ctx context.Context, project ProjectRef, address, name string) error
	CloseProjectTerminal(ctx context.Context, project ProjectRef, address string) error
}

type localProjectTerminals struct {
	host *LocalHost
}

func (p localProjectTerminals) Supported() bool {
	return p.host != nil && p.host.projectTerminals != nil
}

func (p localProjectTerminals) List(ctx context.Context, project ProjectRef) ([]ProjectTerminalInfo, error) {
	if p.host == nil || p.host.projectTerminals == nil {
		return nil, ErrNotReady
	}
	items, err := p.host.projectTerminals.ListProjectTerminals(ctx, project)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []ProjectTerminalInfo{}
	}
	return items, nil
}

func (p localProjectTerminals) Create(ctx context.Context, project ProjectRef, req CreateProjectTerminalReq) (ProjectTerminalInfo, error) {
	if p.host == nil || p.host.projectTerminals == nil {
		return ProjectTerminalInfo{}, ErrNotReady
	}
	return p.host.projectTerminals.CreateProjectTerminal(ctx, project, req)
}

func (p localProjectTerminals) Read(ctx context.Context, project ProjectRef, address string, lines int) (ProjectTerminalReadResult, error) {
	if p.host == nil || p.host.projectTerminals == nil {
		return ProjectTerminalReadResult{}, ErrNotReady
	}
	return p.host.projectTerminals.ReadProjectTerminal(ctx, project, strings.TrimSpace(address), lines)
}

func (p localProjectTerminals) Send(ctx context.Context, project ProjectRef, req ProjectTerminalSendReq) error {
	if p.host == nil || p.host.projectTerminals == nil {
		return ErrNotReady
	}
	req.Address = strings.TrimSpace(req.Address)
	return p.host.projectTerminals.SendProjectTerminal(ctx, project, req)
}

func (p localProjectTerminals) Rename(ctx context.Context, project ProjectRef, address, name string) error {
	if p.host == nil || p.host.projectTerminals == nil {
		return ErrNotReady
	}
	return p.host.projectTerminals.RenameProjectTerminal(ctx, project, strings.TrimSpace(address), strings.TrimSpace(name))
}

func (p localProjectTerminals) Close(ctx context.Context, project ProjectRef, address string) error {
	if p.host == nil || p.host.projectTerminals == nil {
		return ErrNotReady
	}
	return p.host.projectTerminals.CloseProjectTerminal(ctx, project, strings.TrimSpace(address))
}

type remoteProjectTerminals struct {
	host *RemoteHost
}

func (p remoteProjectTerminals) Supported() bool {
	return p.host != nil && p.host.caps.HasProjectTerminals()
}

func (p remoteProjectTerminals) List(ctx context.Context, project ProjectRef) ([]ProjectTerminalInfo, error) {
	if p.host == nil || p.host.link == nil {
		return nil, ErrNotReady
	}
	if !p.Supported() {
		return nil, ErrOutdated
	}
	var res struct {
		Terminals []ProjectTerminalInfo `json:"terminals"`
	}
	if err := p.host.call(ctx, "terminal.project.list", map[string]any{
		"project_id": project.ProjectID,
	}, &res); err != nil {
		return nil, err
	}
	if res.Terminals == nil {
		res.Terminals = []ProjectTerminalInfo{}
	}
	return res.Terminals, nil
}

func (p remoteProjectTerminals) Create(ctx context.Context, project ProjectRef, req CreateProjectTerminalReq) (ProjectTerminalInfo, error) {
	if p.host == nil || p.host.link == nil {
		return ProjectTerminalInfo{}, ErrNotReady
	}
	if !p.Supported() {
		return ProjectTerminalInfo{}, ErrOutdated
	}
	var res ProjectTerminalInfo
	if err := p.host.call(ctx, "terminal.project.create", map[string]any{
		"project_id": project.ProjectID,
		"name":       req.Name,
		"command":    req.Command,
		"preset_id":  req.PresetID,
	}, &res); err != nil {
		return ProjectTerminalInfo{}, err
	}
	return res, nil
}

func (p remoteProjectTerminals) Read(ctx context.Context, project ProjectRef, address string, lines int) (ProjectTerminalReadResult, error) {
	if p.host == nil || p.host.link == nil {
		return ProjectTerminalReadResult{}, ErrNotReady
	}
	if !p.Supported() {
		return ProjectTerminalReadResult{}, ErrOutdated
	}
	var res ProjectTerminalReadResult
	if err := p.host.call(ctx, "terminal.project.read", map[string]any{
		"project_id": project.ProjectID,
		"address":    strings.TrimSpace(address),
		"lines":      lines,
	}, &res); err != nil {
		return ProjectTerminalReadResult{}, err
	}
	return res, nil
}

func (p remoteProjectTerminals) Send(ctx context.Context, project ProjectRef, req ProjectTerminalSendReq) error {
	if p.host == nil || p.host.link == nil {
		return ErrNotReady
	}
	if !p.Supported() {
		return ErrOutdated
	}
	return p.host.call(ctx, "terminal.project.send", map[string]any{
		"project_id": project.ProjectID,
		"address":    strings.TrimSpace(req.Address),
		"text":       req.Text,
		"keys":       req.Keys,
	}, nil)
}

func (p remoteProjectTerminals) Rename(ctx context.Context, project ProjectRef, address, name string) error {
	if p.host == nil || p.host.link == nil {
		return ErrNotReady
	}
	if !p.Supported() {
		return ErrOutdated
	}
	return p.host.call(ctx, "terminal.project.rename", map[string]any{
		"project_id": project.ProjectID,
		"address":    strings.TrimSpace(address),
		"name":       strings.TrimSpace(name),
	}, nil)
}

func (p remoteProjectTerminals) Close(ctx context.Context, project ProjectRef, address string) error {
	if p.host == nil || p.host.link == nil {
		return ErrNotReady
	}
	if !p.Supported() {
		return ErrOutdated
	}
	return p.host.call(ctx, "terminal.project.close", map[string]any{
		"project_id": project.ProjectID,
		"address":    strings.TrimSpace(address),
	}, nil)
}
