package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/hc"
	"jijm/internal/host"
)

const (
	projectTerminalReadDefaultLines = 120
	projectTerminalReadMaxLines     = 500
	projectTerminalReadMaxBytes     = 32 << 10
	projectTerminalLaunchDelay      = 180 * time.Millisecond
)

// TerminalPreset is a user-configured quick-launch command (e.g. "agy") synced
// across paired devices via doc.Workspace.
type TerminalPreset struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Command      string            `json:"command"`
	HostCommands map[string]string `json:"host_commands,omitempty"`
	CreatedAt    int64             `json:"created_at,omitempty"`
}

// ResolveCommand returns the command to execute for hostID, falling back to
// the preset's default Command when no host-specific override is configured.
func (p TerminalPreset) ResolveCommand(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID != "" && len(p.HostCommands) > 0 {
		if override := strings.TrimSpace(p.HostCommands[hostID]); override != "" {
			return override
		}
	}
	return strings.TrimSpace(p.Command)
}

func newTerminalPresetID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "tp-" + hex.EncodeToString(b[:])
}

type localTerminalPresetUpsert struct {
	ID           string            `json:"id"`
	Name         *string           `json:"name,omitempty"`
	Command      *string           `json:"command,omitempty"`
	HostCommands map[string]string `json:"host_commands"`
	CreatedAt    *int64            `json:"created_at,omitempty"`
}

type localTerminalPresetDelete struct {
	ID string `json:"id"`
}

// TerminalPresets returns every non-deleted preset in the workspace document,
// ordered by creation time then name.
func (s *localDocsService) TerminalPresets() []TerminalPreset {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace == nil {
		return nil
	}
	out := make([]TerminalPreset, 0, len(s.workspace.TerminalPresets))
	for id, row := range s.workspace.TerminalPresets {
		if row == nil || row.Deleted {
			continue
		}
		var hcMap map[string]string
		if len(row.HostCommands) > 0 {
			hcMap = make(map[string]string, len(row.HostCommands))
			for k, v := range row.HostCommands {
				hcMap[k] = v
			}
		}
		out = append(out, TerminalPreset{
			ID:           id,
			Name:         row.Name,
			Command:      row.Command,
			HostCommands: hcMap,
			CreatedAt:    row.CreatedAt,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// UpsertTerminalPreset writes a terminal_preset.upsert op into doc.Workspace.
func (s *localDocsService) UpsertTerminalPreset(p TerminalPreset) error {
	if s == nil {
		return errors.New("app: local docs unavailable")
	}
	p.ID = strings.TrimSpace(p.ID)
	if p.ID == "" {
		p.ID = newTerminalPresetID()
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Command = strings.TrimSpace(p.Command)
	if p.Name == "" || p.Command == "" {
		return errors.New("app: terminal preset requires name and command")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errLocalDocsClosed
	}
	name := p.Name
	cmd := p.Command
	hcMap := make(map[string]string, len(p.HostCommands))
	for k, v := range p.HostCommands {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			hcMap[k] = v
		}
	}
	payload := localTerminalPresetUpsert{
		ID:           p.ID,
		Name:         &name,
		Command:      &cmd,
		HostCommands: hcMap,
	}
	if existing := s.workspace.TerminalPresets[p.ID]; existing == nil || existing.CreatedAt == 0 {
		now := p.CreatedAt
		if now == 0 {
			now = time.Now().UnixMilli()
		}
		payload.CreatedAt = &now
	}
	err := s.appendWorkspaceOpLocked("terminal_preset.upsert", payload)
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}

// DeleteTerminalPreset writes a terminal_preset.delete tombstone for id.
func (s *localDocsService) DeleteTerminalPreset(id string) error {
	if s == nil {
		return errors.New("app: local docs unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("app: terminal preset id is empty")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errLocalDocsClosed
	}
	err := s.appendWorkspaceOpLocked("terminal_preset.delete", localTerminalPresetDelete{ID: id})
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}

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

// hostProjectTerminalsBackend implements host.ProjectTerminalsBackend on the
// local desktop app and headless jijm-host.
type hostProjectTerminalsBackend struct {
	app *App
}

func (b hostProjectTerminalsBackend) terminalStatus(term hc.Terminal) string {
	state := strings.ToLower(strings.TrimSpace(term.State))
	if state == "" {
		return "running"
	}
	return state
}

func (b hostProjectTerminalsBackend) verifyProjectTerminal(projectID, address string) (hc.Terminal, error) {
	a := b.app
	if a == nil {
		return hc.Terminal{}, host.ErrNotReady
	}
	projectID = strings.TrimSpace(projectID)
	address = strings.TrimSpace(address)
	if projectID == "" || address == "" {
		return hc.Terminal{}, host.ErrUnknownProject
	}
	type result struct {
		term hc.Terminal
		ok   bool
	}
	ch := make(chan result, 1)
	a.submit(func() {
		if t, ok := a.state.Terminals[address]; ok && strings.TrimSpace(t.Labels[terminalProjectLabel]) == projectID {
			ch <- result{term: t, ok: true}
			return
		}
		for _, it := range a.terminals.items {
			if it != nil && it.jijmHost == "" && it.address == address && strings.TrimSpace(it.projectID) == projectID {
				ch <- result{term: hc.Terminal{
					Address: it.address,
					Cwd:     it.cwd,
					Labels: map[string]string{
						terminalProjectLabel: it.projectID,
						terminalPresetLabel:  it.presetID,
						terminalNameLabel:    it.name,
					},
				}, ok: true}
				return
			}
		}
		ch <- result{}
	})
	res := <-ch
	if !res.ok {
		return hc.Terminal{}, fmt.Errorf("%w: terminal %q not in project %q", host.ErrUnknownProject, address, projectID)
	}
	return res.term, nil
}

func (b hostProjectTerminalsBackend) ListProjectTerminals(_ context.Context, project host.ProjectRef) ([]host.ProjectTerminalInfo, error) {
	a := b.app
	if a == nil {
		return nil, host.ErrNotReady
	}
	pid := strings.TrimSpace(project.ProjectID)
	if pid == "" {
		return nil, host.ErrUnknownProject
	}
	ch := make(chan []host.ProjectTerminalInfo, 1)
	a.submit(func() {
		seen := make(map[string]bool)
		var out []host.ProjectTerminalInfo
		for _, it := range a.terminals.items {
			if it == nil || it.jijmHost != "" || strings.TrimSpace(it.projectID) != pid || it.address == "" {
				continue
			}
			seen[it.address] = true
			status := "running"
			switch it.phase {
			case shellExited:
				status = "exited"
			case shellStarting:
				status = "starting"
			case shellFailed:
				status = "failed"
			}
			if t, ok := a.state.Terminals[it.address]; ok && strings.TrimSpace(t.State) != "" {
				status = b.terminalStatus(t)
			}
			out = append(out, host.ProjectTerminalInfo{
				Address:   it.address,
				ProjectID: pid,
				Name:      it.name,
				PresetID:  it.presetID,
				Status:    status,
				Cwd:       it.cwd,
			})
		}
		for _, t := range a.orderedTerminals() {
			if strings.TrimSpace(t.Labels[terminalProjectLabel]) != pid || seen[t.Address] {
				continue
			}
			label := strings.TrimSpace(t.Labels[terminalNameLabel])
			if label == "" {
				label = t.Address
			}
			out = append(out, host.ProjectTerminalInfo{
				Address:   t.Address,
				ProjectID: pid,
				Name:      a.savedTerminalName(t.Address, label),
				PresetID:  strings.TrimSpace(t.Labels[terminalPresetLabel]),
				Status:    b.terminalStatus(t),
				Cwd:       t.Cwd,
			})
		}
		ch <- out
	})
	return <-ch, nil
}

func (b hostProjectTerminalsBackend) CreateProjectTerminal(ctx context.Context, project host.ProjectRef, req host.CreateProjectTerminalReq) (host.ProjectTerminalInfo, error) {
	a := b.app
	if a == nil || a.hc == nil {
		return host.ProjectTerminalInfo{}, host.ErrNotReady
	}
	pid := strings.TrimSpace(project.ProjectID)
	if pid == "" {
		return host.ProjectTerminalInfo{}, host.ErrUnknownProject
	}
	type projInfo struct {
		proj   Project
		ok     bool
		name   string
		hcName string
	}
	ch := make(chan projInfo, 1)
	a.submit(func() {
		p, ok := a.projectByID(pid)
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = a.nextTerminalName()
		}
		ch <- projInfo{proj: p, ok: ok, name: name, hcName: a.nextTerminalHcName()}
	})
	info := <-ch
	if !info.ok {
		return host.ProjectTerminalInfo{}, host.ErrUnknownProject
	}
	cwd := strings.TrimSpace(info.proj.Path)
	on := strings.TrimSpace(info.proj.Machine)
	if on == "local" {
		on = ""
	}
	argv := shellArgv()
	if on != "" {
		argv = remoteShellArgv()
	}
	labels := map[string]string{
		terminalLabel:        "1",
		terminalNameLabel:    info.name,
		terminalHCNameLabel:  info.hcName,
		terminalProjectLabel: pid,
	}
	if presetID := strings.TrimSpace(req.PresetID); presetID != "" {
		labels[terminalPresetLabel] = presetID
	}
	runRes, err := a.hc.Run(ctx, hc.RunSpec{
		Argv:     argv,
		Cwd:      cwd,
		On:       on,
		Name:     info.hcName,
		Labels:   labels,
		NoParent: true,
	})
	if err != nil {
		return host.ProjectTerminalInfo{}, err
	}
	if cmd := strings.TrimSpace(req.Command); cmd != "" {
		go a.sendTerminalLaunchCommand(runRes.Address, cmd)
	}
	a.submit(func() {
		if a.terminalByAddress(runRes.Address) == nil {
			a.terminals.items = append(a.terminals.items, &terminalItem{
				address:   runRes.Address,
				name:      info.name,
				label:     info.name,
				hcName:    info.hcName,
				host:      on,
				projectID: pid,
				presetID:  strings.TrimSpace(req.PresetID),
				cwd:       cwd,
				phase:     shellIdle,
			})
		}
	})
	return host.ProjectTerminalInfo{
		Address:   runRes.Address,
		ProjectID: pid,
		Name:      info.name,
		PresetID:  strings.TrimSpace(req.PresetID),
		Status:    "running",
		Cwd:       cwd,
	}, nil
}

func (b hostProjectTerminalsBackend) ReadProjectTerminal(ctx context.Context, project host.ProjectRef, address string, lines int) (host.ProjectTerminalReadResult, error) {
	a := b.app
	if a == nil || a.hc == nil {
		return host.ProjectTerminalReadResult{}, host.ErrNotReady
	}
	if _, err := b.verifyProjectTerminal(project.ProjectID, address); err != nil {
		return host.ProjectTerminalReadResult{}, err
	}
	if lines <= 0 {
		lines = projectTerminalReadDefaultLines
	}
	if lines > projectTerminalReadMaxLines {
		lines = projectTerminalReadMaxLines
	}
	readRes, err := a.hc.Read(ctx, address, lines)
	if err != nil {
		return host.ProjectTerminalReadResult{}, err
	}
	text := readRes.Text
	truncated := false
	if len(text) > projectTerminalReadMaxBytes {
		// Keep the tail (most recent output) within the byte cap on a valid UTF-8 boundary.
		start := len(text) - projectTerminalReadMaxBytes
		for start < len(text) && !utf8.RuneStart(text[start]) {
			start++
		}
		text = text[start:]
		truncated = true
	}
	return host.ProjectTerminalReadResult{
		Address:   address,
		Text:      text,
		Truncated: truncated,
	}, nil
}

func (b hostProjectTerminalsBackend) SendProjectTerminal(ctx context.Context, project host.ProjectRef, req host.ProjectTerminalSendReq) error {
	a := b.app
	if a == nil || a.hc == nil {
		return host.ErrNotReady
	}
	if _, err := b.verifyProjectTerminal(project.ProjectID, req.Address); err != nil {
		return err
	}
	if req.Text != "" {
		// Explicit human input from mobile: force=true so interactive TUI
		// prompts (e.g. agy confirmations) are not rejected as "blocked".
		if _, err := a.hc.Send(ctx, req.Address, req.Text, true); err != nil {
			return err
		}
	}
	if len(req.Keys) > 0 {
		if _, err := a.hc.Keys(ctx, req.Address, req.Keys...); err != nil {
			return err
		}
	}
	return nil
}

func (b hostProjectTerminalsBackend) RenameProjectTerminal(_ context.Context, project host.ProjectRef, address, name string) error {
	a := b.app
	if a == nil {
		return host.ErrNotReady
	}
	if _, err := b.verifyProjectTerminal(project.ProjectID, address); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("name required")
	}
	done := make(chan struct{})
	a.submit(func() {
		defer close(done)
		if item := a.terminalByAddress(address); item != nil {
			item.name = name
			a.rememberTerminalName(item)
			return
		}
		a.rememberTerminalName(&terminalItem{address: address, name: name})
	})
	<-done
	return nil
}

func (b hostProjectTerminalsBackend) CloseProjectTerminal(ctx context.Context, project host.ProjectRef, address string) error {
	a := b.app
	if a == nil || a.hc == nil {
		return host.ErrNotReady
	}
	if _, err := b.verifyProjectTerminal(project.ProjectID, address); err != nil {
		return err
	}
	done := make(chan struct{})
	a.submit(func() {
		defer close(done)
		if item := a.terminalByAddress(address); item != nil {
			a.closeShell(item)
			return
		}
		a.forgetTerminal(address)
	})
	<-done
	return nil
}
