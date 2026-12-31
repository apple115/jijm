package app

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func inlineFieldError(label, text string) {
	if text == "" {
		return
	}

	ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Label(label).Children(func() {
		ui.Icon(jui.IconAlert).Style(s.FontSize(16), s.TextColor(s.Palette.Danger), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(text)
	})
}

func (a *App) machineStatusColor(t *ui.Theme, machine string) s.Color {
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

func (a *App) projectTargetStatusColor(t *ui.Theme, machine, hostID string) s.Color {
	if a.remoteProjectHostID(machine, hostID) != "" {
		return t.TextMuted
	}
	return a.machineStatusColor(t, machine)
}

func (a *App) projectPathEditPanel() {
	d := &a.projectPathEdit
	p, _ := a.projectByID(d.id)
	if d.hostID != "" {
		a.ensureProjectHostLink(d.hostID)
	}
	ready, _ := a.projectTargetReady(d.machine, d.hostID)
	pathErr := sel(a, func() string { return a.projectPathEdit.err })

	ui.Column().Style(s.Gap(jui.Space16), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
			settingsIconBox(jui.IconPencil, s.Palette.TextMuted)
			ui.Text(p.Name).Style(s.FontSize(textSize(textInterface, 3)), s.FontWeight(500), s.TextColor(settingsTextPrimary(ui.Current().Theme())), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(p.Name)
		})
		a.projectDirectoryRow("project edit path", "browse project edit path", d.machine, d.hostID, a.openProjectPathPicker)
		ui.Dynamic(func() {
			inlineFieldError("project path error", pathErr.Get())
		})
		ui.Row().Style(s.Gap(jui.Space4), s.Justify(s.End)).Children(func() {
			machineIconButton(jui.IconEsc, "cancel project path", i18n.T("Cancel", "取消"),
				a.projectSaving, func() {
					a.closeProjectPathEdit()
					a.publishUI()
				})
			machineIconButton(jui.IconCheck, "save project path", i18n.T("Save", "保存"),
				a.projectSaving || !ready ||
					strings.TrimSpace(a.projectForm.Path) == "",
				func() {
					a.saveProjectPath()
					a.publishUI()
				})
		})
	})
}

func (a *App) projectCreateForm(t *ui.Theme, showTarget bool) {
	a.prefillProjectCreateName()
	nameSig := a.bindString(&a.projectForm.Name)
	nameErr := sel(a, func() string {
		if !a.projectPathEdit.createNameTouched && a.projectPathEdit.createNameErr == "" {
			return ""
		}
		return a.projectCreateNameError()
	})
	pathErr := sel(a, func() string {
		if strings.TrimSpace(a.projectForm.Path) == "" && a.projectPathEdit.createErr == "" {
			return ""
		}
		return a.projectCreatePathError()
	})
	reason := sel(a, func() string { return a.projectCreateReason() })
	ui.Column().Style(s.Gap(jui.Space16), s.Width(s.Fill), s.NoShrink(true)).Label("new project form").Children(func() {
		if showTarget {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				settingsIconBox(jui.IconServer, s.Palette.TextMuted)
				a.projectTargetChooser()
				status, statusTip := a.projectTargetStatus(a.projectForm.Machine, a.projectForm.HostID)
				if status != "" && status != a.projectTargetLabel(a.projectFormTargetKey()) {
					ui.Text(status).Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(a.projectTargetStatusColor(t, a.projectForm.Machine, a.projectForm.HostID)), s.NoShrink(true), s.SingleLine(true)).Tooltip(statusTip)
				}
			})
		}
		if hostID := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); hostID != "" {
			a.ensureHostEnvironments(hostID)
			if envs := a.hostEnvs[hostID]; len(envs) > 1 {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					settingsIconBox(jui.IconTerminal, s.Palette.TextMuted)
					for _, env := range envs {
						e := env
						active := a.projectForm.Env == e.ID || (a.projectForm.Env == "" && e.Default)
						bg := func() s.Color {
							if active {
								return settingsSurfaceHover(ui.Current().Theme())
							}
							return s.Palette.Background.Alpha(0)
						}
						weight := 400
						if active {
							weight = 500
						}
						ui.Button(e.Label).Label("project env "+e.ID).
							Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(s.Weight(weight)), s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
								s.Background(bg), s.Hover(s.Background(settingsSurfaceHover(ui.Current().Theme())))).
							OnClick(func() {
								if a.projectForm.Env != e.ID {
									a.projectForm.Env = e.ID
									a.projectForm.Path = ""
									a.publishUI()
								}
							})
					}
				})
			}
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			a.projectDirectoryRow("project path", "browse project path",
				a.projectForm.Machine, a.projectForm.HostID, a.openCreatePathPicker)
			ui.Dynamic(func() {
				inlineFieldError("project path error", pathErr.Get())
			})
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
				settingsIconBox(jui.IconHash, s.Palette.TextMuted)
				ui.TextInput(nameSig).Placeholder(i18n.T("Folder name", "目录名")).OnChange(func() {
					a.projectPathEdit.createNameTouched = true
					a.projectPathEdit.createNameErr = ""
					a.syncBindings()
					a.publishUI()
				}).OnFocus(func(in bool) {
					a.projectPathEdit.createNameFocused = in
				}).Label("project name").
					Style(s.FontSize(textSize(textInterface, 2)), s.BorderWidth(0), s.Background(machineFieldBackground(t)), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36)).Disabled(a.projectSaving)
			})
			ui.Dynamic(func() {
				inlineFieldError("project name error", nameErr.Get())
			})
		})
		ui.Dynamic(func() {
			r := reason.Get()
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
				if a.projectSaving {
					a.spinner("saving-project", s.Palette.TextMuted)
				}
				ui.Spacer()
				machineButton(machineButtonNeutral, i18n.T("Cancel", "取消"), "cancel new project", "", a.projectSaving, func() {
					a.closeProjectCreate()
					a.publishUI()
				})
				tip := i18n.T("New project", "新建项目")
				if r != "" {
					tip += "\n" + r
				}
				machineButton(machineButtonPrimary, i18n.T("Create project", "创建项目"), "create project", tip, a.projectSaving, func() {
					a.projectPathEdit.createNameTouched = true
					a.createProject()
					a.publishUI()
				})
			})
		})
	})
}

func (a *App) projectRenamePanel() {
	st := &a.projectPathEdit
	nameSig := a.bindString(&st.renameName)
	errText := sel(a, func() string {
		text := a.projectRenameError()
		if text == "" {
			return a.projectPathEdit.renameErr
		}
		return text
	})
	hasErr := sel(a, func() bool {
		return a.projectRenameError() != "" || a.projectPathEdit.renameErr != ""
	})
	reason := sel(a, func() string { return a.projectRenameReason() })
	ui.Column().Style(s.Gap(jui.Space16), s.Width(s.Fill), s.NoShrink(true)).Label("rename project form").Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
				settingsIconBox(jui.IconPencil, s.Palette.TextMuted)
				ui.TextInput(nameSig).OnChange(func() {
					st.renameErr = ""
					a.syncBindings()
					a.publishUI()
				}).OnSubmit(func() {
					a.saveProjectRename()
					a.publishUI()
				}).Label("rename project name").
					Tooltip(i18n.T("Project name", "项目名称")).
					Style(s.FontSize(textSize(textInterface, 2)), s.BorderWidth(0), s.Background(machineFieldBackground(ui.Current().Theme())), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36)).
					AutoFocus().Disabled(a.projectSaving)
			})
			ui.Show(hasErr, func() {
				ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(16), s.TextColor(s.Palette.Danger), s.NoShrink(true))
					ui.Text(errText).Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(errText)
				})
			})
		})
		ui.Dynamic(func() {
			r := reason.Get()
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
				if a.projectSaving {
					a.spinner("saving-project", s.Palette.TextMuted)
				}
				if r != "" {
					ui.Text(r).Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Label("rename project reason").Tooltip(r)
				} else {
					ui.Spacer()
				}
				machineIconButton(jui.IconEsc, "cancel project rename", i18n.T("Cancel", "取消"), a.projectSaving,
					func() {
						a.closeProjectRename()
						a.publishUI()
					})
				tip := i18n.T("Save name", "保存名称")
				if r != "" {
					tip += "\n" + r
				}
				machineIconButton(jui.IconCheck, "save project rename", tip, r != "", func() {
					a.saveProjectRename()
					a.publishUI()
				})
			})
		})
	})
}

func (a *App) projectDirectoryRow(label, browseLabel, machine, hostID string, browse func()) {
	t := ui.Current().Theme()
	ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
		settingsIconBox(jui.IconFolder, s.Palette.TextMuted)
		summary, summaryTip := a.projectTargetSummary(machine, hostID)
		fieldTip := strings.TrimSpace(a.projectForm.Path)
		if fieldTip == "" {
			fieldTip = i18n.T("Select directory", "选择目录")
		}
		if summaryTip != "" {
			fieldTip += "\n" + summaryTip
		}
		ui.TextInputBase(a.bindString(&a.projectForm.Path)).ReadOnly(true).Label(label).
			Style(s.FontSize(textSize(textCode, 2)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted), s.BorderWidth(0), s.Background(machineFieldBackground(t)), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36)).Tooltip(fieldTip)
		_, reason := a.projectTargetReady(machine, hostID)
		browseTip := i18n.T("Select directory", "选择目录") + "\n" + summary
		if detail := strings.TrimSpace(summaryTip); detail != "" {
			browseTip = i18n.T("Select directory", "选择目录") + "\n" + detail
		}
		if reason != "" {
			browseTip += "\n" + reason
		}
		machineButton(machineButtonSoft, i18n.T("Select directory", "选择目录"), browseLabel, browseTip, a.projectSaving, func() {
			browse()
			a.publishUI()
		})
	})
}

func (a *App) projectTargetChooser() {
	t := ui.Current().Theme()
	choice := ui.NewSignal(a.projectFormTargetKey())
	if id := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); id != "" {
		a.ensureProjectHostLink(id)
	}
	sel := ui.SelectBase(choice)
	trigger := sel.Trigger.Label("machine").Tooltip(i18n.T("Machine or host for this project", "项目所在机器或 host")).
		Style(s.FontSize(textSize(textInterface, 2)), s.BorderWidth(0), s.Background(machineFieldBackground(t)), s.Radius(jui.RadiusSM), s.Height(36), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Hover(s.Background(settingsSurfaceHover(t)))).Disabled(a.projectSaving)
	trigger.Children(func() {
		ui.Text(func() string { return a.projectTargetLabel(choice.Get()) }).Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
		ui.Icon(jui.IconChevronDown).Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	trigger.OnChange(func() {
		a.applyProjectTarget(choice.Peek())
		choice.Set(a.projectFormTargetKey())
		a.publishUI()
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusMD), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		row := 0
		ui.For(a.projectTargetOptions(), func(opt projectTargetOption) string { return opt.key }, func(opt projectTargetOption) {
			i := row
			row++
			item := sel.Item(opt.key).Style(s.Height(36), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)), s.When(func() bool {
				return choice.Get() == opt.key
			}, s.Background(s.Palette.SurfaceHover)), jui.ItemStagger(i), jui.ItemColorMotion()).
				Label("project target " + opt.key).Tooltip(opt.label)
			item.Children(func() {
				ui.Icon(jui.IconServer).Style(s.FontSize(18), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(opt.label).Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1))
				if opt.hostID != "" {
					word, _, _ := projectHostStatus(opt.hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
					ui.Text(word).Style(s.FontSize(textSize(textInterface, 1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				}
			})
		})
	})
}

func (a *App) projectSettingsRow(p Project, tr s.Attr) {
	t := ui.Current().Theme()
	selected := p.ID == a.selectedProjectID
	iconColor := settingsTextSecondary(t)
	glyph := jui.IconFolder
	if selected {
		iconColor = settingsTextPrimary(t)
		glyph = jui.IconCheck
	}
	rowTip := p.Name + "\n" + p.Path
	if hostID := a.remoteProjectHostID(p.Machine, p.HostID); hostID != "" {
		word, tip, _ := projectHostStatus(hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		if word != "" {
			rowTip += "\n" + word
		}
		if tip != "" {
			rowTip += "\n" + tip
		}
	}

	rowEl := ui.Row().Key("settings-project:"+p.ID).Style(tr).
		Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center), s.Padding(jui.Space4)).Group()
	rowEl.Children(func() {
		b := ui.ButtonBase().Style(s.MinWidth(0), s.Grow(1), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space12), s.Align(s.Center),
			s.Hover(s.Background(settingsSurfaceHover(t))),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Colors: true})).
			Label("project row " + p.Name).Tooltip(rowTip).Children(func() {
			settingsIconBox(glyph, iconColor)
			ui.Column().Style(s.Gap(jui.Space4), s.MinWidth(0), s.Grow(1)).Children(func() {
				ui.Text(p.Name).Style(s.FontSize(textSize(textInterface, 3)), s.FontWeight(500), s.TextColor(settingsTextPrimary(t)), s.SingleLine(true), s.MinWidth(0)).Tooltip(p.Name)
				ui.Text(p.Path).Style(s.FontSize(textSize(textCode, 2)), s.TextColor(settingsTextSecondary(t)), s.Font("monospace"), s.SingleLine(true), s.MinWidth(0)).Tooltip(p.Path)
			})
		})
		b.ContextMenu(func(m *ui.Menu) {
			m.Style(jui.MenuStyle())
			m.Item("编辑路径").Icon(jui.IconFolderMenu).OnClick(func() {
				a.openProjectPathEdit(p)
				a.publishUI()
			})
			m.Item("重命名").Icon(jui.IconPencilMenu).OnClick(func() {
				a.openProjectRename(p)
				a.publishUI()
			})
			m.Separator()
			m.Item("删除").Icon(jui.IconTrashMenu).Danger().OnClick(func() {
				a.requestDeleteProjectFrom(p.ID, confirmAnchorProjectRow)
				a.publishUI()
			})
		})
		b.OnClick(func() {
			a.selectProject(p.ID)
			a.publishUI()
		})
		settingsRevealActions(func() {
			machineIconButton(jui.IconFolder, "edit path project "+p.Name, i18n.T("Edit path", "编辑路径"),
				a.projectSaving, func() {
					a.openProjectPathEdit(p)
					a.publishUI()
				})
			machineIconButton(jui.IconPencil, "rename project "+p.Name, i18n.T("Rename project", "重命名项目"),
				a.projectSaving, func() {
					a.openProjectRename(p)
					a.publishUI()
				})
			machineIconButton(jui.IconTrash, "delete project "+p.Name, i18n.T("Delete project", "删除项目"),
				a.projectSaving, func() {
					a.requestDeleteProjectFrom(p.ID, confirmAnchorProjectRow)
					a.publishUI()
				})
		})
		machineIconButton(jui.IconPlus, "project new chat "+p.Name, i18n.T("New chat", "新建对话"), a.projectSaving, func() {
			a.newChatForProject(p.ID)
			a.publishUI()
		})
	})
	a.confirmDeletePopover(rowEl, confirmAnchorProjectRow, deleteProjectKind, p.ID, "", ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 8})
}
