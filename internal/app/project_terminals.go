package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

const (
	projectTerminalReadDefaultLines = host.ProjectTerminalReadDefaultLines
	projectTerminalReadMaxLines     = host.ProjectTerminalReadMaxLines
	projectTerminalReadMaxBytes     = host.ProjectTerminalReadMaxBytes
	projectTerminalLaunchDelay      = host.ProjectTerminalLaunchDelay
)

func (a *App) terminalPresets() []TerminalPreset {
	if a.localDocs == nil {
		return nil
	}
	return a.localDocs.TerminalPresets()
}

func (a *App) terminalPresetByID(id string) (TerminalPreset, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return TerminalPreset{}, false
	}
	for _, p := range a.terminalPresets() {
		if p.ID == id {
			return p, true
		}
	}
	return TerminalPreset{}, false
}

func (a *App) upsertTerminalPreset(p TerminalPreset) error {
	if a.localDocs == nil {
		return errors.New("app: local docs unavailable")
	}
	return a.localDocs.UpsertTerminalPreset(p)
}

func (a *App) deleteTerminalPreset(id string) error {
	if a.localDocs == nil {
		return errors.New("app: local docs unavailable")
	}
	return a.localDocs.DeleteTerminalPreset(id)
}

// sendTerminalLaunchCommand waits briefly for a freshly started login shell to
// initialize, then delivers command via hc.Send so the command runs inside the
// shell and exiting / Ctrl+C returns to the interactive prompt.
func (a *App) sendTerminalLaunchCommand(address, command string) {
	address = strings.TrimSpace(address)
	command = strings.TrimSpace(command)
	if address == "" || command == "" || a.hc == nil {
		return
	}
	time.Sleep(projectTerminalLaunchDelay)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = a.hc.Send(ctx, address, command, true)
}

// hostForProject returns the Host implementation serving project: LocalHost for
// local projects, or a RemoteHost for paired remote projects whose link is online.
func (a *App) hostForProject(project Project) host.Host {
	hostID := strings.TrimSpace(project.HostID)
	localID := strings.TrimSpace(a.localDeviceID())
	if hostID == "" || hostID == localID {
		return a.Host()
	}
	link := a.remoteChatLinkForHost(hostID)
	if link == nil || link.State() != remoteChatOnline {
		return nil
	}
	label := strings.TrimSpace(project.Host())
	if label == "" {
		label = hostID
	}
	return host.NewRemoteHost(label, link, link.Caps())
}

// projectTerminalsFor returns every terminal bound to projectID, preserving
// creation/adoption order.
func (a *App) projectTerminalsFor(projectID string) []*terminalItem {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	var out []*terminalItem
	for _, item := range a.terminals.items {
		if item == nil || strings.TrimSpace(item.projectID) != projectID {
			continue
		}
		out = append(out, item)
	}
	return out
}

// globalTerminals returns personal terminals not bound to any project, shown in
// the sidebar's bottom 终端 section.
func (a *App) globalTerminals() []*terminalItem {
	var out []*terminalItem
	for _, item := range a.terminals.items {
		if item == nil || strings.TrimSpace(item.projectID) != "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

// newProjectTerminal starts a new terminal under project (plain login shell
// when preset is nil, or shell-then-run when preset is provided) on either the
// local host or the project's bound remote host.
func (a *App) newProjectTerminal(project Project, preset *TerminalPreset) {
	if a.stopping || strings.TrimSpace(project.ID) == "" {
		return
	}
	hostID := strings.TrimSpace(project.HostID)
	localID := strings.TrimSpace(a.localDeviceID())
	isRemote := hostID != "" && hostID != localID

	name := a.nextTerminalName()
	presetID := ""
	launchCmd := ""
	if preset != nil {
		presetID = preset.ID
		if strings.TrimSpace(preset.Name) != "" {
			name = strings.TrimSpace(preset.Name)
		}
		launchCmd = preset.ResolveCommand(hostID)
	}

	if !isRemote {
		if a.hcReconnecting || a.shellClient() == nil {
			a.notify("hc 未连接，无法新建项目终端", true)
			return
		}
		on := strings.TrimSpace(project.Machine)
		if on == "local" {
			on = ""
		}
		item := &terminalItem{
			name:          name,
			label:         name,
			hcName:        a.nextTerminalHcName(),
			host:          on,
			projectID:     project.ID,
			presetID:      presetID,
			launchCommand: launchCmd,
			cwd:           strings.TrimSpace(project.Path),
		}
		a.terminals.items = append(a.terminals.items, item)
		a.selectTerminal(item)
		return
	}

	h := a.hostForProject(project)
	if h == nil {
		a.notify("远程主机离线，无法新建项目终端", true)
		return
	}
	if !h.ProjectTerminals().Supported() {
		a.notify("远程主机版本过旧，需升级后使用项目终端", true)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := h.ProjectTerminals().Create(ctx, host.ProjectRef{ProjectID: project.ID}, host.CreateProjectTerminalReq{
			Name:     name,
			Command:  launchCmd,
			PresetID: presetID,
		})
		a.submit(func() {
			if err != nil {
				a.notify("新建远程终端失败："+err.Error(), true)
				return
			}
			item := a.upsertRemoteProjectTerminalItem(project, info)
			if item != nil {
				a.selectTerminal(item)
			}
		})
	}()
}

// upsertRemoteProjectTerminalItem reconciles one remote host ProjectTerminalInfo
// into a.terminals.items so it renders under project and attaches via host_shell.
func (a *App) upsertRemoteProjectTerminalItem(project Project, info host.ProjectTerminalInfo) *terminalItem {
	addr := strings.TrimSpace(info.Address)
	if addr == "" {
		return nil
	}
	hostID := strings.TrimSpace(project.HostID)
	for _, existing := range a.terminals.items {
		if existing != nil && existing.jijmHost == hostID && existing.projectID == project.ID && existing.remoteAddress == addr {
			if info.Name != "" {
				existing.name = info.Name
			}
			if info.PresetID != "" {
				existing.presetID = info.PresetID
			}
			if info.Cwd != "" {
				existing.cwd = info.Cwd
			}
			return existing
		}
	}
	hostLabel := strings.TrimSpace(project.Host())
	if hostLabel == "" {
		hostLabel = hostID
	}
	name := strings.TrimSpace(info.Name)
	if name == "" {
		name = addr
	}
	item := &terminalItem{
		name:          name,
		label:         name,
		jijmHost:      hostID,
		hostName:      hostLabel,
		projectID:     project.ID,
		presetID:      info.PresetID,
		remoteAddress: addr,
		cwd:           info.Cwd,
		phase:         shellIdle,
	}
	if info.Status == "exited" {
		item.phase = shellExited
	}
	a.terminals.items = append(a.terminals.items, item)
	return item
}

// refreshRemoteProjectTerminals fetches project terminals from a paired remote
// host and updates the sidebar rows for project.
func (a *App) refreshRemoteProjectTerminals(project Project) {
	hostID := strings.TrimSpace(project.HostID)
	localID := strings.TrimSpace(a.localDeviceID())
	if hostID == "" || hostID == localID {
		return
	}
	h := a.hostForProject(project)
	if h == nil || !h.ProjectTerminals().Supported() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		list, err := h.ProjectTerminals().List(ctx, host.ProjectRef{ProjectID: project.ID})
		if err != nil {
			return
		}
		a.submit(func() {
			keep := make(map[string]bool, len(list))
			for _, info := range list {
				if item := a.upsertRemoteProjectTerminalItem(project, info); item != nil {
					keep[item.remoteAddress] = true
				}
			}
			for _, item := range append([]*terminalItem(nil), a.terminals.items...) {
				if item != nil && item.jijmHost == hostID && item.projectID == project.ID && item.remoteAddress != "" && !keep[item.remoteAddress] {
					if a.terminals.selected == item {
						a.leaveTerminalPage()
					}
					a.removeTerminalItem(item)
				}
			}
		})
	}()
}

// restartProjectTerminal restarts a project terminal, preserving its name and
// re-running the latest resolved preset command if it was created from a preset.
func (a *App) restartProjectTerminal(item *terminalItem) {
	if item == nil || a.stopping {
		return
	}
	if item.presetID != "" {
		if preset, ok := a.terminalPresetByID(item.presetID); ok {
			hostID := item.jijmHost
			item.launchCommand = preset.ResolveCommand(hostID)
		} else {
			item.launchCommand = ""
		}
	}
	if item.jijmHost == "" {
		a.restartShell(item)
		return
	}
	// Remote project terminal: close old + create new with same name & preset.
	project, ok := a.projectByID(item.projectID)
	if !ok {
		return
	}
	h := a.hostForProject(project)
	if h == nil || !h.ProjectTerminals().Supported() {
		a.notify("远程主机离线，无法重启项目终端", true)
		return
	}
	oldAddr := item.remoteAddress
	name := item.name
	presetID := item.presetID
	cmd := item.launchCommand
	if a.terminals.selected == item {
		a.leaveTerminalPage()
	}
	a.removeTerminalItem(item)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = h.ProjectTerminals().Close(ctx, host.ProjectRef{ProjectID: project.ID}, oldAddr)
		info, err := h.ProjectTerminals().Create(ctx, host.ProjectRef{ProjectID: project.ID}, host.CreateProjectTerminalReq{
			Name:     name,
			Command:  cmd,
			PresetID: presetID,
		})
		a.submit(func() {
			if err != nil {
				a.notify("重启远程终端失败："+err.Error(), true)
				return
			}
			if fresh := a.upsertRemoteProjectTerminalItem(project, info); fresh != nil {
				a.selectTerminal(fresh)
			}
		})
	}()
}

// closeProjectTerminal closes a project terminal on either local hc or its
// paired remote host.
func (a *App) closeProjectTerminal(item *terminalItem) {
	if item == nil {
		return
	}
	if item.jijmHost == "" {
		a.closeShell(item)
		return
	}
	project, ok := a.projectByID(item.projectID)
	addr := item.remoteAddress
	if a.terminals.selected == item {
		a.leaveTerminalPage()
	}
	a.removeTerminalItem(item)
	if !ok || addr == "" {
		return
	}
	h := a.hostForProject(project)
	if h == nil || !h.ProjectTerminals().Supported() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = h.ProjectTerminals().Close(ctx, host.ProjectRef{ProjectID: project.ID}, addr)
	}()
}

func (a *App) projectTerminalsHC() host.ProjectTerminalsHC {
	if a.hc == nil {
		return nil
	}
	return a.hc
}

func (a *App) hostProjectTerminals() host.ProjectTerminalsBackend {
	return host.NewHCProjectTerminals(host.HCProjectTerminalsConfig{
		HC:         a.projectTerminalsHC,
		Rows:       appProjectTerminalRows{app: a},
		State:      appProjectTerminalState{app: a},
		Project:    a.projectTerminalProject,
		Submit:     a.submit,
		Stopping:   func() bool { return a.stopping },
		SavedName:  a.savedTerminalName,
		NextName:   a.nextTerminalName,
		NextHCName: a.nextTerminalHcName,
		LoginArgv: func(on string) []string {
			if strings.TrimSpace(on) != "" {
				return remoteShellArgv()
			}
			return shellArgv()
		},
		Labels: host.ProjectTerminalLabels{
			Owned:   terminalLabel,
			Shell:   shellLabel,
			Name:    terminalNameLabel,
			Project: terminalProjectLabel,
			Preset:  terminalPresetLabel,
			HCName:  terminalHCNameLabel,
		},
	})
}

func (a *App) projectTerminalProject(projectID string) (host.ProjectTerminalProject, bool) {
	p, ok := a.projectByID(projectID)
	if !ok {
		return host.ProjectTerminalProject{}, false
	}
	on := strings.TrimSpace(p.Machine)
	if on == "local" {
		on = ""
	}
	return host.ProjectTerminalProject{
		ID:  p.ID,
		On:  on,
		Cwd: strings.TrimSpace(p.Path),
	}, true
}

type appProjectTerminalRows struct {
	app *App
}

func projectTerminalRowStatus(item *terminalItem) string {
	switch item.phase {
	case shellExited:
		return "exited"
	case shellStarting:
		return "starting"
	case shellFailed:
		return "failed"
	}
	return "running"
}

func (r appProjectTerminalRows) List() []host.ProjectTerminalRow {
	a := r.app
	out := make([]host.ProjectTerminalRow, 0, len(a.terminals.items))
	for _, item := range a.terminals.items {
		if item == nil || item.jijmHost != "" || strings.TrimSpace(item.projectID) == "" || item.address == "" {
			continue
		}
		out = append(out, host.ProjectTerminalRow{
			Address:   item.address,
			ProjectID: item.projectID,
			Name:      item.name,
			PresetID:  item.presetID,
			Cwd:       item.cwd,
			Status:    projectTerminalRowStatus(item),
			HCName:    item.hcName,
			On:        item.host,
		})
	}
	return out
}

func (r appProjectTerminalRows) ByAddress(address string) (host.ProjectTerminalRow, bool) {
	item := r.app.terminalByAddress(address)
	if item == nil || item.jijmHost != "" {
		return host.ProjectTerminalRow{}, false
	}
	return host.ProjectTerminalRow{
		Address:   item.address,
		ProjectID: item.projectID,
		Name:      item.name,
		PresetID:  item.presetID,
		Cwd:       item.cwd,
		Status:    projectTerminalRowStatus(item),
		HCName:    item.hcName,
		On:        item.host,
	}, true
}

func (r appProjectTerminalRows) Add(row host.ProjectTerminalRow) {
	a := r.app
	if a.terminalByAddress(row.Address) != nil {
		return
	}
	a.terminals.items = append(a.terminals.items, &terminalItem{
		address:   row.Address,
		name:      row.Name,
		label:     row.Name,
		hcName:    row.HCName,
		host:      row.On,
		projectID: row.ProjectID,
		presetID:  row.PresetID,
		cwd:       row.Cwd,
		phase:     shellIdle,
	})
}

func (r appProjectTerminalRows) Rename(address, name string) {
	a := r.app
	if item := a.terminalByAddress(address); item != nil {
		item.name = name
		a.rememberTerminalName(item)
		return
	}
	a.rememberTerminalName(&terminalItem{address: address, name: name})
}

func (r appProjectTerminalRows) Close(address string) bool {
	a := r.app
	item := a.terminalByAddress(address)
	if item == nil {
		return false
	}
	a.closeShell(item)
	return true
}

func (r appProjectTerminalRows) Forget(address string) {
	r.app.forgetTerminal(address)
}

type appProjectTerminalState struct {
	app *App
}

func (s appProjectTerminalState) Terminal(address string) (hc.Terminal, bool) {
	term, ok := s.app.state.Terminals[address]
	return term, ok
}

func (s appProjectTerminalState) Terminals() []hc.Terminal {
	out := make([]hc.Terminal, 0, len(s.app.state.Terminals))
	for _, term := range s.app.state.Terminals {
		out = append(out, term)
	}
	return out
}
