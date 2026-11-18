package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	capabilityImportTip         = "选择含 SKILL.md 的目录，导入指令快照"
	capabilityEmptyDetailTitle  = "选择一个 Skill 或 SDK 命令"
	capabilityEmptyDetailBody   = "从左侧列表选择后在此查看详情。导入 Skill 需要选择包含 SKILL.md 的目录。"
	capabilitySDKReadOnlyNotice = "由 Claude Code / SDK 提供，jijm 只读展示；不能在这里编辑或移除。"
)

// capabilityPanelView is the inspector's Skills and MCP tab. It is inline,
// so the panel is bounded by the inspector's width: wide shows list and
// detail side by side, narrow drills from the list into one detail.
func (a *App) capabilityPanelView(c *ui.Context) {
	a.syncCapabilityPanel()
	m := &a.capabilities
	chat := a.chatByID(m.chatID)
	if chat == nil {
		chat = a.active()
	}
	a.capabilityHeader(c, chat)
	if m.err != "" {
		capabilityError(c, m.err)
	}
	if chat != nil {
		if r := a.capabilityRuntimeFor(chat); r.err != "" {
			capabilityError(c, r.err)
		}
	}
	hairline(c, c.Theme().Border, false)
	if a.inspectorWide(c) {
		a.capabilityWideView(c, chat)
		return
	}
	a.capabilityNarrowView(c, chat)
}

// syncCapabilityPanel follows the active chat while the tab is visible. A
// chat or project change clears the panel through
// invalidateCapabilitySelection, so this reloads once for the new scope
// rather than leaving the previous chat's capabilities on screen.
func (a *App) syncCapabilityPanel() {
	if !a.git.open {
		return
	}
	chat := a.active()
	if chat == nil {
		return
	}
	m := &a.capabilities
	if m.open && m.chatID == chat.meta.ID && m.scope == a.capabilityScopeFor(chat) {
		return
	}
	a.openCapabilities(m.tab)
}

func (a *App) capabilityHeader(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 8, 4, 8).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, iconTemplate).FontSize(14).TextColor(t.TextMuted)
		ui.Text(c, "Skills 与 MCP").FontSize(textSize(textInterface, 1)).SingleLine().Grow(1).MinWidth(0)
		iconButton(c, iconRefresh, "refresh capability manager", "刷新配置与 SDK 状态", m.loading || m.saving, a.refreshManagedCapabilities)
	})
	ui.Row(c).Gap(6).Padding(0, 8).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, iconFolder).FontSize(12).TextColor(t.TextMuted).Tooltip("本机编排器项目配置")
		ui.Text(c, m.scope.Path).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1).MinWidth(0).Tooltip(capabilityPath(m.scope))
	})
	if chat != nil {
		ui.Row(c).Gap(6).Padding(0, 8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, iconChat).FontSize(12).TextColor(t.TextMuted).Tooltip("当前 chat")
			ui.Text(c, chat.meta.Title).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1).MinWidth(0).Tooltip(chat.meta.Title)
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
			ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted).Tooltip("当前聊天模型")
			width := a.inspectorWidth(c)
			if ui.Select(c, &model, options).Label("capability chat model").
				MaxWidth(min(float32(200), max(float32(96), width*0.42))).Changed() {
				if model == "default" {
					model = ""
				}
				a.setChatModel(chat, model)
			}
		})
	}
	ui.Row(c).Gap(6).Padding(0, 8, 6, 8).AlignItems(ui.Center).Shrink(0).Children(func() {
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
			if ui.Button(c, "导入").FontSize(textSize(textInterface, 0)).Padding(4, 8).Label("add managed skill").
				Tooltip(capabilityImportTip).Disabled(m.loading || m.saving).Clicked() {
				a.browseCapabilityPath(true)
			}
		} else {
			iconButton(c, iconPlus, "add managed mcp", "添加 MCP 配置（默认禁用）", m.loading || m.saving, func() { a.openMCPEditor("") })
		}
	})
}

func (a *App) capabilityWideView(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	t := c.Theme()
	width := a.inspectorWidth(c)
	ui.Row(c).Gap(10).Grow(1).MinHeight(0).Children(func() {
		ui.Scroll(c).Width(min(float32(230), width*.36)).AlignSelf(ui.Stretch).
			Children(func() { a.capabilityList(c, chat) })
		hairline(c, t.Border, true)
		ui.Scroll(c).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			ui.Column(c).FillWidth().Padding(2, 8).Children(func() {
				if m.editor {
					a.mcpEditorView(c)
					return
				}
				a.capabilityDetail(c, chat)
			})
		})
	})
}

func (a *App) capabilityNarrowView(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	if m.editor {
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(4, 8).Children(func() { a.mcpEditorView(c) })
		})
		return
	}
	if m.selected == "" {
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() { a.capabilityList(c, chat) })
		return
	}
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(2, 8).Children(func() {
			ui.Row(c).Padding(0, 0, 2, 0).Shrink(0).Children(func() {
				iconButton(c, iconArrowLeft, "capability back", "返回列表", false, func() { m.selected = "" })
			})
			a.capabilityDetail(c, chat)
		})
	})
}

func capabilityError(c *ui.Context, text string) {
	ui.Row(c).Gap(6).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).Shrink(0).TextColor(c.Theme().Danger)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().Danger).Grow(1).MinWidth(0)
	})
}

// capabilityData is one glyph/label/value row. The value ellipsizes in a
// narrow inspector; its full text stays in the tooltip.
func capabilityData(c *ui.Context, glyph *ui.SVG, label, value string) {
	ui.Row(c).Gap(7).AlignItems(ui.Center).Padding(3, 0).Children(func() {
		ui.Icon(c, glyph).FontSize(12).Shrink(0).TextColor(c.Theme().TextMuted).Tooltip(label)
		ui.Text(c, value).FontSize(textSize(textInterface, 0)).Label(label).SingleLine().MinWidth(0).Grow(1).Tooltip(value)
	})
}

func (a *App) capabilityList(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	if m.tab == "skills" {
		a.capabilitySkillsList(c, chat)
		return
	}
	for _, server := range m.config.MCP {
		id := "mcp:" + server.Name
		if ui.Button(c, server.Name).Label("managed mcp " + server.Name).FillWidth().
			SingleLine().Tooltip(server.Name).Selected(m.selected == id).Clicked() {
			m.selected, m.editor = id, false
		}
		status, _, _ := a.managedMCPStatus(chat, server)
		ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).Padding(0, 8, 8, 8)
	}
}

func (a *App) capabilitySkillsList(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	t := c.Theme()
	commands := 0
	if chat != nil {
		commands = len(chat.commands)
	}
	ui.Column(c).FillWidth().Gap(1).Padding(2, 4).Children(func() {
		capabilityGroupHeader(c, "已导入", len(m.config.Skills))
		if len(m.config.Skills) == 0 {
			capabilityEmptyListLine(c, "还没有导入 Skill")
			a.capabilityImportRow(c)
		}
		for _, skill := range m.config.Skills {
			id := "skill:" + skill.ID
			status, color := "已禁用", t.TextMuted
			if skill.Enabled {
				status, color = "已启用", t.Success
			}
			capabilityListRow(c, "managed skill "+skill.Name, m.selected == id, func() {
				m.selected, m.editor = id, false
			}, func() {
				ui.Text(c, skill.Name).FontSize(textSize(textInterface, 1)).SingleLine().MinWidth(0).Grow(1).Tooltip(skill.Name)
				ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine()
			})
		}
		capabilityGroupHeader(c, "SDK 命令", commands)
		ui.Text(c, "来自 Claude Code / SDK；jijm 仅展示，不可编辑").
			FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth().Padding(0, 8, 3, 8)
		switch {
		case chat == nil:
			capabilityEmptyListLine(c, "没有打开的聊天会话")
		case len(chat.commands) == 0 && !chat.commandsLoaded:
			capabilityEmptyListLine(c, "正在从 SDK 加载命令…")
		case len(chat.commands) == 0:
			capabilityEmptyListLine(c, "当前会话没有 SDK 命令")
		}
		if chat == nil {
			return
		}
		for _, cmd := range chat.commands {
			id := "command:" + cmd.Name
			capabilityListRow(c, "sdk command "+cmd.Name, m.selected == id, func() {
				m.selected, m.editor = id, false
			}, func() {
				ui.Text(c, "/"+cmd.Name).FontSize(textSize(textInterface, 1)).SingleLine().MinWidth(0).Grow(1).Tooltip("/" + cmd.Name)
			})
		}
	})
}

func capabilityGroupHeader(c *ui.Context, title string, count int) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(7, 8, 2, 8).Children(func() {
		ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1)
		ui.Text(c, fmt.Sprint(count)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
	})
}

func capabilityEmptyListLine(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).Padding(3, 8)
}

func capabilityListRow(c *ui.Context, label string, selected bool, choose func(), body func()) {
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().Justify(ui.Start).Gap(6).Padding(0, 8).
		Height(rowHeightList).Radius(6).Label(label)
	row.Children(body)
	// Chosen is one step of paper; hover is the step above it.
	switch {
	case selected:
		row.Background(t.SurfacePressed)
	case row.Hovered():
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		choose()
	}
}

func (a *App) capabilityImportRow(c *ui.Context) {
	m := &a.capabilities
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().Justify(ui.Start).Gap(6).Padding(5, 8).Radius(5).
		Label("import managed skill from list").Tooltip(capabilityImportTip).
		Disabled(m.loading || m.saving)
	row.Children(func() {
		ui.Icon(c, iconPlus).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, "导入 Skill…").FontSize(textSize(textInterface, 0))
	})
	if row.Hovered() && !m.loading && !m.saving {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() {
		a.browseCapabilityPath(true)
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
		ui.Text(c, skill.Name).FontSize(textSize(textInterface, 4)).SingleLine().MinWidth(0).Tooltip(skill.Name)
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
		ui.Text(c, skill.Description).FontSize(textSize(textInterface, 0)).Padding(8, 0)
		doc := skill.Document
		ui.TextArea(c, &doc).ReadOnly(true).Label("managed skill document").FillWidth().Height(230)
		return
	}
	for _, server := range m.config.MCP {
		if m.selected != "mcp:"+server.Name {
			continue
		}
		ui.Text(c, server.Name).FontSize(textSize(textInterface, 4)).SingleLine().MinWidth(0).Tooltip(server.Name)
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
			ui.Text(c, "/"+cmd.Name).FontSize(textSize(textInterface, 4)).SingleLine().MinWidth(0).Tooltip("/" + cmd.Name)
			ui.Row(c).Gap(7).AlignItems(ui.Start).Padding(4, 0).Children(func() {
				ui.Icon(c, iconLock).FontSize(12).Shrink(0).TextColor(c.Theme().TextMuted)
				ui.Text(c, capabilitySDKReadOnlyNotice).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).Grow(1).MinWidth(0)
			})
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
			if cmd.Description != "" {
				ui.Text(c, cmd.Description).FontSize(textSize(textInterface, 0)).Padding(8, 0)
			}
			if cmd.ArgumentHint != "" {
				ui.Row(c).Gap(7).AlignItems(ui.Center).Padding(3, 0).Children(func() {
					ui.Icon(c, iconPrompt).FontSize(12).Shrink(0).TextColor(c.Theme().TextMuted).Tooltip("argument hint")
					ui.Text(c, "argument hint").FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).Shrink(0)
					ui.Text(c, cmd.ArgumentHint).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1).Tooltip(cmd.ArgumentHint)
				})
			}
			return
		}
	}
	ui.Column(c).FillWidth().Gap(6).Padding(8).Children(func() {
		ui.Text(c, capabilityEmptyDetailTitle).FontSize(textSize(textInterface, 1))
		ui.Text(c, capabilityEmptyDetailBody).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).FillWidth()
	})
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
