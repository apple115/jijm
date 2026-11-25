package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jijm/internal/remote"
	"jijm/internal/sshlogs"
)

const remoteSSHCallTimeout = 35 * time.Second

type sshResourcePanel struct {
	project, id, address, port, user, password, fingerprint string
	probedFingerprint                                       string
	dockerContainers                                        string
	source, file, unit, notice, operation                   string
	lines, output, timeout                                  string
	tab                                                     int
	edit, existing, filter, disabled, probing               bool
	dockerEnabled, dockerFilter                             bool
	sources                                                 map[string]sshlogs.Source

	remote            bool
	remoteHostID      string
	remoteLoaded      bool
	remoteLoading     bool
	remoteErr         string
	remoteResources   map[string]sshlogs.Resource
	remoteAuditTarget string
	remoteAuditLoaded bool
	remoteAuditBusy   bool
	remoteAuditErr    string
	remoteAudit       []sshlogs.AuditEntry

	localLoaded      bool
	localLoading     bool
	localErr         string
	localResources   map[string]sshlogs.Resource
	localAuditTarget string
	localAuditLoaded bool
	localAuditBusy   bool
	localAuditErr    string
	localAudit       []sshlogs.AuditEntry
}

type sshResourceViewRow struct {
	id      string
	summary string
}

type sshAuditViewRow struct {
	header  string
	command string
	errText string
}

func sshResourceConfigPath() string {
	if settings := settingsPath(); settings != "" {
		return filepath.Join(filepath.Dir(settings), "ssh-logs.json")
	}
	return ""
}

// SSHResourcesConfigPath implements remote.SSHResourcesBackend.
func (a *App) SSHResourcesConfigPath() string {
	return sshResourceConfigPath()
}

// OnSSHResourcesChanged implements remote.SSHResourcesBackend so chats on this
// host attach the SSH MCP bridge after a remote client saves a resource.
func (a *App) OnSSHResourcesChanged(projectID string) {
	a.submit(func() {
		for _, chat := range a.chats {
			if chat.meta.ProjectID == projectID && !a.chatIsRemote(chat) && !chat.orchSSHLogs {
				a.syncSSHLogsChat(chat)
			}
		}
		if a.sshResources.project == projectID && !a.sshResources.remote {
			a.sshResources.localLoaded = false
			a.sshResources.localErr = ""
			a.loadLocalSSHResources(&a.sshResources)
		}
	})
}

func (a *App) sshResourceRemoteTarget() (remotePanelTarget, bool) {
	chat := a.active()
	if chat == nil || !a.chatIsRemote(chat) {
		return remotePanelTarget{}, false
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok || target.link == nil || target.link.State() != remoteChatOnline {
		return target, false
	}
	return target, true
}

func (f *sshResourcePanel) copyRemoteStateFrom(src *sshResourcePanel) {
	f.copyCachedStateFrom(src)
}

func (f *sshResourcePanel) copyCachedStateFrom(src *sshResourcePanel) {
	f.remote = src.remote
	f.remoteHostID = src.remoteHostID
	f.remoteLoaded = src.remoteLoaded
	f.remoteLoading = src.remoteLoading
	f.remoteErr = src.remoteErr
	f.remoteResources = src.remoteResources
	f.localLoaded = src.localLoaded
	f.localLoading = src.localLoading
	f.localErr = src.localErr
	f.localResources = src.localResources
}

func (f *sshResourcePanel) selectTab(tab int) {
	f.tab = tab
	if tab == 2 {
		if f.remote {
			f.remoteAuditLoaded = false
			f.remoteAuditErr = ""
		} else {
			f.localAuditLoaded = false
			f.localAuditErr = ""
		}
	}
}

func (f *sshResourcePanel) openNewEditor() {
	next := sshResourcePanel{
		project:       f.project,
		port:          "22",
		edit:          true,
		dockerEnabled: true,
		dockerFilter:  true,
		lines:         "200",
		output:        "64",
		timeout:       "15",
		sources:       make(map[string]sshlogs.Source),
	}
	next.copyCachedStateFrom(f)
	*f = next
}

func (f *sshResourcePanel) openEditEditor(id string) {
	resources := f.localResources
	if f.remote {
		resources = f.remoteResources
	}
	resource, ok := resources[id]
	if !ok {
		return
	}
	next := newSSHResourceForm(f.project, id, resource, 0)
	next.copyCachedStateFrom(f)
	*f = next
}

func (f *sshResourcePanel) closeEditor() {
	next := sshResourcePanel{project: f.project}
	next.copyCachedStateFrom(f)
	*f = next
}

func (f *sshResourcePanel) resourceRows() []sshResourceViewRow {
	resources := f.localResources
	if f.remote {
		resources = f.remoteResources
	}
	if len(resources) == 0 {
		return nil
	}
	rows := make([]sshResourceViewRow, 0, len(resources))
	for _, id := range slices.Sorted(maps.Keys(resources)) {
		rows = append(rows, sshResourceViewRow{
			id:      id,
			summary: sshResourceSummary(id, resources[id]),
		})
	}
	return rows
}

func (f *sshResourcePanel) auditRows() []sshAuditViewRow {
	entries := f.localAudit
	if f.remote {
		entries = f.remoteAudit
	}
	if len(entries) == 0 {
		return nil
	}
	rows := make([]sshAuditViewRow, 0, len(entries))
	for _, entry := range entries {
		if f.operation != "" && entry.ID != f.operation {
			continue
		}
		cmd := strings.TrimSpace(entry.Command)
		if cmd == "" {
			cmd = entry.Source
		}
		rows = append(rows, sshAuditViewRow{
			header:  fmt.Sprintf("%s · %s · %dms", entry.Time.Local().Format("01-02 15:04:05"), sshAuditStatusLabel(entry.Status), entry.Duration),
			command: cmd,
			errText: entry.Error,
		})
	}
	return rows
}

func (f *sshResourcePanel) sourceIDs() []string {
	if len(f.sources) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(f.sources))
}

func (f *sshResourcePanel) hasSource(key string) bool {
	if key == "" {
		return false
	}
	_, ok := f.sources[key]
	return ok
}

func (f *sshResourcePanel) removeSource(key string) {
	delete(f.sources, key)
	f.source, f.file, f.unit, f.filter = "", "", "", false
	f.notice = "已从表单移除日志源，请点击保存生效"
}

func (a *App) loadLocalSSHResources(f *sshResourcePanel) {
	if f.localLoading || f.remote {
		return
	}
	project := f.project
	config := sshResourceConfigPath()
	if config == "" {
		f.localLoading = false
		f.localLoaded = true
		f.localErr = "无法定位 host 配置目录"
		f.localResources = nil
		return
	}
	f.localLoading = true
	f.localErr = ""
	go func() {
		resources, err := sshlogs.List(config, project)
		a.submit(func() {
			if f.remote || f.project != project {
				return
			}
			f.localLoading = false
			f.localLoaded = true
			if err != nil {
				f.localErr = err.Error()
				f.localResources = nil
				return
			}
			f.localErr = ""
			f.localResources = resources
		})
	}()
}

func (a *App) loadLocalSSHAudit(f *sshResourcePanel) {
	if f.localAuditBusy || f.remote {
		return
	}
	id := strings.TrimSpace(f.id)
	if id == "" {
		f.localAuditLoaded = true
		f.localAudit = nil
		return
	}
	config := sshResourceConfigPath()
	if config == "" {
		f.localAuditLoaded = true
		f.localAuditErr = "无法定位 host 配置目录"
		f.localAudit = nil
		return
	}
	f.localAuditBusy = true
	f.localAuditErr = ""
	f.localAuditTarget = id
	project := f.project
	auditPath := filepath.Join(filepath.Dir(config), "ssh-logs.audit.jsonl")
	go func() {
		entries, err := sshlogs.Recent(auditPath, project, id)
		a.submit(func() {
			if f.remote || f.project != project || strings.TrimSpace(f.id) != id {
				return
			}
			f.localAuditBusy = false
			f.localAuditLoaded = true
			if err != nil {
				f.localAuditErr = err.Error()
				f.localAudit = nil
				return
			}
			f.localAuditErr = ""
			f.localAudit = entries
		})
	}()
}

func (a *App) loadRemoteSSHResources(f *sshResourcePanel, target remotePanelTarget) {
	if f.remoteLoading {
		return
	}
	f.remoteLoading = true
	f.remoteErr = ""
	project, hostID := f.project, f.remoteHostID
	link := target.link
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteSSHCallTimeout)
		defer cancel()
		var res remote.SSHResourcesListResult
		err := link.Call(ctx, "ssh.list", map[string]any{"project_id": project}, &res)
		a.submit(func() {
			if !f.remote || f.project != project || f.remoteHostID != hostID {
				return
			}
			f.remoteLoading = false
			if err != nil {
				f.remoteErr = err.Error()
				return
			}
			f.remoteLoaded = true
			f.remoteErr = ""
			f.remoteResources = res.Resources
		})
	}()
}

func (a *App) loadRemoteSSHAudit(f *sshResourcePanel, target remotePanelTarget) {
	if f.remoteAuditBusy {
		return
	}
	id := strings.TrimSpace(f.id)
	if id == "" {
		f.remoteAuditLoaded = true
		f.remoteAudit = nil
		return
	}
	f.remoteAuditBusy = true
	f.remoteAuditErr = ""
	f.remoteAuditTarget = id
	project, hostID := f.project, f.remoteHostID
	link := target.link
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteSSHCallTimeout)
		defer cancel()
		var res remote.SSHResourceAuditResult
		err := link.Call(ctx, "ssh.audit", map[string]any{"project_id": project, "target": id}, &res)
		a.submit(func() {
			if !f.remote || f.project != project || f.remoteHostID != hostID || strings.TrimSpace(f.id) != id {
				return
			}
			f.remoteAuditBusy = false
			if err != nil {
				f.remoteAuditErr = err.Error()
				return
			}
			f.remoteAuditLoaded = true
			f.remoteAuditErr = ""
			f.remoteAudit = res.Entries
		})
	}()
}

func sshAuditStatusLabel(status string) string {
	switch status {
	case "success":
		return "成功"
	case "denied":
		return "已拒绝"
	case "timeout":
		return "超时"
	case "canceled":
		return "已取消"
	case "failed":
		return "失败"
	default:
		return status
	}
}

func sshResourceSummary(id string, r sshlogs.Resource) string {
	parts := []string{id}
	if r.Docker.Enabled {
		parts = append(parts, "Docker")
	}
	if len(r.Sources) > 0 {
		parts = append(parts, fmt.Sprintf("%d 日志源", len(r.Sources)))
	}
	if r.Disabled {
		parts = append(parts, "已停用")
	}
	return strings.Join(parts, " · ")
}

func newSSHResourceForm(project, id string, resource sshlogs.Resource, tab int) sshResourcePanel {
	host, port, _ := net.SplitHostPort(resource.Address)
	sources := maps.Clone(resource.Sources)
	if sources == nil {
		sources = make(map[string]sshlogs.Source)
	}
	form := sshResourcePanel{
		project:          project,
		id:               id,
		address:          host,
		port:             port,
		user:             resource.User,
		fingerprint:      resource.Fingerprint,
		dockerEnabled:    resource.Docker.Enabled,
		dockerContainers: strings.Join(resource.Docker.Containers, ", "),
		dockerFilter:     resource.Docker.Filter,
		edit:             true,
		existing:         true,
		disabled:         resource.Disabled,
		tab:              tab,
		lines:            strconv.Itoa(resource.MaxLines),
		output:           strconv.Itoa(resource.MaxOutputKiB),
		timeout:          strconv.Itoa(resource.TimeoutSeconds),
		sources:          sources,
	}
	if ids := slices.Sorted(maps.Keys(sources)); len(ids) > 0 {
		form.pickSource(ids[0])
	}
	return form
}

func (f *sshResourcePanel) pickSource(id string) {
	source := f.sources[id]
	f.source, f.file, f.unit, f.filter = id, source.File, source.Unit, source.Filter
}

func parseContainerPatterns(raw string) []string {
	var patterns []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '\n' || r == ';'
	}) {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}
	return patterns
}

func (a *App) probeSSHResource(f *sshResourcePanel) {
	if f.probing {
		return
	}
	project, id, address, user := f.project, f.id, net.JoinHostPort(strings.TrimSpace(f.address), strings.TrimSpace(f.port)), strings.TrimSpace(f.user)
	if f.remote {
		target, ok := a.sshResourceRemoteTarget()
		if !ok {
			f.notice = "远端 host 未连接"
			return
		}
		f.probing = true
		f.notice = "正在通过远端 host 探测服务器指纹…"
		link := target.link
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var res remote.SSHResourceProbeResult
			err := link.Call(ctx, "ssh.probe", map[string]any{"address": address, "user": user}, &res)
			a.submit(func() {
				if !f.edit || f.project != project || f.id != id {
					return
				}
				f.probing = false
				if err != nil {
					f.notice = err.Error()
					return
				}
				f.probedFingerprint = res.Fingerprint
				f.notice = "请确认服务器指纹：" + res.Fingerprint
			})
		}()
		return
	}
	if a.runCtx == nil {
		return
	}
	f.probing = true
	ctx := a.runCtx
	go func() {
		fingerprint, err := sshlogs.ProbeFingerprint(ctx, address, user)
		a.submit(func() {
			if !f.edit || f.project != project || f.id != id {
				return
			}
			f.probing = false
			if err != nil {
				f.notice = err.Error()
				return
			}
			f.probedFingerprint = fingerprint
			f.notice = "请确认服务器指纹：" + fingerprint
		})
	}()
}

func (a *App) saveSSHResource(f *sshResourcePanel) {
	sources := maps.Clone(f.sources)
	if sources == nil {
		sources = make(map[string]sshlogs.Source)
	}
	if strings.TrimSpace(f.source) != "" {
		sources[strings.TrimSpace(f.source)] = sshlogs.Source{File: strings.TrimSpace(f.file), Unit: strings.TrimSpace(f.unit), Filter: f.filter}
	}
	lines, errLines := strconv.Atoi(strings.TrimSpace(f.lines))
	output, errOutput := strconv.Atoi(strings.TrimSpace(f.output))
	timeout, errTimeout := strconv.Atoi(strings.TrimSpace(f.timeout))
	if errLines != nil || errOutput != nil || errTimeout != nil {
		f.notice = "请输入数字查询限额"
		return
	}
	id := strings.TrimSpace(f.id)
	resource := sshlogs.Resource{
		Target: sshlogs.Target{
			Address:     net.JoinHostPort(strings.TrimSpace(f.address), strings.TrimSpace(f.port)),
			User:        strings.TrimSpace(f.user),
			Fingerprint: strings.TrimSpace(f.fingerprint),
		},
		Sources: sources,
		Docker: sshlogs.DockerPolicy{
			Enabled:    f.dockerEnabled,
			Containers: parseContainerPatterns(f.dockerContainers),
			Filter:     f.dockerFilter,
		},
		Disabled:       f.disabled,
		MaxLines:       lines,
		MaxOutputKiB:   output,
		TimeoutSeconds: timeout,
	}

	if f.remote {
		if f.probing {
			return
		}
		target, ok := a.sshResourceRemoteTarget()
		if !ok {
			f.notice = "远端 host 未连接"
			return
		}
		f.probing = true
		f.notice = "正在保存到远端 host…"
		project, password, link := f.project, f.password, target.link
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), remoteSSHCallTimeout)
			defer cancel()
			err := link.Call(ctx, "ssh.save", map[string]any{
				"project_id": project,
				"id":         id,
				"password":   password,
				"resource":   resource,
			}, nil)
			a.submit(func() {
				if !f.edit || f.project != project || strings.TrimSpace(f.id) != id {
					return
				}
				f.probing = false
				if err != nil {
					f.notice = err.Error()
					return
				}
				f.sources, f.password, f.existing, f.notice = sources, "", true, "已保存到远端 host"
				f.remoteLoaded = false
				if current, ok := a.sshResourceRemoteTarget(); ok {
					a.loadRemoteSSHResources(f, current)
				}
			})
		}()
		return
	}

	config := sshResourceConfigPath()
	if config == "" {
		f.notice = "无法定位 host 配置目录"
		return
	}
	err := sshlogs.Save(config, f.project, id, f.password, resource)
	if err != nil {
		f.notice = err.Error()
		return
	}
	f.sources, f.password, f.existing, f.notice = sources, "", true, "已保存"
	f.localLoaded = false
	f.localAuditLoaded = false
	a.loadLocalSSHResources(f)
	for _, chat := range a.chats {
		if chat.meta.ProjectID == f.project && !a.chatIsRemote(chat) && !chat.orchSSHLogs && !f.disabled {
			a.syncSSHLogsChat(chat)
		}
	}
}

func (a *App) deleteSSHResource(f *sshResourcePanel) {
	id := strings.TrimSpace(f.id)
	if f.remote {
		if f.probing {
			return
		}
		target, ok := a.sshResourceRemoteTarget()
		if !ok {
			f.notice = "远端 host 未连接"
			return
		}
		f.probing = true
		f.notice = "正在删除远端 SSH 资源…"
		project, link := f.project, target.link
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), remoteSSHCallTimeout)
			defer cancel()
			err := link.Call(ctx, "ssh.delete", map[string]any{"project_id": project, "id": id}, nil)
			a.submit(func() {
				if !f.edit || f.project != project || strings.TrimSpace(f.id) != id {
					return
				}
				f.probing = false
				if err != nil {
					f.notice = err.Error()
					return
				}
				next := sshResourcePanel{project: project, remote: true, remoteHostID: f.remoteHostID}
				*f = next
				if current, ok := a.sshResourceRemoteTarget(); ok {
					a.loadRemoteSSHResources(f, current)
				}
			})
		}()
		return
	}

	config := sshResourceConfigPath()
	if config == "" {
		f.notice = "无法定位 host 配置目录"
		return
	}
	if err := sshlogs.Delete(config, f.project, id); err != nil {
		f.notice = err.Error()
		return
	}
	*f = sshResourcePanel{project: f.project}
	a.loadLocalSSHResources(f)
}

func (a *App) syncSSHLogsChat(c *chatState) {
	if ChatRoleOf(c.meta) == ChatRoleBot {
		return
	}
	if c.orch == nil || c.orchSSHLogs || c.orchWorking || c.orchStarting || c.orchActing || c.sending || c.orchQueued > 0 || c.meta.ProjectID == "" || a.chatIsRemote(c) {
		return
	}
	resources, err := sshlogs.List(sshResourceConfigPath(), c.meta.ProjectID)
	if err != nil {
		return
	}
	for _, resource := range resources {
		if resource.Active() {
			a.restartChatOrchestrator(c)
			return
		}
	}
}

func (a *App) testSSHResource(f *sshResourcePanel) {
	if f.probing {
		return
	}
	project, id, source := f.project, strings.TrimSpace(f.id), strings.TrimSpace(f.source)
	if f.remote {
		target, ok := a.sshResourceRemoteTarget()
		if !ok {
			f.notice = "远端 host 未连接"
			return
		}
		f.probing = true
		f.notice = "正在通过远端 host 试读已保存的日志源…"
		link := target.link
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), remoteSSHCallTimeout)
			defer cancel()
			err := link.Call(ctx, "ssh.test_source", map[string]any{"project_id": project, "id": id, "source": source}, nil)
			a.submit(func() {
				if !f.edit || f.project != project || strings.TrimSpace(f.id) != id {
					return
				}
				f.probing = false
				if err != nil {
					f.notice = "试读失败：" + err.Error()
					return
				}
				f.notice = "日志源试读成功"
			})
		}()
		return
	}
	if a.runCtx == nil {
		return
	}
	config, ctx := sshResourceConfigPath(), a.runCtx
	f.probing = true
	f.notice = "正在试读已保存的日志源…"
	go func() {
		err := sshlogs.TestSource(ctx, config, project, id, source)
		a.submit(func() {
			if !f.edit || f.project != project || strings.TrimSpace(f.id) != id {
				return
			}
			f.probing = false
			f.localAuditLoaded = false
			if err != nil {
				f.notice = "试读失败：" + err.Error()
				return
			}
			f.notice = "日志源试读成功"
		})
	}()
}

func formatDockerTestNotice(containers []sshlogs.Container) string {
	if len(containers) == 0 {
		return "Docker 连接成功，当前无匹配容器"
	}
	names := make([]string, 0, min(5, len(containers)))
	for i := 0; i < len(containers) && i < 5; i++ {
		names = append(names, containers[i].Name)
	}
	suffix := ""
	if len(containers) > 5 {
		suffix = "…"
	}
	return fmt.Sprintf("Docker 连接成功，共 %d 个容器：%s%s", len(containers), strings.Join(names, ", "), suffix)
}

func (a *App) testSSHDocker(f *sshResourcePanel) {
	if f.probing {
		return
	}
	project, id := f.project, strings.TrimSpace(f.id)
	if f.remote {
		target, ok := a.sshResourceRemoteTarget()
		if !ok {
			f.notice = "远端 host 未连接"
			return
		}
		f.probing = true
		f.notice = "正在通过远端 host 测试已保存的 Docker（docker ps -a）…"
		link := target.link
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), remoteSSHCallTimeout)
			defer cancel()
			var res remote.SSHResourceTestDockerResult
			err := link.Call(ctx, "ssh.test_docker", map[string]any{"project_id": project, "id": id}, &res)
			a.submit(func() {
				if !f.edit || f.project != project || strings.TrimSpace(f.id) != id {
					return
				}
				f.probing = false
				if err != nil {
					f.notice = "Docker 测试失败：" + err.Error()
					return
				}
				f.notice = formatDockerTestNotice(res.Containers)
			})
		}()
		return
	}
	if a.runCtx == nil {
		return
	}
	config, ctx := sshResourceConfigPath(), a.runCtx
	f.probing = true
	f.notice = "正在测试已保存的 Docker（docker ps -a）…"
	go func() {
		containers, err := sshlogs.TestDocker(ctx, config, project, id)
		a.submit(func() {
			if !f.edit || f.project != project || strings.TrimSpace(f.id) != id {
				return
			}
			f.probing = false
			f.localAuditLoaded = false
			if err != nil {
				f.notice = "Docker 测试失败：" + err.Error()
				return
			}
			f.notice = formatDockerTestNotice(containers)
		})
	}()
}

func (a *App) showSSHOperation(item ChatItem) {
	chat := a.active()
	if chat == nil || chat.meta.ProjectID == "" {
		return
	}
	target, ok := chatToolInputString(item, "target")
	if !ok {
		return
	}
	var result struct {
		OperationID string `json:"operation_id"`
	}
	summary := strings.TrimSpace(item.ToolSummary)
	if json.Unmarshal([]byte(summary), &result) != nil {
		if part, found := strings.CutPrefix(summary, `{"operation_id":"`); found {
			result.OperationID, _, _ = strings.Cut(part, `"`)
		} else {
			result.OperationID, _, _ = strings.Cut(summary, ":")
		}
	}
	project := chat.meta.ProjectID
	if a.chatIsRemote(chat) {
		form := sshResourcePanel{
			project:      project,
			id:           target,
			edit:         true,
			existing:     true,
			tab:          2,
			remote:       true,
			remoteHostID: strings.TrimSpace(chat.meta.HostID),
		}
		if res, exists := a.sshResources.remoteResources[target]; exists {
			form = newSSHResourceForm(project, target, res, 2)
			form.copyCachedStateFrom(&a.sshResources)
		}
		if id := result.OperationID; len(id) == 36 && strings.HasPrefix(id, "ssh-") {
			form.operation = id
		}
		a.sshResources = form
		a.showInspectorTab(inspectorSSHResources)
		return
	}
	if a.sshResources.localLoaded && !a.sshResources.remote && a.sshResources.project == project {
		if resource, exists := a.sshResources.localResources[target]; exists {
			form := newSSHResourceForm(project, target, resource, 2)
			form.copyCachedStateFrom(&a.sshResources)
			if id := result.OperationID; len(id) == 36 && strings.HasPrefix(id, "ssh-") {
				form.operation = id
			}
			a.sshResources = form
			a.showInspectorTab(inspectorSSHResources)
			return
		}
	}
	config := sshResourceConfigPath()
	if config == "" {
		a.notify("该 SSH 资源已不可用", true)
		return
	}
	opID := result.OperationID
	go func() {
		resources, err := sshlogs.List(config, project)
		a.submit(func() {
			active := a.active()
			if active == nil || a.chatIsRemote(active) || active.meta.ProjectID != project {
				return
			}
			resource, exists := resources[target]
			if err != nil || !exists {
				a.notify("该 SSH 资源已不可用", true)
				return
			}
			form := newSSHResourceForm(project, target, resource, 2)
			form.localLoaded = true
			form.localResources = resources
			if len(opID) == 36 && strings.HasPrefix(opID, "ssh-") {
				form.operation = opID
			}
			a.sshResources = form
			a.showInspectorTab(inspectorSSHResources)
		})
	}()
}
