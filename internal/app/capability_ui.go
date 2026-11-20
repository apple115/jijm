package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	capabilityImportTip         = "选择含 SKILL.md 的目录，导入指令快照"
	capabilityEmptyDetailTitle  = "选择一个 Skill 或 SDK 命令"
	capabilityEmptyDetailBody   = "从左侧列表选择后在此查看详情。导入 Skill 需要选择包含 SKILL.md 的目录。"
	capabilitySDKReadOnlyNotice = "只读：由 Claude Code / SDK 提供，不能在这里编辑或移除。"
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
		if m.remote && m.err == "host 未连接" && !m.loading && !m.saving {
			if l, _ := (remoteChatSession{app: a, chat: chat}).link(); l != nil && l.HelloSeen() {
				a.loadCapabilities()
			}
		}
		return
	}
	a.openCapabilities(m.tab)
}

// capabilityScopeText is the path and current chat shown in the capability
// header's tooltip. A default placeholder reads as 新会话, like the sidebar.
func capabilityScopeText(path string, chat *chatState) string {
	if chat != nil {
		path += "\n当前 chat：" + sidebarChatTitle(chat.meta.Title)
	}
	return path
}

func (a *App) capabilityHeader(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	t := c.Theme()
	scope := capabilityScopeText(m.scope.Path, chat)
	ui.Row(c).Label("capability header").Gap(8).Height(inspectorHeaderHeight).Padding(0, 16).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Text(c, "Skills & MCP").FontSize(textSize(textInterface, 0)).FontWeight(600).
			SingleLine().Grow(1).MinWidth(0).Tooltip(scope).Description(scope)
		if m.loading || m.saving {
			a.spinner(c, "capability loading", t.TextMuted)
		}
		if chat != nil {
			a.capabilityModelPicker(c, chat)
		}
		if m.tab == "skills" {
			importBtn := ui.ButtonBase(c).Height(22).Padding(0, 4).Radius(4).Gap(0).
				Label("add managed skill").Tooltip(capabilityImportTip)
			importBtn.Children(func() {
				ui.Text(c, "导入").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
			})
			if m.loading || m.saving || m.unsupported {
				importBtn.Disabled(true).Opacity(0.4)
			} else if importBtn.Hovered() {
				importBtn.Background(t.SurfaceHover)
			}
			if importBtn.Clicked() && !m.loading && !m.saving && !m.unsupported {
				a.browseCapabilityPath(true)
			}
		} else {
			iconButton(c, iconPlus, "add managed mcp", "添加 MCP 配置（默认禁用）", m.loading || m.saving || m.unsupported, func() { a.openMCPEditor("") })
		}
	})
}

// capabilityModelPicker is the header's model choice: plain text and a
// chevron, as the design draws it, opening a full-width popover instead of
// a boxed select squeezed into the header.
func (a *App) capabilityModelPicker(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	t := c.Theme()
	current := a.chatModel(chat)
	if current == "" {
		current = "default"
	}
	options := []string{"default"}
	for _, candidate := range chat.models {
		if candidate.Value != "default" {
			options = append(options, candidate.Value)
		}
	}
	known := false
	for _, option := range options {
		if option == current {
			known = true
		}
	}
	if !known {
		options = append(options, current)
	}
	b := ui.ButtonBase(c).Height(22).Padding(0, 2).Radius(4).Gap(3).
		Label("capability chat model").Tooltip("当前聊天模型")
	b.Children(func() {
		ui.Text(c, current).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
		ui.Icon(c, iconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		m.modelOpen = !m.modelOpen
	}
	ui.PopoverBase(c, b, &m.modelOpen, func(panel ui.Element) {
		panel.Width(220).Padding(4).Radius(8).Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("capability model palette")
		panel.Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				for _, option := range options {
					row := ui.ButtonBase(c).FillWidth().Height(30).Padding(0, 10).Radius(5).
						Label("capability model " + option).Gap(6)
					if option == current || row.Hovered() {
						row.Background(t.SurfaceHover)
					}
					row.Children(func() {
						ui.Text(c, option).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1)
						if option == current {
							ui.Icon(c, iconCheck).FontSize(11).TextColor(t.Text)
						}
					})
					if row.Clicked() {
						m.modelOpen = false
						value := option
						if value == "default" {
							value = ""
						}
						a.setChatModel(chat, value)
					}
				}
			})
		})
	})
}

// capabilitySegments is the list's own switch between imported Skills and
// MCP servers, as the design keeps it above the list rather than in the
// header.
func (a *App) capabilitySegments(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Padding(12, 12, 6, 12).Shrink(0).Children(func() {
		ui.Row(c).Gap(2).Height(26).Padding(3).Radius(6).
			Background(t.SurfaceHover).Label("capability segments track").Children(func() {
			a.capabilitySegment(c, "skills", "Skills")
			a.capabilitySegment(c, "mcp", "MCP")
		})
	})
}

func (a *App) capabilitySegment(c *ui.Context, tab, text string) {
	m := &a.capabilities
	t := c.Theme()
	active := m.tab == tab
	b := ui.ButtonBase(c).Height(20).Padding(0, 10).Radius(4).
		Label("capability " + tab + " tab").Children(func() {
		color := t.TextMuted
		if active {
			color = t.Text
		}
		ui.Text(c, text).FontSize(textSize(textInterface, -1)).TextColor(color).SingleLine()
	})
	if active {
		b.Background(raisedSurface(t))
	}
	if b.Clicked() {
		m.tab, m.selected, m.editor = tab, "", false
	}
}

func (a *App) capabilityWideView(c *ui.Context, chat *chatState) {
	m := &a.capabilities
	t := c.Theme()
	width := a.inspectorWidth(c)
	ui.Row(c).Gap(0).Grow(1).MinHeight(0).Children(func() {
		list := min(float32(215), width*.42)
		ui.Column(c).Width(list).AlignSelf(ui.Stretch).MinHeight(0).Children(func() {
			a.capabilitySegments(c)
			ui.Scroll(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() { a.capabilityList(c, chat) })
		})
		hairline(c, t.Border, true)
		ui.Scroll(c).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Children(func() {
			ui.Column(c).FillWidth().Gap(8).Padding(14, 15, 0, 15).Children(func() {
				if m.skillEditor {
					a.skillImportView(c)
					return
				}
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
	// The narrow pane shows one page at a time, so the Skills/MCP switch
	// stays above whichever page is open instead of scrolling away with
	// the list.
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		a.capabilitySegments(c)
		switch {
		case m.skillEditor:
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(4, 8).Children(func() { a.skillImportView(c) })
			})
		case m.editor:
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(4, 8).Children(func() { a.mcpEditorView(c) })
			})
		case m.selected == "":
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() { a.capabilityList(c, chat) })
		default:
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(8).Padding(14, 15, 0, 15).Children(func() {
					ui.Row(c).Padding(0, 0, 2, 0).Shrink(0).Children(func() {
						iconButton(c, iconArrowLeft, "capability back", "返回列表", false, func() { m.selected = "" })
					})
					a.capabilityDetail(c, chat)
				})
			})
		}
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
	ui.Column(c).FillWidth().Gap(4).Padding(0, 12, 6, 12).Children(func() {
		capabilityGroupHeader(c, "已导入", len(m.config.Skills))
		a.capabilityImportRow(c)
		if len(m.config.Skills) == 0 {
			capabilityEmptyListLine(c, "还没有导入 Skill")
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
				ui.Text(c, "/"+cmd.Name).Font("monospace").FontSize(textSize(textCode, -1)).SingleLine().
					MinWidth(0).Grow(1).Tooltip("/" + cmd.Name)
			})
		}
	})
}

// capabilityModelName is the chat's model as the header names it: the
// global default when the chat has no override.
func (a *App) capabilityModelName(chat *chatState) string {
	if model := a.chatModel(chat); model != "" {
		return model
	}
	return "default"
}

// capabilityScopeLine is the card's value: where the commands run, and the
// profile they run under.
func capabilityScopeLine(scope capabilityScope, model string) string {
	path := scope.Path
	if path == "" {
		path = scope.Label
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if path == home {
			path = "~"
		} else if strings.HasPrefix(path, home+string(filepath.Separator)) {
			path = "~" + strings.TrimPrefix(path, home)
		}
	}
	if path == "" {
		path = "—"
	}
	if model == "" {
		model = "default"
	}
	return path + " · Profile: " + model
}

// capabilityScopeCard is the design's one data card under a detail title:
// a quiet label over a mono value on the page's paper.
func capabilityScopeCard(c *ui.Context, label, value string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(10).Gap(4).Radius(6).
		Background(t.Background).BorderWidth(1).BorderColor(t.Border).Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, -2)).FontWeight(600).
			TextColor(inkTertiaryColor(t)).SingleLine()
		ui.Text(c, value).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(t.TextMuted).SingleLine().MinWidth(0).Tooltip(value)
	})
}

func capabilityGroupHeader(c *ui.Context, title string, count int) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(sidebarSectionHeight).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(textSize(textInterface, -2)).FontWeight(600).TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
		ui.Text(c, "("+fmt.Sprint(count)+")").Font("monospace").FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).Shrink(0)
		ui.Spacer(c)
	})
}

func capabilityEmptyListLine(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).Padding(3, 8)
}

func capabilityListRow(c *ui.Context, label string, selected bool, choose func(), body func()) {
	t := c.Theme()
	// The row's text starts at the design's 16px inset (12 list + 4 row),
	// which also leaves the longest command names room before the ellipsis.
	row := ui.ButtonBase(c).FillWidth().Justify(ui.Start).Gap(6).Padding(0, 4).
		Height(24).Radius(4).Label(label)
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
	row := ui.ButtonBase(c).FillWidth().Justify(ui.Start).Gap(6).Padding(0, 6).Height(26).Radius(4).
		Label("import managed skill from list").Tooltip(capabilityImportTip).
		Disabled(m.loading || m.saving || m.unsupported)
	row.Children(func() {
		ui.Text(c, "+ 导入 Skill").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
	if row.Hovered() && !m.loading && !m.saving && !m.unsupported {
		row.Background(t.SurfaceHover)
	}
	if row.Clicked() && !m.loading && !m.saving && !m.unsupported {
		a.browseCapabilityPath(true)
	}
}

func (a *App) skillAvailability(chat *chatState, skill managedSkill) string {
	if chat == nil || (chat.orch == nil && !a.chatIsRemote(chat)) {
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
	if chat == nil || (chat.orch == nil && !a.chatIsRemote(chat)) {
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
		ui.Text(c, skill.Name).FontSize(textSize(textInterface, 4)).FontWeight(600).SingleLine().MinWidth(0).Tooltip(skill.Name)
		capabilityData(c, iconFolder, "local source directory", skill.Source)
		capabilityData(c, iconChat, "scope", m.scope.Label)
		capabilityData(c, iconCheck, "skill availability", a.skillAvailability(chat, skill))
		capabilityData(c, iconPrompt, "SDK command", "/"+managedSkillCommand(skill))
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			enabled := skill.Enabled
			if ui.Switch(c, &enabled).Label("enable managed skill").Disabled(m.saving || m.loading || m.unsupported).Tooltip("启用 Skill，空闲时应用到当前会话").Changed() {
				a.toggleManagedSkill(skill.ID)
			}
			ui.Icon(c, iconLock).FontSize(13).Tooltip("指令快照：不导入脚本、hooks、MCP 或额外工具权限；Bash 仅 hc")
			ui.Spacer(c)
			iconButton(c, iconTrash, "remove managed capability", "移除 jijm 快照，保留原目录", m.saving || m.loading || m.unsupported, a.removeManagedCapability)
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
		ui.Text(c, server.Name).FontSize(textSize(textInterface, 4)).FontWeight(600).SingleLine().MinWidth(0).Tooltip(server.Name)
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
			if ui.Switch(c, &enabled).Label("enable managed mcp").Disabled(m.saving || m.loading || m.unsupported).Tooltip("连接 / 断开 MCP；stdio 会运行所选程序，不授权工具调用").Changed() {
				a.toggleManagedMCP(server.Name)
			}
			ui.Spacer(c)
			iconButton(c, iconPencil, "edit managed mcp", "编辑配置 / 凭据", m.saving || m.loading || m.unsupported, func() { a.openMCPEditor(server.Name) })
			iconButton(c, iconRefresh, "reconnect managed mcp", "重连已启用 MCP", !server.Enabled || chat == nil || (chat.orch == nil && !a.chatIsRemote(chat)) || a.capabilityRuntimeFor(chat).pending, func() { a.requestMCP(chat, "reconnect", server.Name) })
			iconButton(c, iconTrash, "remove managed capability", "删除配置并断开连接", m.saving || m.loading || m.unsupported, a.removeManagedCapability)
		})
		return
	}
	if chat != nil {
		for _, cmd := range chat.commands {
			if m.selected != "command:"+cmd.Name {
				continue
			}
			ui.Text(c, "SDK COMMAND · READ-ONLY").Font("monospace").FontSize(textSize(textCode, -2)).
				TextColor(inkTertiaryColor(c.Theme())).SingleLine()
			ui.Text(c, "/"+cmd.Name).FontSize(textSize(textInterface, 4)).FontWeight(600).SingleLine().MinWidth(0).Tooltip("/" + cmd.Name)
			// The design says where an SDK command comes from before the
			// command's own description. A managed skill's command is not
			// the SDK's, so it does not carry that line.
			managed := false
			for _, skill := range m.config.Skills {
				if managedSkillCommand(skill) == cmd.Name {
					managed = true
					break
				}
			}
			if !managed {
				ui.Text(c, "来自 Claude Code / SDK 的内置工作流命令。").FontSize(textSize(textInterface, 0)).
					TextColor(c.Theme().TextMuted).FillWidth()
			}
			if cmd.Description != "" {
				ui.Text(c, cmd.Description).FontSize(textSize(textInterface, 0)).
					TextColor(c.Theme().TextMuted).FillWidth()
			}
			if cmd.ArgumentHint != "" {
				ui.Text(c, cmd.ArgumentHint).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(c.Theme().TextMuted).SingleLine().Tooltip("参数提示")
			}
			capabilityScopeCard(c, "作用域", capabilityScopeLine(m.scope, a.capabilityModelName(chat)))
			ui.Text(c, capabilitySDKReadOnlyNotice).FontSize(textSize(textInterface, -1)).
				TextColor(inkTertiaryColor(c.Theme())).FillWidth()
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
				iconButton(c, iconFolder, "browse MCP executable", "选择本机可执行文件", m.loading || m.saving || a.chatIsRemote(a.chatByID(m.chatID)), func() { a.browseCapabilityPath(false) })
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

func (a *App) skillImportView(c *ui.Context) {
	m := &a.capabilities
	ui.Column(c).Gap(8).Children(func() {
		ui.Text(c, "从 host 导入 Skill").FontSize(textSize(textInterface, 2)).FontWeight(600)
		ui.Text(c, "填写 host 上包含 SKILL.md 的绝对路径；该目录必须位于当前项目内。").
			FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).FillWidth()
		ui.TextInput(c, &m.skillDir).Label("skill directory on host").Placeholder(m.scope.Path + "/skills/name").FillWidth()
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "cancel skill import", "取消", m.loading, func() { m.skillEditor = false })
			iconButton(c, iconCheck, "import skill on host", "导入并启用", m.loading, a.saveRemoteSkillImport)
		})
	})
}

func (a *App) saveRemoteSkillImport() {
	m := &a.capabilities
	chat := a.chatByID(m.chatID)
	if chat == nil || !a.chatIsRemote(chat) {
		m.skillEditor = false
		return
	}
	dir := strings.TrimSpace(m.skillDir)
	if dir == "" {
		m.err = "请输入 host 上的 Skill 目录"
		return
	}
	a.browseRemoteSkill(chat, dir)
}
