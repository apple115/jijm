package app

import (
	"encoding/json"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/sshlogs"
)

type sshResourcePanel struct {
	project, id, address, port, user, password, fingerprint string
	source, file, unit, notice, operation                   string
	lines, output, timeout                                  string
	tab                                                     int
	edit, filter, disabled, probing                         bool
	sources                                                 map[string]sshlogs.Source
}

func sshResourceConfigPath() string {
	if settings := settingsPath(); settings != "" {
		return filepath.Join(filepath.Dir(settings), "ssh-logs.json")
	}
	return ""
}

func (a *App) sshResourceView(c *ui.Context) {
	chat := a.active()
	if chat == nil || chat.meta.ProjectID == "" {
		return
	}
	if a.chatIsRemote(chat) {
		ui.Text(c, "服务器资源由执行会话的 host 管理。").FillWidth()
		return
	}
	project := chat.meta.ProjectID
	if a.sshResources.project != project {
		a.sshResources = sshResourcePanel{project: project}
	}
	form := &a.sshResources
	ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
			ui.Text(c, "服务器资源").FontWeight(600)
			if form.edit {
				a.sshResourceEditor(c, form)
				return
			}
			config := sshResourceConfigPath()
			if config == "" {
				ui.Text(c, "无法定位 host 配置目录")
				return
			}
			resources, err := sshlogs.List(config, project)
			if err != nil {
				ui.Text(c, err.Error()).FillWidth()
				return
			}
			for _, id := range slices.Sorted(maps.Keys(resources)) {
				resource := resources[id]
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					name := id
					if resource.Disabled {
						name += " · 已停用"
					}
					ui.Text(c, name).Grow(1)
					sshResourceButton(c, "编辑", "edit SSH resource", func() {
						host, port, _ := net.SplitHostPort(resource.Address)
						*form = sshResourcePanel{project: project, id: id, address: host, port: port, user: resource.User, fingerprint: resource.Fingerprint, edit: true, disabled: resource.Disabled, lines: strconv.Itoa(resource.MaxLines), output: strconv.Itoa(resource.MaxOutputKiB), timeout: strconv.Itoa(resource.TimeoutSeconds), sources: resource.Sources}
						if ids := slices.Sorted(maps.Keys(resource.Sources)); len(ids) > 0 {
							form.pickSource(ids[0])
						}
					})
				})
			}
			sshResourceButton(c, "添加 SSH 服务器", "add SSH resource", func() {
				*form = sshResourcePanel{project: project, port: "22", edit: true, disabled: true, lines: "200", output: "64", timeout: "15", sources: make(map[string]sshlogs.Source)}
			})
		})
	})
}

func (f *sshResourcePanel) pickSource(id string) {
	source := f.sources[id]
	f.source, f.file, f.unit, f.filter = id, source.File, source.Unit, source.Filter
}

func sshResourceField(c *ui.Context, label string, value *string, password bool) {
	ui.Text(c, label).TextColor(c.Theme().TextMuted)
	node := ui.TextInput(c, value).Label(label).FillWidth().Height(28).BorderWidth(.5)
	if password {
		node.Password()
	}
}

func (a *App) sshResourceEditor(c *ui.Context, f *sshResourcePanel) {
	ui.Row(c).FillWidth().Gap(4).Children(func() {
		for i, label := range []string{"连接", "操作限制", "操作记录"} {
			sshResourceButton(c, label, label, func() { f.tab = i })
		}
	})
	switch f.tab {
	case 0:
		sshResourceField(c, "服务器别名", &f.id, false)
		sshResourceField(c, "地址", &f.address, false)
		sshResourceField(c, "端口", &f.port, false)
		sshResourceField(c, "用户名", &f.user, false)
		sshResourceField(c, "密码（留空保留原密码）", &f.password, true)
		sshResourceField(c, "已确认的 SHA256 指纹", &f.fingerprint, false)
		sshResourceButton(c, "查看服务器指纹", "probe SSH fingerprint", func() { a.probeSSHResource(f) })
	case 1:
		if len(f.sources) > 0 {
			ui.Text(c, "已登记日志源").TextColor(c.Theme().TextMuted)
		}
		for _, id := range slices.Sorted(maps.Keys(f.sources)) {
			sshResourceButton(c, id, "edit log source "+id, func() { f.pickSource(id) })
		}
		sshResourceField(c, "日志源别名", &f.source, false)
		sshResourceField(c, "日志文件绝对路径", &f.file, false)
		sshResourceField(c, "systemd 服务名（与文件二选一）", &f.unit, false)
		filter := "关键词过滤：关闭"
		if f.filter {
			filter = "关键词过滤：开启"
		}
		sshResourceButton(c, filter, "toggle keyword filter", func() { f.filter = !f.filter })
		sshResourceField(c, "最多读取行数（0 使用默认值）", &f.lines, false)
		sshResourceField(c, "最大输出 KiB（0 使用默认值）", &f.output, false)
		sshResourceField(c, "超时秒数（0 使用默认值）", &f.timeout, false)
		sshResourceButton(c, "试读已保存的日志源", "test SSH log source", func() { a.testSSHResource(f) })

		status := "资源：启用"
		if f.disabled {
			status = "资源：停用"
		}
		sshResourceButton(c, status, "toggle SSH resource", func() { f.disabled = !f.disabled })
	case 2:
		entries, err := sshlogs.Recent(filepath.Join(filepath.Dir(sshResourceConfigPath()), "ssh-logs.audit.jsonl"), f.project, f.id)
		if err != nil {
			ui.Text(c, err.Error()).FillWidth()
		}
		if len(entries) == 0 {
			ui.Text(c, "还没有查询记录").TextColor(c.Theme().TextMuted)
		}
		for _, entry := range entries {
			if f.operation != "" && entry.ID != f.operation {
				continue
			}
			ui.Text(c, entry.Time.Local().Format("01-02 15:04:05")+" · "+entry.Source+" · "+entry.Status).FillWidth()
			ui.Text(c, entry.ID).TextColor(c.Theme().TextMuted).FillWidth()
		}
	}
	if f.notice != "" {
		ui.Text(c, f.notice).FillWidth()
	}
	ui.Row(c).FillWidth().Gap(6).Children(func() {
		sshResourceButton(c, "返回", "back to SSH resources", func() { *f = sshResourcePanel{project: f.project} })
		if f.tab == 2 && f.operation != "" {
			sshResourceButton(c, "全部记录", "show all SSH operations", func() { f.operation = "" })
		}
		if f.tab != 2 {
			sshResourceButton(c, "保存", "save SSH resource", func() { a.saveSSHResource(f) })
		}
	})
}

func (a *App) probeSSHResource(f *sshResourcePanel) {
	if f.probing || a.runCtx == nil {
		return
	}
	f.probing = true
	project, id, address, user := f.project, f.id, net.JoinHostPort(strings.TrimSpace(f.address), strings.TrimSpace(f.port)), strings.TrimSpace(f.user)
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
			f.notice = "请与运维确认后填入指纹：" + fingerprint
		})
	}()
}

func (a *App) saveSSHResource(f *sshResourcePanel) {
	config := sshResourceConfigPath()
	if config == "" {
		f.notice = "无法定位 host 配置目录"
		return
	}
	sources := maps.Clone(f.sources)
	if f.source != "" {
		sources[strings.TrimSpace(f.source)] = sshlogs.Source{File: strings.TrimSpace(f.file), Unit: strings.TrimSpace(f.unit), Filter: f.filter}
	}
	lines, errLines := strconv.Atoi(f.lines)
	output, errOutput := strconv.Atoi(f.output)
	timeout, errTimeout := strconv.Atoi(f.timeout)
	if errLines != nil || errOutput != nil || errTimeout != nil {
		f.notice = "请输入数字查询限额"
		return
	}

	err := sshlogs.Save(config, f.project, strings.TrimSpace(f.id), f.password, sshlogs.Resource{
		Target:  sshlogs.Target{Address: net.JoinHostPort(strings.TrimSpace(f.address), strings.TrimSpace(f.port)), User: strings.TrimSpace(f.user), Fingerprint: strings.TrimSpace(f.fingerprint)},
		Sources: sources, Disabled: f.disabled, MaxLines: lines, MaxOutputKiB: output, TimeoutSeconds: timeout,
	})
	if err != nil {
		f.notice = err.Error()
		return
	}
	f.sources, f.password, f.notice = sources, "", "已保存"
	for _, chat := range a.chats {
		if chat.meta.ProjectID == f.project && !a.chatIsRemote(chat) && !chat.orchSSHLogs && !f.disabled {
			a.syncSSHLogsChat(chat)
		}
	}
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
		if !resource.Disabled && len(resource.Sources) > 0 {
			a.restartChatOrchestrator(c)
			return
		}
	}
}

func sshResourceButton(c *ui.Context, text, label string, action func()) {
	actionButton(c, actionNeutral, text, label, "", false, action)
}

func (a *App) testSSHResource(f *sshResourcePanel) {
	if f.probing || a.runCtx == nil {
		return
	}
	config, project, id, source, ctx := sshResourceConfigPath(), f.project, strings.TrimSpace(f.id), strings.TrimSpace(f.source), a.runCtx
	f.probing = true
	f.notice = "正在试读已保存的日志源…"
	go func() {
		err := sshlogs.TestSource(ctx, config, project, id, source)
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
}

func (a *App) showSSHOperation(item ChatItem) {
	chat := a.active()
	if chat == nil || chat.meta.ProjectID == "" || a.chatIsRemote(chat) {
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
	resources, err := sshlogs.List(sshResourceConfigPath(), project)
	resource, exists := resources[target]
	if err != nil || !exists {
		a.notify("该 SSH 资源已不可用", true)
		return
	}
	host, port, _ := net.SplitHostPort(resource.Address)
	form := sshResourcePanel{project: project, id: target, address: host, port: port, user: resource.User, fingerprint: resource.Fingerprint, edit: true, disabled: resource.Disabled, tab: 2, sources: resource.Sources, lines: strconv.Itoa(resource.MaxLines), output: strconv.Itoa(resource.MaxOutputKiB), timeout: strconv.Itoa(resource.TimeoutSeconds)}
	if ids := slices.Sorted(maps.Keys(resource.Sources)); len(ids) > 0 {
		form.pickSource(ids[0])
	}
	if id := result.OperationID; len(id) == 36 && strings.HasPrefix(id, "ssh-") {
		form.operation = id
	}
	a.sshResources = form
	a.showInspectorTab(inspectorSSHResources)
}
