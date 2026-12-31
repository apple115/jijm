package app

import (
	"fmt"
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

	ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Label(label).Children(func() {
		ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(text)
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
	summary, summaryTip := a.projectTargetSummary(d.machine, d.hostID)
	ready, _ := a.projectTargetReady(d.machine, d.hostID)
	pathErr := sel(a, func() string { return a.projectPathEdit.err })

	ui.Column().Style(s.Gap(jui.Space12), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconPencil).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(16), s.NoShrink(true)).Tooltip("编辑路径")
			ui.Text(p.Name).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(p.Name)
			ui.Icon(jui.IconServer).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).Tooltip("机器")
			ui.Text(summary).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(160)).Label("project path machine").
				Tooltip(summaryTip)
		})
		a.projectDirectoryRow("project edit path", "browse project edit path", d.machine, d.hostID, a.openProjectPathPicker)
		ui.Dynamic(func() {
			inlineFieldError("project path error", pathErr.Get())
		})
		ui.Row().Style(s.Gap(jui.Space8), s.Justify(s.End)).Children(func() {
			jui.IconButton(jui.IconEsc, "cancel project path", "取消",
				a.projectSaving, func() {
					a.closeProjectPathEdit()
					a.publishUI()
				})
			jui.IconButton(jui.IconCheck, "save project path", "保存",
				a.projectSaving || !ready ||
					strings.TrimSpace(a.projectForm.Path) == "",
				func() {
					a.saveProjectPath()
					a.publishUI()
				})
		})
	})
}

func (a *App) settingsProjects() {
	c := ui.Current()
	t := c.Theme()
	pageKey := sel(a, func() string {
		out := fmt.Sprintf("%t|%t|%t|%t|%t|%d|%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%v",
			a.projectCreating, a.projectPathEdit.open, a.projectPathEdit.renameOpen,
			a.projectSaving, a.projectsLoading, len(a.projects), len(a.hostEnvs[a.projectForm.HostID]),
			a.sidebarFilter,
			a.projectForm.Machine, a.projectForm.HostID, a.projectForm.Env, a.projectForm.Path,
			a.projectPathEdit.id, a.projectPathEdit.machine, a.projectPathEdit.hostID,
			a.selectedProjectID, a.remoteHostStates())
		for _, p := range a.projects {
			out += fmt.Sprintf("|%s:%s:%s:%s:%s:%s", p.ID, p.Name, p.Path, p.Machine, p.HostID, p.Env)
		}
		return out
	})
	ui.Watch(sel(a, func() bool { return a.projectSaving }).Get, func(saving, prev bool) {
		if prev && !saving && a.projectForm.Path == "" && a.projectForm.Name == "" {
			a.projectCreating = false
			a.publishUI()
		}
	})
	ui.DynamicOn(pageKey.Get, func(string) {
		panel := ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space24)).Label("projects page")
		panel.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Text(i18n.Tf("%d projects", "%d 个项目", len(a.workProjects()))).
					Style(s.FontSize(14), s.TextColor(settingsTextSecondary(t)), s.SingleLine(true), s.NoShrink(true)).
					Label("project count")
				ui.Spacer()
				btn := actionButton(actionPrimary, i18n.T("New project", "新建项目"), "new project", "",
					a.projectSaving || a.projectCreating || a.projectPathEdit.open || a.projectPathEdit.renameOpen,
					func() {
						a.projectCreating = true
						a.publishUI()
					})
				btn.Style(s.Height(36), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(settingsAccent(t)))
			})
			switch {
			case a.projectPathEdit.open:
				a.projectEditorCard("编辑路径", func() { a.projectPathEditPanel() })
			case a.projectPathEdit.renameOpen:
				a.projectEditorCard("重命名", func() { a.projectRenamePanel() })
			case a.projectCreating:
				a.projectEditorCard("新建项目", func() { a.projectCreateForm(t) })
			}
			a.projectList()
		})
	})
}

func (a *App) projectEditorCard(title string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Padding(jui.Space16, 0)).
		Label("project editor " + title).Children(func() {
		settingsGroupHeading(title)
		body()
	})
}

func (a *App) projectList() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Label("settings project list").Children(func() {
		projects := a.filteredProjects()
		if len(projects) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space24, jui.Space16), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
				switch {
				case a.projectsLoading:
					a.spinner("projects", s.Palette.TextMuted)
				case cleanName(a.sidebarFilter) != "":
					ui.Icon(jui.IconSearch).Style(s.FontSize(20), s.TextColor(s.Palette.TextMuted)).Label("no matching projects")
					ui.Text("没有匹配的项目").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
					ui.Button("清空过滤").Label("clear project filter").
						Style(s.FontSize(textSize(textInterface, 0)), s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM)).OnClick(func() {
						a.sidebarFilter = ""
						a.publishUI()
					})
				default:
					ui.Icon(jui.IconFolder).Style(s.FontSize(20), s.TextColor(s.Palette.TextMuted)).Label("empty projects")
					ui.Text("还没有项目").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
					ui.Text("点「新建项目」选一个目录开始").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
				}
			})
			return
		}
		tr := jui.ListRowExitMotion()
		for _, p := range projects {
			a.projectSettingsRow(p, tr)
		}
	})
}

func (a *App) projectCreateForm(t *ui.Theme) {
	a.prefillProjectCreateName()
	nameSig := a.bindString(&a.projectForm.Name)
	// Errors stay hidden until the user interacts or a create attempt
	// fails: a fresh form shows no red at all (clean, not noisy).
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
	ui.Column().Style(s.Gap(jui.Space12), s.Width(s.Fill), s.NoShrink(true)).Label("new project form").Children(func() {
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconServer).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(16), s.NoShrink(true)).Tooltip("机器")
			a.projectTargetChooser()
			status, statusTip := a.projectTargetStatus(a.projectForm.Machine, a.projectForm.HostID)
			ui.Text(status).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(a.projectTargetStatusColor(t, a.projectForm.Machine, a.projectForm.HostID)), s.NoShrink(true), s.SingleLine(true)).Tooltip(statusTip)
		})
		if hostID := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); hostID != "" {
			a.ensureHostEnvironments(hostID)
			if envs := a.hostEnvs[hostID]; len(envs) > 1 {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconTerminal).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(16), s.NoShrink(true)).Tooltip("环境")
					for _, env := range envs {
						e := env
						active := a.projectForm.Env == e.ID || (a.projectForm.Env == "" && e.Default)
						bg := s.Palette.Surface
						if active {
							bg = s.Palette.SurfaceHover
						}
						ui.Button(e.Label).Label("project env "+e.ID).
							Style(s.FontSize(textSize(textInterface, -1)), s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS), s.BorderWidth(0.5), s.Background(bg)).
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
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconHash).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(16), s.NoShrink(true)).Tooltip("名称")
				ui.TextInput(nameSig).Placeholder("目录名").OnChange(func() {
					a.projectPathEdit.createNameTouched = true
					a.projectPathEdit.createNameErr = ""
					a.syncBindings()
					a.publishUI()
				}).OnFocus(func(in bool) {
					a.projectPathEdit.createNameFocused = in
				}).Label("project name").
					Style(s.FontSize(textSize(textInterface, 0)), s.BorderWidth(0.5), s.MinWidth(0), s.Grow(1)).Disabled(a.projectSaving)
			})
			ui.Dynamic(func() {
				inlineFieldError("project name error", nameErr.Get())
			})
		})
		ui.Dynamic(func() {
			r := reason.Get()
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				if a.projectSaving {
					a.spinner("saving-project", s.Palette.TextMuted)
				}
				ui.Spacer()
				actionButton(actionNeutral, "取消", "cancel new project", "取消新建", a.projectSaving, func() {
					a.projectCreating = false
					a.publishUI()
				})
				tip := "新建项目"
				if r != "" {
					tip += "\n" + r
				}
				// Always clickable (unless saving): createProject validates
				// and surfaces the one relevant error, instead of a dead
				// grey check with the same message repeated three times.
				actionButton(actionPrimary, i18n.T("Create project", "创建项目"), "create project", tip, a.projectSaving, func() {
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
	ui.Column().Style(s.Gap(jui.Space12), s.Width(s.Fill), s.NoShrink(true)).Label("rename project form").Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconPencil).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(16), s.NoShrink(true)).Tooltip("重命名")
				ui.TextInput(nameSig).OnChange(func() {
					st.renameErr = ""
					a.syncBindings()
					a.publishUI()
				}).OnSubmit(func() {
					a.saveProjectRename()
					a.publishUI()
				}).Label("rename project name").
					Tooltip("项目名称").Style(s.FontSize(textSize(textInterface, 0)), s.BorderWidth(0.5), s.MinWidth(0), s.Grow(1)).
					AutoFocus().Disabled(a.projectSaving)
			})
			ui.Show(hasErr, func() {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoShrink(true))
					ui.Text(errText).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(errText)
				})
			})
		})
		ui.Dynamic(func() {
			r := reason.Get()
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				if a.projectSaving {
					a.spinner("saving-project", s.Palette.TextMuted)
				}
				if r != "" {
					ui.Text(r).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Label("rename project reason").Tooltip(r)
				} else {
					ui.Spacer()
				}
				jui.IconButton(jui.IconEsc, "cancel project rename", "取消重命名", a.projectSaving,
					func() {
						a.closeProjectRename()
						a.publishUI()
					})
				tip := "保存名称"
				if r != "" {
					tip += "\n" + r
				}
				jui.IconButton(jui.IconCheck, "save project rename", tip, r != "", func() {
					a.saveProjectRename()
					a.publishUI()
				})
			})
		})
	})
}

func (a *App) projectDirectoryRow(label, browseLabel, machine, hostID string, browse func()) {
	ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconFolder).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(16), s.NoShrink(true))
		summary, summaryTip := a.projectTargetSummary(machine, hostID)
		tip := strings.TrimSpace(a.projectForm.Path)
		if tip == "" {
			tip = "选择目录\n" + summary
		}
		ui.TextInputBase(a.bindString(&a.projectForm.Path)).ReadOnly(true).Label(label).Placeholder(i18n.T("Select directory", "选择目录")).
			Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space4, 0), s.MinWidth(0), s.Grow(1)).Tooltip(tip)
		_, reason := a.projectTargetReady(machine, hostID)
		browseTip := "选择目录\n" + summary
		if detail := strings.TrimSpace(summaryTip); detail != "" {
			browseTip = "选择目录\n" + detail
		}
		if reason != "" {
			browseTip += "\n" + reason
		}
		// A visible text button, never a dead grey icon: when the target
		// is not ready the picker still opens and offers retry there.
		actionButton(actionSoft, i18n.T("Select directory", "选择目录"), browseLabel, browseTip, a.projectSaving, func() {
			browse()
			a.publishUI()
		})
	})
}

func (a *App) projectTargetChooser() {
	choice := ui.NewSignal(a.projectFormTargetKey())
	if id := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); id != "" {
		a.ensureProjectHostLink(id)
	}
	sel := ui.SelectBase(choice)
	trigger := sel.Trigger.Label("machine").Tooltip("项目所在机器或 host").
		Style(s.FontSize(textSize(textInterface, 0)), s.BorderWidth(0.5), s.Background(s.Palette.Surface), s.MinWidth(0), s.Grow(1), s.Hover(s.Background(s.Palette.SurfaceHover))).Disabled(a.projectSaving)
	trigger.Children(func() {
		ui.Text(func() string { return a.projectTargetLabel(choice.Get()) }).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
		ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	trigger.OnChange(func() {
		a.applyProjectTarget(choice.Peek())
		choice.Set(a.projectFormTargetKey())
		a.publishUI()
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		row := 0
		ui.For(a.projectTargetOptions(), func(opt projectTargetOption) string { return opt.key }, func(opt projectTargetOption) {
			i := row
			row++
			item := sel.Item(opt.key).Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover)), s.When(func() bool {
				return choice.Get() == opt.key
			}, s.Background(s.Palette.SurfaceHover)), jui.ItemStagger(i), jui.ItemColorMotion()).
				Label("project target " + opt.key).Tooltip(opt.label)
			item.Children(func() {
				ui.Icon(jui.IconServer).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(opt.label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1))
				if opt.hostID != "" {
					word, _, _ := projectHostStatus(opt.hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
					ui.Text(word).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				}
			})
		})
	})
}

func (a *App) projectSettingsRow(p Project, tr s.Attr) {
	selected := p.ID == a.selectedProjectID
	color := s.Palette.TextMuted
	if selected {
		color = s.Palette.Text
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

		word, tip, _ := projectHostStatus(hostID, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates())
		rowTip += "\n" + word
		if !unpaired {
			hostTip = hostLabel + "\n" + tip
		}
	}
	rowTip += "\n" + p.Path

	rowEl := ui.Row().Key("settings-project:"+p.ID).Style(tr).
		Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center), s.Padding(jui.Space4)).Group()
	rowEl.Children(func() {
		b := ui.ButtonBase().Style(s.MinWidth(0), s.Grow(1), s.Padding(jui.Space8, jui.Space4), s.Radius(jui.RadiusXS), s.Gap(jui.Space12), s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("project row " + p.Name).Tooltip(rowTip).Children(func() {
			glyph := jui.IconFolder
			if selected {
				glyph = jui.IconCheck
			}
			ui.Column().Style(s.Gap(jui.Space4), s.MinWidth(0), s.Grow(1)).Children(func() {
				ui.Row().Style(s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
					// Name first (left-aligned across rows), trailing
					// glyph tight after it, then the machine label.
					ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Children(func() {
						ui.Text(p.Name).Style(s.FontSize(textSize(textInterface, 1)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
						ui.Icon(glyph).Style(s.FontSize(14), s.TextColor(color), s.NoShrink(true))
					})
					ui.Box().Style(s.Grow(1))
					host := ui.Text(hostText).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(hostWidth)).Tooltip(hostTip)

					if hostText == "local" {
						host.Label("project host " + p.Name)
					}
					iconButton(iconPlus, "project new chat "+p.Name, i18n.T("New chat", "新建对话"), a.projectSaving, func() {
						a.newChatForProject(p.ID)
						a.publishUI()
					}).Style(s.Width(22), s.Height(22), s.Padding(0), s.Align(s.Center), s.Justify(s.Center))
				})
				ui.Text(p.Path).Style(s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.TextMuted), s.Font("monospace"), s.SingleLine(true), s.MinWidth(0)).Tooltip(p.Path)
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
		actions := ui.Row().Style(s.Gap(jui.SpaceTight), s.NoShrink(true),
			s.Opacity(0),
			s.GroupHover(s.Opacity(1)),
			s.GroupFocusWithin(s.Opacity(1)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
		actions.Children(func() {
			jui.IconButton(jui.IconFolder, "edit path project "+p.Name, "编辑路径",
				a.projectSaving, func() {
					a.openProjectPathEdit(p)
					a.publishUI()
				})
			jui.IconButton(jui.IconPencil, "rename project "+p.Name, "重命名项目",
				a.projectSaving, func() {
					a.openProjectRename(p)
					a.publishUI()
				})
			jui.IconButton(jui.IconTrash, "delete project "+p.Name, "删除项目",
				a.projectSaving, func() {
					a.requestDeleteProjectFrom(p.ID, confirmAnchorProjectRow)
					a.publishUI()
				})
		})
	})
	a.confirmDeletePopover(rowEl, confirmAnchorProjectRow, deleteProjectKind, p.ID, "", ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 8})
}
