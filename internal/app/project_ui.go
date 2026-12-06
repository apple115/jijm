package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// inlineFieldError draws one field's failure directly under the field, so
// a refused submit explains itself where the value lives. An empty text
// draws nothing.
func inlineFieldError(c *ui.Context, label, text string) {
	if text == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Label(label).Children(func() {
		ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().
			MinWidth(0).Grow(1).Tooltip(text)
	})
}

// machineStatusColor gives the state the same weight the sidebar uses.
func (a *App) machineStatusColor(t *ui.Theme, machine string) ui.Color {
	name := formMachine(machine)
	if name == "local" {
		return t.TextMuted
	}
	for _, m := range a.machines {
		if m.Name == name {
			return machineColor(t, m)
		}
	}
	return t.TextMuted
}

// projectTargetStatusColor keeps a host status as quiet as a local one and
// an hc machine's as loud as the sidebar draws it.
func (a *App) projectTargetStatusColor(t *ui.Theme, machine, hostID string) ui.Color {
	if a.remoteProjectHostID(machine, hostID) != "" {
		return t.TextMuted
	}
	return a.machineStatusColor(t, machine)
}

// projectPathEditPanel is the page body while a path is edited: the
// fixed machine, a read-only path with the directory chooser, and the
// error the last save showed. The path is never typed by hand.
func (a *App) projectPathEditPanel(c *ui.Context) {
	t := c.Theme()
	d := &a.projectPathEdit
	p, _ := a.projectByID(d.id)
	if d.hostID != "" {
		a.ensureProjectHostLink(d.hostID)
	}
	summary, summaryTip := a.projectTargetSummary(d.machine, d.hostID)
	ready, _ := a.projectTargetReady(d.machine, d.hostID)

	ui.Column(c).Gap(10).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, jui.IconPencil).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("编辑路径")
			ui.Text(c, p.Name).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1).Tooltip(p.Name)
			ui.Icon(c, jui.IconServer).FontSize(11).TextColor(t.TextMuted).Shrink(0).Tooltip("机器")
			ui.Text(c, summary).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
				SingleLine().MaxWidth(160).Label("project path machine").
				Tooltip(summaryTip)
		})
		a.projectDirectoryRow(c, "project edit path", "browse project edit path", d.machine, d.hostID, a.openProjectPathPicker)
		if d.err != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger)
				ui.Text(c, d.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
					SingleLine().MinWidth(0).Grow(1).Label("project path error").Tooltip(d.err)
			})
		}
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			jui.IconButton(c, jui.IconEsc, "cancel project path", "取消",
				a.projectSaving, a.closeProjectPathEdit)
			jui.IconButton(c, jui.IconCheck, "save project path", "保存",
				a.projectSaving || !ready ||
					strings.TrimSpace(a.projectForm.Path) == "",
				a.saveProjectPath)
		})
	})
}

// settingsProjects is the project manager page. It keeps the old dialog's
// order — one inline editor, then the list — and the wider settings column
// gives the rows and fields the measure the dialog never had.
func (a *App) settingsProjects(c *ui.Context) {
	t := c.Theme()
	creating := &a.projectCreating
	panel := ui.Column(c).FillWidth().Gap(20).Label("projects page")
	wasSaving := ui.Local(panel, "saving", func() bool { return false })
	if *wasSaving && !a.projectSaving && a.projectForm.Path == "" && a.projectForm.Name == "" {
		*creating = false
	}
	*wasSaving = a.projectSaving
	panel.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d 个项目", len(a.projects))).
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
				Label("project count")
			ui.Spacer(c)
			btn := actionButton(c, actionNeutral, "新建项目", "new project", "新建项目",
				a.projectSaving || *creating || a.projectPathEdit.open || a.projectPathEdit.renameOpen,
				func() { *creating = true })
			btn.BorderWidth(0.5).BorderColor(t.Border)
		})
		switch {
		case a.projectPathEdit.open:
			a.projectEditorCard(c, "编辑路径", func() { a.projectPathEditPanel(c) })
		case a.projectPathEdit.renameOpen:
			a.projectEditorCard(c, "重命名", func() { a.projectRenamePanel(c) })
		case *creating:
			a.projectEditorCard(c, "新建项目", func() { a.projectCreateForm(c, t) })
		}
		a.projectList(c, t)
	})
}

// projectEditorCard frames the one inline form the page shows, so the list
// below keeps its place while a project is created or edited.
func (a *App) projectEditorCard(c *ui.Context, title string, body func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(10).Padding(12).Radius(8).
		Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).
		Label("project editor " + title).Children(func() {
		settingsGroupHeading(c, title)
		body()
	})
}

// projectList draws the rows or the empty state. The settings content is
// already a scroll view, so a long list scrolls with the page.
func (a *App) projectList(c *ui.Context, t *ui.Theme) {
	ui.Column(c).FillWidth().Gap(2).Label("settings project list").Children(func() {
		projects := a.filteredProjects()
		if len(projects) == 0 {
			ui.Column(c).FillWidth().Padding(24, 16).Center().Gap(6).Children(func() {
				switch {
				case a.projectsLoading:
					a.spinner(c, "projects", t.TextMuted)
				case cleanName(a.sidebarFilter) != "":
					ui.Icon(c, jui.IconSearch).FontSize(20).TextColor(t.TextMuted).Label("no matching projects")
					ui.Text(c, "没有匹配的项目").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
					if ui.Button(c, "清空过滤").Label("clear project filter").
						FontSize(textSize(textInterface, 0)).Padding(3, 8).Radius(6).Clicked() {
						a.sidebarFilter = ""
					}
				default:
					ui.Icon(c, jui.IconFolder).FontSize(20).TextColor(t.TextMuted).Label("empty projects")
					ui.Text(c, "还没有项目").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
					ui.Text(c, "点「新建项目」选一个目录开始").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
				}
			})
			return
		}
		keys := make([]string, len(projects))
		for i, p := range projects {
			keys[i] = "settings-project:" + p.ID
		}
		tr := a.listExitTransition(c, "settings-projects:"+cleanName(a.sidebarFilter), keys, jui.ListRowExitTransition)
		for _, p := range projects {
			a.projectSettingsRow(c, p, tr)
		}
	})
}

// projectCreateForm is the create body: name, machine, directory, then the
// one submit that explains itself. Every refusal is under its field; the
// footer repeats the first reason beside the disabled action.
func (a *App) projectCreateForm(c *ui.Context, t *ui.Theme) {
	a.prefillProjectCreateName()
	ui.Column(c).Gap(10).FillWidth().Shrink(0).Label("new project form").Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconHash).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("名称")
				nameInput := ui.TextInput(c, &a.projectForm.Name).Label("project name").
					Tooltip("名称；留空时使用目录名").Placeholder("目录名").
					FontSize(textSize(textInterface, 0)).BorderWidth(0.5).MinWidth(0).Grow(1).AutoFocus().Disabled(a.projectSaving)
				if nameInput.Changed() {
					a.projectPathEdit.createNameTouched = true
					a.projectPathEdit.createNameErr = ""
				}
				a.projectPathEdit.createNameFocused = nameInput.Focused()
			})
			inlineFieldError(c, "project name error", a.projectCreateNameError())
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, jui.IconServer).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("机器")
			a.projectTargetChooser(c, t)
			status, statusTip := a.projectTargetStatus(a.projectForm.Machine, a.projectForm.HostID)
			ui.Text(c, status).FontSize(textSize(textInterface, 0)).
				TextColor(a.projectTargetStatusColor(t, a.projectForm.Machine, a.projectForm.HostID)).
				Shrink(0).SingleLine().Tooltip(statusTip)
		})
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			a.projectDirectoryRow(c, "project path", "browse project path",
				a.projectForm.Machine, a.projectForm.HostID, a.openCreatePathPicker)
			inlineFieldError(c, "project path error", a.projectCreatePathError())
		})
		reason := a.projectCreateReason()
		if reason == "" && a.projectSaving {
			reason = "正在创建项目"
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if a.projectSaving {
				a.spinner(c, "saving-project", t.TextMuted)
			}
			if reason != "" {
				ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
					MinWidth(0).Grow(1).Label("create project reason").Tooltip(reason)
			} else {
				ui.Spacer(c)
			}
			jui.IconButton(c, jui.IconEsc, "cancel new project", "取消新建", a.projectSaving,
				func() { a.projectCreating = false })
			tip := "新建项目"
			if reason != "" {
				tip += "\n" + reason
			}
			jui.IconButton(c, jui.IconCheck, "create project", tip, reason != "", a.createProject)
		})
	})
}

// projectRenamePanel renames one project in place. The name is the only
// field, and its error is drawn under it; the save stays disabled with the
// reason beside it until the name is usable.
func (a *App) projectRenamePanel(c *ui.Context) {
	t := c.Theme()
	st := &a.projectPathEdit
	ui.Column(c).Gap(10).FillWidth().Shrink(0).Label("rename project form").Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconPencil).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip("重命名")
				in := ui.TextInput(c, &st.renameName).Label("rename project name").
					Tooltip("项目名称").FontSize(textSize(textInterface, 0)).BorderWidth(0.5).MinWidth(0).Grow(1).
					AutoFocus().Disabled(a.projectSaving)
				if in.Changed() {
					st.renameErr = ""
				}
				if in.Submitted() {
					a.saveProjectRename()
				}
			})
			errText := a.projectRenameError()
			if errText == "" {
				errText = st.renameErr
			}
			inlineFieldError(c, "rename project error", errText)
		})
		reason := a.projectRenameReason()
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if a.projectSaving {
				a.spinner(c, "saving-project", t.TextMuted)
			}
			if reason != "" {
				ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
					MinWidth(0).Grow(1).Label("rename project reason").Tooltip(reason)
			} else {
				ui.Spacer(c)
			}
			jui.IconButton(c, jui.IconEsc, "cancel project rename", "取消重命名", a.projectSaving,
				a.closeProjectRename)
			tip := "保存名称"
			if reason != "" {
				tip += "\n" + reason
			}
			jui.IconButton(c, jui.IconCheck, "save project rename", tip, reason != "", a.saveProjectRename)
		})
	})
}

// Keep directory values selectable and copyable, without an empty input box.
// The browse action is only offered where the directory can actually be
// read: this machine, an hc machine, or a paired host that is online.
func (a *App) projectDirectoryRow(c *ui.Context, label, browseLabel, machine, hostID string, browse func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(34).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, jui.IconFolder).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0)
		summary, summaryTip := a.projectTargetSummary(machine, hostID)
		tip := strings.TrimSpace(a.projectForm.Path)
		if tip == "" {
			tip = "选择目录\n" + summary
		}
		ui.TextInputBase(c, &a.projectForm.Path).Label(label).ReadOnly(true).
			FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted).Padding(5, 0).
			MinWidth(0).Grow(1).Tooltip(tip)
		ready, reason := a.projectTargetReady(machine, hostID)
		browseTip := "选择目录\n" + summary
		if detail := strings.TrimSpace(summaryTip); detail != "" {
			browseTip = "选择目录\n" + detail
		}
		if reason != "" {
			browseTip += "\n" + reason
		}
		jui.IconButton(c, jui.IconFolder, browseLabel, browseTip,
			a.projectSaving || !ready, browse)
	})
}

// projectTargetChooser is the create form's target control: this machine,
// every paired jijm host, then legacy hc machines. The choice keeps its
// identity kind, so a host is never stored as a machine name.
func (a *App) projectTargetChooser(c *ui.Context, t *ui.Theme) {
	choice := a.projectFormTargetKey()
	if id := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); id != "" {
		a.ensureProjectHostLink(id)
	}
	sel := ui.SelectBase(c, &choice)
	trigger := sel.Trigger.Label("machine").Tooltip("项目所在机器或 host").
		FontSize(textSize(textInterface, 0)).BorderWidth(0.5).MinWidth(0).Grow(1).Disabled(a.projectSaving)
	trigger.Children(func() {
		ui.Text(c, a.projectTargetLabel(choice)).FontSize(textSize(textInterface, 0)).TextColor(t.Text).
			SingleLine().MinWidth(0).Grow(1)
		ui.Icon(c, jui.IconChevronDown).FontSize(9).TextColor(t.TextMuted).Shrink(0)
	})
	if trigger.Hovered() && !a.projectSaving {
		trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		for _, opt := range a.projectTargetOptions() {
			item := sel.Item(opt.key).Padding(4, 6).Radius(4).
				Label("project target " + opt.key).Tooltip(opt.label)
			if item.Highlighted() {
				item.Background(t.SurfaceHover)
			}
			item.Children(func() {
				ui.Icon(c, jui.IconServer).FontSize(11).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, opt.label).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().Grow(1)
				if opt.hostID != "" {
					word, _, _ := projectHostStatus(opt.hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
					ui.Text(c, word).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Shrink(0)
				}
			})
		}
	})
	if sel.Trigger.Changed() {
		a.applyProjectTarget(choice)
	}
}

// projectSettingsRow is one project plus its rename and delete glyphs. The
// row itself selects the project; the glyphs are siblings so the clicks
// never nest. The path is shown read-only, and a remote project names its
// machine.
func (a *App) projectSettingsRow(c *ui.Context, p Project, tr ui.ElementTransition) {
	t := c.Theme()
	selected := p.ID == a.selectedProjectID
	color := t.TextMuted
	if selected {
		color = t.Text
	}
	hostLabel := projectHostLabel(p, a.localDeviceID(), a.hostDisplayName)
	unpaired := projectHostUnpaired(p, a.localDeviceID(), a.remoteHostStates())
	hostText, hostTip, hostWidth := hostLabel, hostLabel, float32(100)
	rowTip := p.Name + "\n" + hostLabel
	if unpaired {
		hostText += projectHostUnpairedSuffix
		hostTip = hostText + "\n" + projectHostUnpairedModalTip
		hostWidth = 130
		rowTip += "\n" + projectHostUnpairedModalTip
	}
	if hostID := a.remoteProjectHostID(p.Machine, p.HostID); hostID != "" {
		// The row's visible text keeps its host label; the state is one
		// more line in the tooltip.
		word, tip, _ := projectHostStatus(hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		rowTip += "\n" + word
		if !unpaired {
			hostTip = hostLabel + "\n" + tip
		}
	}
	rowTip += "\n" + p.Path

	ui.Row(c).Key("settings-project:" + p.ID).Transition(tr).
		FillWidth().Gap(4).AlignItems(ui.Center).Padding(4).Children(func() {
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Padding(6, 4).Radius(4).Gap(10).
			Label("project row " + p.Name).Tooltip(rowTip).Children(func() {
			glyph := jui.IconFolder
			if selected {
				glyph = jui.IconCheck
			}
			ui.Icon(c, glyph).FontSize(14).TextColor(color).Shrink(0)
			ui.Column(c).Gap(5).MinWidth(0).Grow(1).Children(func() {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, p.Name).FontSize(textSize(textInterface, 1)).TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
					host := ui.Text(c, hostText).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
						SingleLine().MaxWidth(hostWidth).Tooltip(hostTip)
					// "local" also names the composer's host; give this
					// row's copy its own accessibility handle so it stays
					// scoped to the project.
					if hostText == "local" {
						host.Label("project host " + p.Name)
					}
				})
				ui.Text(c, p.Path).FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
					Font("monospace").SingleLine().MinWidth(0).Tooltip(p.Path)
			})
		})
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("编辑路径").Icon(jui.IconFolderMenu).Chosen() {
				a.openProjectPathEdit(p)
			}
			if m.Item("重命名").Icon(jui.IconPencilMenu).Chosen() {
				a.openProjectRename(p)
			}
			m.Separator()
			del := m.Item("删除").Icon(jui.IconTrashMenu).Danger()
			if del.Chosen() {
				a.requestDeleteProject(p.ID)
			}
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.selectProject(p.ID)
		}
		jui.IconButton(c, jui.IconFolder, "edit path project "+p.Name, "编辑路径",
			a.projectSaving, func() { a.openProjectPathEdit(p) })
		jui.IconButton(c, jui.IconPencil, "rename project "+p.Name, "重命名项目",
			a.projectSaving, func() { a.openProjectRename(p) })
		jui.IconButton(c, jui.IconTrash, "delete project "+p.Name, "删除项目",
			a.projectSaving, func() { a.requestDeleteProject(p.ID) })
	})
}
