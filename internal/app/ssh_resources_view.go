package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *App) sshResourceView(c *ui.Context) {
	chat := a.active()
	if chat == nil || chat.meta.ProjectID == "" {
		ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
			ui.Text(c, "SSH 资源").FontWeight(600)
			ui.Text(c, "当前会话未绑定项目，无法管理项目 SSH 资源。").TextColor(c.Theme().TextMuted).FillWidth()
		})
		return
	}
	project := chat.meta.ProjectID
	isRemote := a.chatIsRemote(chat)
	hostID := strings.TrimSpace(chat.meta.HostID)
	if !isRemote {
		hostID = ""
	}
	if a.sshResources.project != project || a.sshResources.remote != isRemote || a.sshResources.remoteHostID != hostID {
		a.sshResources = sshResourcePanel{project: project, remote: isRemote, remoteHostID: hostID}
	}
	form := &a.sshResources

	if isRemote {
		target, online := a.sshResourceRemoteTarget()
		if !online {
			hostLabel := a.remoteChatHostLabel(chat)
			if hostLabel == "" {
				hostLabel = hostID
			}
			msg := fmt.Sprintf("远端 host（%s）离线，无法管理 SSH 资源。", hostLabel)
			if a.remoteChatHealth().Connecting() {
				msg = fmt.Sprintf("正在连接远端 host（%s）…", hostLabel)
			}
			ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
				ui.Text(c, "SSH 资源").FontWeight(600)
				ui.Text(c, msg).TextColor(c.Theme().TextMuted).FillWidth()
			})
			return
		}
		if !form.remoteLoaded && !form.remoteLoading && form.remoteErr == "" {
			a.loadRemoteSSHResources(form, target)
		}
	} else if !form.localLoaded && !form.localLoading && form.localErr == "" {
		a.loadLocalSSHResources(form)
	}

	ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Padding(12).Children(func() {
			title := "SSH 资源"
			if isRemote {
				if label := a.remoteChatHostLabel(chat); label != "" {
					title = "SSH 资源 · " + label
				}
			}
			ui.Text(c, title).FontWeight(600)
			if form.edit {
				a.sshResourceEditor(c, form)
				return
			}
			if isRemote {
				if form.remoteLoading {
					ui.Text(c, "正在加载远端 SSH 资源…").TextColor(c.Theme().TextMuted).FillWidth()
					return
				}
				if form.remoteErr != "" {
					ui.Text(c, form.remoteErr).FillWidth()
					sshResourceButton(c, "重试", "retry load SSH resources", func() {
						if target, ok := a.sshResourceRemoteTarget(); ok {
							a.loadRemoteSSHResources(form, target)
						}
					})
					return
				}
			} else {
				if form.localLoading {
					ui.Text(c, "正在加载 SSH 资源…").TextColor(c.Theme().TextMuted).FillWidth()
					return
				}
				if form.localErr != "" {
					ui.Text(c, form.localErr).FillWidth()
					sshResourceButton(c, "重试", "retry load SSH resources", func() {
						form.localLoaded = false
						form.localErr = ""
						a.loadLocalSSHResources(form)
					})
					return
				}
			}
			rows := form.resourceRows()
			if len(rows) == 0 {
				ui.Text(c, "尚未配置 SSH 服务器。添加后 AI 可按操作限制只读排查远端 Docker 或日志。").TextColor(c.Theme().TextMuted).FillWidth()
			}
			for _, row := range rows {
				row := row
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, row.summary).Grow(1)
					sshResourceButton(c, "编辑", "edit SSH resource", func() {
						form.openEditEditor(row.id)
					})
				})
			}
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				sshResourceButton(c, "添加 SSH 服务器", "add SSH resource", func() {
					form.openNewEditor()
				})
				if isRemote {
					sshResourceButton(c, "刷新", "refresh SSH resources", func() {
						if target, ok := a.sshResourceRemoteTarget(); ok {
							a.loadRemoteSSHResources(form, target)
						}
					})
				} else {
					sshResourceButton(c, "刷新", "refresh SSH resources", func() {
						form.localLoaded = false
						form.localErr = ""
						a.loadLocalSSHResources(form)
					})
				}
			})
		})
	})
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
			sshResourceButton(c, label, label, func() {
				f.selectTab(i)
			})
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
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			sshResourceButton(c, "查看服务器指纹", "probe SSH fingerprint", func() { a.probeSSHResource(f) })
			if f.probedFingerprint != "" && f.probedFingerprint != strings.TrimSpace(f.fingerprint) {
				sshResourceButton(c, "确认并填入指纹", "apply probed fingerprint", func() {
					f.fingerprint = f.probedFingerprint
					f.notice = "已填入指纹，保存后生效"
				})
			}
		})
	case 1:
		ui.Text(c, "Docker 只读排查").FontWeight(600)
		dockerStatus := "Docker（ps -a / logs）：关闭"
		if f.dockerEnabled {
			dockerStatus = "Docker（ps -a / logs）：开启"
		}
		sshResourceButton(c, dockerStatus, "toggle docker access", func() { f.dockerEnabled = !f.dockerEnabled })
		if f.dockerEnabled {
			sshResourceField(c, "允许的容器（逗号分隔，支持前缀*，留空允许全部）", &f.dockerContainers, false)
			dockerFilter := "Docker 日志关键词过滤：关闭"
			if f.dockerFilter {
				dockerFilter = "Docker 日志关键词过滤：开启"
			}
			sshResourceButton(c, dockerFilter, "toggle docker keyword filter", func() { f.dockerFilter = !f.dockerFilter })
			sshResourceButton(c, "测试已保存的 Docker（ps -a）", "test docker ps", func() { a.testSSHDocker(f) })
		}

		ui.Text(c, "文件 / systemd 日志源（可选）").FontWeight(600)
		if sourceIDs := f.sourceIDs(); len(sourceIDs) > 0 {
			ui.Text(c, "已登记日志源").TextColor(c.Theme().TextMuted)
			for _, id := range sourceIDs {
				id := id
				sshResourceButton(c, id, "edit log source "+id, func() { f.pickSource(id) })
			}
		}
		sshResourceField(c, "日志源别名", &f.source, false)
		sshResourceField(c, "日志文件绝对路径", &f.file, false)
		sshResourceField(c, "systemd 服务名（与文件二选一）", &f.unit, false)
		filter := "日志源关键词过滤：关闭"
		if f.filter {
			filter = "日志源关键词过滤：开启"
		}
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			sshResourceButton(c, filter, "toggle keyword filter", func() { f.filter = !f.filter })
			if key := strings.TrimSpace(f.source); f.hasSource(key) {
				sshResourceButton(c, "移除该日志源", "remove log source", func() {
					f.removeSource(key)
				})
			}
		})
		if strings.TrimSpace(f.source) != "" {
			sshResourceButton(c, "试读已保存的日志源", "test SSH log source", func() { a.testSSHResource(f) })
		}

		ui.Text(c, "查询限额与状态").FontWeight(600)
		sshResourceField(c, "最多读取行数（0 默认 200，上限 10000）", &f.lines, false)
		sshResourceField(c, "最大输出 KiB（0 默认 64，上限 256）", &f.output, false)
		sshResourceField(c, "超时秒数（0 默认 15，上限 30）", &f.timeout, false)

		status := "资源：启用"
		if f.disabled {
			status = "资源：停用"
		}
		sshResourceButton(c, status, "toggle SSH resource", func() { f.disabled = !f.disabled })
	case 2:
		var busy bool
		var errText string
		if f.remote {
			if (!f.remoteAuditLoaded || f.remoteAuditTarget != strings.TrimSpace(f.id)) && !f.remoteAuditBusy && f.remoteAuditErr == "" {
				if target, ok := a.sshResourceRemoteTarget(); ok {
					a.loadRemoteSSHAudit(f, target)
				}
			}
			busy = f.remoteAuditBusy
			errText = f.remoteAuditErr
		} else {
			if (!f.localAuditLoaded || f.localAuditTarget != strings.TrimSpace(f.id)) && !f.localAuditBusy && f.localAuditErr == "" {
				a.loadLocalSSHAudit(f)
			}
			busy = f.localAuditBusy
			errText = f.localAuditErr
		}
		if busy {
			msg := "正在加载操作记录…"
			if f.remote {
				msg = "正在加载远端操作记录…"
			}
			ui.Text(c, msg).TextColor(c.Theme().TextMuted)
		} else if errText != "" {
			ui.Text(c, errText).FillWidth()
		}
		rows := f.auditRows()
		if len(rows) == 0 && !busy && errText == "" {
			ui.Text(c, "还没有查询记录").TextColor(c.Theme().TextMuted)
		}
		for _, row := range rows {
			ui.Text(c, row.header).TextColor(c.Theme().TextMuted).FillWidth()
			ui.Text(c, row.command).Font("monospace").FillWidth().Selectable()
			if row.errText != "" {
				ui.Text(c, "原因："+row.errText).TextColor(c.Theme().Danger).FillWidth()
			}
		}
	}
	if f.notice != "" {
		ui.Text(c, f.notice).FillWidth()
	}
	ui.Row(c).FillWidth().Gap(6).Children(func() {
		sshResourceButton(c, "返回", "back to SSH resources", func() {
			f.closeEditor()
		})
		if f.tab == 2 && f.operation != "" {
			sshResourceButton(c, "全部记录", "show all SSH operations", func() { f.operation = "" })
		}
		if f.tab == 2 {
			sshResourceButton(c, "刷新记录", "refresh SSH audit", func() {
				if f.remote {
					if target, ok := a.sshResourceRemoteTarget(); ok {
						a.loadRemoteSSHAudit(f, target)
					}
				} else {
					f.localAuditLoaded = false
					f.localAuditErr = ""
					a.loadLocalSSHAudit(f)
				}
			})
		}
		if f.tab != 2 {
			sshResourceButton(c, "保存", "save SSH resource", func() { a.saveSSHResource(f) })
		}
		if f.tab == 0 && f.existing {
			sshResourceButton(c, "删除", "delete SSH resource", func() { a.deleteSSHResource(f) })
		}
	})
}

func sshResourceButton(c *ui.Context, text, label string, action func()) {
	actionButton(c, actionNeutral, text, label, "", false, action)
}
