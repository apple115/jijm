package app

import "github.com/egoist/mygo/ui"

type sidebarProjectGroup struct {
	project Project
	chats   []*chatState
}

// Group only by the saved project ID. Missing project documents and removed
// projects share the ungrouped section without changing a chat's metadata.
func (a *App) sidebarProjectGroups() []sidebarProjectGroup {
	groups := make([]sidebarProjectGroup, len(a.projects))
	indices := make(map[string]int, len(a.projects))
	matches := make([]bool, len(a.projects))
	for i, p := range a.projects {
		groups[i].project = p
		indices[p.ID] = i
		matches[i] = filterMatch(a.sidebarFilter, p.Name, p.Host(), p.Path)
	}
	var ungrouped []*chatState
	for _, chat := range a.chats {
		i, known := indices[chat.meta.ProjectID]
		if chat.meta.ProjectID == "" || !known {
			if filterMatch(a.sidebarFilter, chat.meta.Title) {
				ungrouped = append(ungrouped, chat)
			}
			continue
		}
		p := groups[i].project
		if matches[i] || filterMatch(a.sidebarFilter, chat.meta.Title, p.Name, p.Host(), p.Path) {
			groups[i].chats = append(groups[i].chats, chat)
		}
	}
	out := groups[:0]
	for i, group := range groups {
		if matches[i] || len(group.chats) > 0 {
			out = append(out, group)
		}
	}
	if len(ungrouped) > 0 || (len(a.projects) == 0 && cleanName(a.sidebarFilter) == "") {
		out = append(out, sidebarProjectGroup{chats: ungrouped})
	}
	return out
}

func (a *App) projectChatsPane(c *ui.Context) {
	t := c.Theme()
	groups := a.sidebarProjectGroups()
	ui.Scroll(c).Label("project chats").FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(4).Padding(0, 8, 8, 8).Children(func() {
			if len(groups) == 0 {
				ui.Text(c, "无匹配项目或聊天").Label("no matching chats").
					FontSize(12).TextColor(t.TextMuted).Padding(6, 8)
			}
			for _, group := range groups {
				ui.Column(c.Key("project-group:" + group.project.ID)).FillWidth().Gap(1).Children(func() {
					if group.project.ID == "" {
						ui.Row(c).FillWidth().Padding(2, 0, 2, 8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "未分组").FontSize(12).TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1)
							iconButton(c, iconPlus, "new chat sidebar", "新建未分组聊天", a.stopping,
								func() { a.newChatForProject("") })
						})
					} else {
						a.projectSidebarRow(c, group.project)
					}
					ui.Column(c).FillWidth().Padding(0, 0, 0, 12).Gap(1).Children(func() {
						for _, chat := range group.chats {
							a.chatSidebarRow(c.Key("sidebar-chat:"+chat.meta.ID), chat)
						}
					})
				})
			}
		})
	})
}

func (a *App) projectSidebarRow(c *ui.Context, p Project) {
	t := c.Theme()
	selected := p.ID == a.selectedProjectID
	ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Padding(8, 8).Radius(6).Gap(6).
			Label("sidebar project " + p.Name).Tooltip(p.Name + "\n" + p.Host() + "\n" + p.Path).Children(func() {
			ui.Icon(c, iconFolder).FontSize(13).TextColor(t.TextMuted).Shrink(0)
			name := ui.Text(c, p.Name).FontSize(13).FontWeight(500).TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
			if selected {
				name.Bold()
			}
			if a.sidebarWidth >= defaultSidebarWidth {
				ui.Text(c, p.Host()).FontSize(11).TextColor(t.TextMuted).SingleLine().MaxWidth(76).Tooltip(p.Host())
			}
		})
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("新建聊天").Disabled(a.stopping).Chosen() {
				a.newChatForProject(p.ID)
			}
			m.Separator()
			if m.Item("编辑路径").Disabled(a.projectSaving).Chosen() {
				a.openProjectModal()
				a.openProjectPathEdit(p)
			}
			if m.Item("重命名").Disabled(a.projectSaving).Chosen() {
				a.openRename(renameProjectKind, p.ID, p.Name)
			}
			m.Separator()
			if m.Item("删除").Disabled(a.projectSaving).Chosen() {
				a.requestDeleteProject(p.ID)
			}
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.selectProject(p.ID)
		}
		iconButton(c, iconPlus, "new chat project "+p.ID, "新建聊天\n"+p.Name, a.stopping,
			func() { a.newChatForProject(p.ID) })
	})
}
