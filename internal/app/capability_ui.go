package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *App) capabilityToolbar(c *ui.Context) {
	ui.Row(c).Label("current chat capabilities").Description("当前聊天或项目的 Skills 和 MCP").
		Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		iconButton(c, iconTemplate, "manage skills", "Skills（当前聊天或项目）", false, func() { a.openCapabilities("skills") })
		iconButton(c, iconPlug, "manage mcp", "MCP（当前聊天或项目）", false, func() { a.openCapabilities("mcp") })
	})
}

func (a *App) capabilityView(c *ui.Context) {
	m := &a.capabilities
	dialogPanel(c, &m.open, "capability manager", 650, func(width, height float32) {
		t := c.Theme()
		chat := a.chatByID(m.chatID)
		dialogHeader(c, iconTemplate, "capabilities", m.scope.Label, "close capability manager", func() { m.open = false })
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconFolder).FontSize(13).TextColor(t.TextMuted).Tooltip("本机编排器项目配置")
			ui.Text(c, m.scope.Path).FontSize(12).SingleLine().Grow(1).Tooltip(capabilityPath(m.scope))
			iconButton(c, iconRefresh, "refresh capability manager", "刷新配置与 SDK 状态", m.loading || m.saving, a.refreshManagedCapabilities)
		})
		if chat != nil {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconChat).FontSize(13).TextColor(t.TextMuted).Tooltip("当前 chat")
				ui.Text(c, chat.meta.Title).FontSize(12).SingleLine().Grow(1)
				model := a.chatModel(chat)
				if model == "" {
					model = "default"
				}
				options := []string{"default"}
				for _, candidate := range chat.models {
					if candidate.Value != "default" {
						options = append(options, candidate.Value)
					}
				}
				found := false
				for _, option := range options {
					if option == model {
						found = true
					}
				}
				if !found {
					options = append(options, model)
				}
				ui.Icon(c, iconBot).FontSize(13).TextColor(t.TextMuted).Tooltip("当前聊天模型")
				if ui.Select(c, &model, options).Label("capability chat model").MaxWidth(220).Changed() {
					if model == "default" {
						model = ""
					}
					a.setChatModel(chat, model)
				}
			})
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if ui.Button(c, "Skills").Label("capability skills tab").Selected(m.tab == "skills").Clicked() {
				m.tab, m.selected, m.editor = "skills", "", false
			}
			if ui.Button(c, "MCP").Label("capability mcp tab").Selected(m.tab == "mcp").Clicked() {
				m.tab, m.selected, m.editor = "mcp", "", false
			}
			ui.Spacer(c)
			if m.loading || m.saving {
				ui.Icon(c, iconLoader).FontSize(14).Label("capability loading")
			}
			if m.tab == "skills" {
				iconButton(c, iconPlus, "add managed skill", "选择含 SKILL.md 的目录，导入指令快照", m.loading || m.saving, func() { a.browseCapabilityPath(true) })
			} else {
				iconButton(c, iconPlus, "add managed mcp", "添加 MCP 配置（默认禁用）", m.loading || m.saving, func() { a.openMCPEditor("") })
			}
		})
		if m.err != "" {
			capabilityError(c, m.err)
		}
		if chat != nil {
			r := a.capabilityRuntimeFor(chat)
			if r.err != "" {
				capabilityError(c, r.err)
			}
		}
		dialogRule(c)
		ui.Row(c).Gap(14).Grow(1).MinHeight(0).Children(func() {
			ui.Scroll(c).Width(min(float32(230), width*.36)).AlignSelf(ui.Stretch).Children(func() { a.capabilityList(c, chat) })
			hairline(c, t.Border, true)
			ui.Scroll(c).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
				if m.editor {
					a.mcpEditorView(c)
					return
				}
				a.capabilityDetail(c, chat)
			})
		})
	})
}

func capabilityError(c *ui.Context, text string) {
	ui.Row(c).Gap(6).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(c.Theme().Danger)
		ui.Text(c, text).FontSize(12).TextColor(c.Theme().Danger).Grow(1)
	})
}

func capabilityData(c *ui.Context, glyph *ui.SVG, label, value string) {
	ui.Row(c).Gap(7).AlignItems(ui.Center).Padding(3, 0).Children(func() {
		ui.Icon(c, glyph).FontSize(12).TextColor(c.Theme().TextMuted).Tooltip(label)
		ui.Text(c, value).FontSize(12).Label(label).Grow(1)
	})
}

func (a *App) capabilityList(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	if m.tab == "skills" {
		for _, skill := range m.config.Skills {
			id := "skill:" + skill.ID
			if ui.Button(c, skill.Name).Label("managed skill " + skill.Name).FillWidth().Selected(m.selected == id).Clicked() {
				m.selected, m.editor = id, false
			}
		}
		if chat != nil {
			for _, cmd := range chat.commands {
				id := "command:" + cmd.Name
				if ui.Button(c, "/"+cmd.Name).Label("sdk command " + cmd.Name).FillWidth().Selected(m.selected == id).Clicked() {
					m.selected, m.editor = id, false
				}
			}
		}
	} else {
		for _, server := range m.config.MCP {
			id := "mcp:" + server.Name
			if ui.Button(c, server.Name).Label("managed mcp " + server.Name).FillWidth().Selected(m.selected == id).Clicked() {
				m.selected, m.editor = id, false
			}
			status, _, _ := a.managedMCPStatus(chat, server)
			ui.Text(c, status).FontSize(12).TextColor(c.Theme().TextMuted).Padding(0, 8, 8, 8)
		}
	}
}

func (a *App) skillAvailability(chat *chatState, skill managedSkill) string {
	if chat == nil || chat.orch == nil {
		if !skill.Enabled {
			return "disabled"
		}
		return "next session"
	}
	r := a.capabilityRuntimeFor(chat)
	if r.skillsKey != a.capabilities.config.skillsKey() {
		if !skill.Enabled {
			return "disabling when idle"
		}
		return "enabling when idle"
	}
	if !skill.Enabled {
		return "disabled"
	}
	for _, cmd := range chat.commands {
		if cmd.Name == managedSkillCommand(skill) {
			return "available in SDK"
		}
	}
	if !chat.commandsLoaded {
		return "loading from SDK"
	}
	return "not reported by SDK"
}

func (a *App) managedMCPStatus(chat *chatState, server managedMCP) (string, string, string) {
	if chat == nil || chat.orch == nil {
		if !server.Enabled {
			return "disabled", "—", ""
		}
		return "next session", "—", ""
	}
	r := a.capabilityRuntimeFor(chat)
	if r.pending || r.mcpKey != a.capabilities.config.mcpKey() {
		return "pending", "—", ""
	}
	for _, status := range r.servers {
		if status.Name == server.Name {
			count := "—"
			if status.ToolCount != nil {
				count = fmt.Sprint(*status.ToolCount)
			}
			return status.Status, count, status.Error
		}
	}
	if !server.Enabled {
		return "disabled", "—", ""
	}
	if !r.loaded {
		return "unknown", "—", ""
	}
	return "not reported by SDK", "—", ""
}

func (a *App) capabilityDetail(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	for _, skill := range m.config.Skills {
		if m.selected != "skill:"+skill.ID {
			continue
		}
		ui.Text(c, skill.Name).FontSize(16)
		capabilityData(c, iconFolder, "local source directory", skill.Source)
		capabilityData(c, iconChat, "scope", m.scope.Label)
		capabilityData(c, iconCheck, "skill availability", a.skillAvailability(chat, skill))
		capabilityData(c, iconPrompt, "SDK command", "/"+managedSkillCommand(skill))
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			enabled := skill.Enabled
			if ui.Switch(c, &enabled).Label("enable managed skill").Disabled(m.saving || m.loading).Tooltip("启用 Skill，空闲时应用到当前会话").Changed() {
				a.toggleManagedSkill(skill.ID)
			}
			ui.Icon(c, iconLock).FontSize(13).Tooltip("指令快照：不导入脚本、hooks、MCP 或额外工具权限；Bash 仅 hc")
			ui.Spacer(c)
			iconButton(c, iconTrash, "remove managed capability", "移除 jijm 快照，保留原目录", m.saving || m.loading, a.removeManagedCapability)
		})
		ui.Text(c, skill.Description).FontSize(12).Padding(8, 0)
		doc := skill.Document
		ui.TextArea(c, &doc).ReadOnly(true).Label("managed skill document").FillWidth().Height(230)
		return
	}
	for _, server := range m.config.MCP {
		if m.selected != "mcp:"+server.Name {
			continue
		}
		ui.Text(c, server.Name).FontSize(16)
		capabilityData(c, iconChat, "scope", m.scope.Label+" (local supervisor)")
		capabilityData(c, iconPlug, "transport", server.Config.Type)
		if server.Config.Command != "" {
			capabilityData(c, iconTerminal, "command", server.Config.Command)
		}
		if server.Config.URL != "" {
			capabilityData(c, iconGlobe, "URL", server.Config.URL)
		}
		status, count, err := a.managedMCPStatus(chat, server)
		capabilityData(c, iconDot, "MCP connection", status)
		capabilityData(c, iconHash, "MCP tools", count)
		capabilityData(c, iconLock, "tool permission", "blocked (hc-only)")
		if err != "" {
			capabilityError(c, err)
		}
		if status == "needs-auth" {
			capabilityError(c, "SDK 0.3.312 未公开 MCP OAuth 登录 API；可编辑 headers / env 凭据后重连。")
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			enabled := server.Enabled
			if ui.Switch(c, &enabled).Label("enable managed mcp").Disabled(m.saving || m.loading).Tooltip("连接 / 断开 MCP；stdio 会运行所选程序，不授权工具调用").Changed() {
				a.toggleManagedMCP(server.Name)
			}
			ui.Spacer(c)
			iconButton(c, iconPencil, "edit managed mcp", "编辑配置 / 凭据", m.saving || m.loading, func() { a.openMCPEditor(server.Name) })
			iconButton(c, iconRefresh, "reconnect managed mcp", "重连已启用 MCP", !server.Enabled || chat == nil || chat.orch == nil || a.capabilityRuntimeFor(chat).pending, func() { a.requestMCP(chat, "reconnect", server.Name) })
			iconButton(c, iconTrash, "remove managed capability", "删除配置并断开连接", m.saving || m.loading, a.removeManagedCapability)
		})
		return
	}
	if chat != nil {
		for _, cmd := range chat.commands {
			if m.selected != "command:"+cmd.Name {
				continue
			}
			ui.Text(c, "/"+cmd.Name).FontSize(16)
			source := "SDK (source not exposed)"
			if cmd.Builtin {
				source = "SDK builtin"
			}
			for _, skill := range m.config.Skills {
				if managedSkillCommand(skill) == cmd.Name {
					source = skill.Source
				}
			}
			capabilityData(c, iconFolder, "command source", source)
			capabilityData(c, iconCheck, "command availability", "reported in current session")
			ui.Text(c, cmd.Description).FontSize(12).Padding(8, 0)
			if cmd.ArgumentHint != "" {
				ui.Text(c, cmd.ArgumentHint).FontSize(12)
			}
			return
		}
	}
	ui.Icon(c, iconTemplate).FontSize(28).TextColor(c.Theme().TextMuted).Label("select capability")
}

func (a *App) openMCPEditor(name string) {
	m := &a.capabilities
	m.editor, m.originalName, m.name, m.transport = true, name, name, "http"
	m.command, m.url, m.args, m.values, m.err = "", "", "", "", ""
	for _, server := range m.config.MCP {
		if server.Name != name {
			continue
		}
		m.transport, m.command, m.url = server.Config.Type, server.Config.Command, server.Config.URL
		m.args = strings.Join(server.Config.Args, "\n")
		values := server.Config.Headers
		if m.transport == "stdio" {
			values = server.Config.Env
		}
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			m.values += key + "=" + values[key] + "\n"
		}
	}
}

func (a *App) mcpEditorView(c *ui.Context) {
	m := &a.capabilities
	ui.Column(c).Gap(8).Children(func() {
		ui.TextInput(c, &m.name).Label("MCP name").Placeholder("name").FillWidth()
		ui.Select(c, &m.transport, []string{"http", "sse", "stdio"}).Label("MCP transport")
		if m.transport == "stdio" {
			ui.Row(c).Gap(6).Children(func() {
				ui.TextInput(c, &m.command).ReadOnly(true).Label("MCP executable").Placeholder("executable").Grow(1)
				iconButton(c, iconFolder, "browse MCP executable", "选择本机可执行文件", m.loading || m.saving, func() { a.browseCapabilityPath(false) })
			})
			ui.TextArea(c, &m.args).Label("MCP arguments").Placeholder("args (one per line)").FillWidth().Height(90)
		} else {
			ui.TextInput(c, &m.url).Label("MCP URL").Placeholder("https://…/mcp").FillWidth()
		}
		kind := "headers"
		if m.transport == "stdio" {
			kind = "env"
		}
		capabilityData(c, iconKey, "MCP credentials", kind+" (KEY=value)")
		values := strings.Split(m.values, "\n")
		for i := range values {
			ui.Row(c).Gap(4).Children(func() {
				if ui.TextInput(c, &values[i]).Password().Label(fmt.Sprintf("MCP credential %d", i+1)).Placeholder("KEY=value").Grow(1).Tooltip("KEY=value，仅存于 jijm 项目配置（权限 0600）").Changed() {
					m.values = strings.Join(values, "\n")
				}
			})
		}
		iconButton(c, iconPlus, "add MCP credential", "添加 headers / env 项", false, func() { m.values += "\n" })
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel MCP edit", "取消", m.saving, func() { m.editor = false })
			iconButton(c, iconCheck, "save MCP config", "保存配置（新配置默认禁用）", m.loading || m.saving, a.saveMCPEditor)
		})
	})
}
