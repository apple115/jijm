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

type machineSettingsGroup struct {
	key      string
	kind     string
	projects []Project
}

func (a *App) projectMachineGroupKey(machine, hostID string) string {
	if id := a.remoteProjectHostID(machine, hostID); id != "" && !a.isLocalHostID(id) {
		return "host:" + id
	}
	return formMachine(machine)
}

func (a *App) settingsMachineGroups() []machineSettingsGroup {
	projects := a.filteredProjects()
	var order []string
	seen := make(map[string]bool)
	add := func(key string) {
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		order = append(order, key)
	}
	add("local")
	for _, m := range a.machines {
		add(m.Name)
	}
	for _, st := range a.remoteHostStates() {
		if st.Local || st.HostID == "" || a.isLocalHostID(st.HostID) {
			continue
		}
		add("host:" + st.HostID)
	}
	for _, p := range projects {
		add(a.historyMachineKey(p))
	}
	filtering := cleanName(a.sidebarFilter) != ""
	groups := make([]machineSettingsGroup, 0, len(order))
	for _, key := range order {
		g := machineSettingsGroup{key: key}
		if id, ok := strings.CutPrefix(key, "host:"); ok {
			if st, found := a.castRemoteHostState(id); found {
				g.kind = remoteHostKindLabel(st.Kind)
			}
		}
		for _, p := range projects {
			if a.historyMachineKey(p) == key {
				g.projects = append(g.projects, p)
			}
		}
		if filtering && len(g.projects) == 0 {
			continue
		}
		groups = append(groups, g)
	}
	return groups
}

func (a *App) settingsMachines() {
	pageKey := sel(a, func() string {
		out := fmt.Sprintf("%t|%t|%t|%t|%t|%d|%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%v",
			a.projectCreating, a.projectPathEdit.open, a.projectPathEdit.renameOpen,
			a.projectSaving, a.projectsLoading, len(a.projects),
			len(a.hostEnvs[a.projectForm.HostID]),
			a.sidebarFilter,
			a.projectForm.Machine, a.projectForm.HostID, a.projectForm.Env, a.projectForm.Path, a.projectForm.Name,
			a.projectPathEdit.id, a.projectPathEdit.machine, a.projectPathEdit.hostID,
			a.projectPathEdit.renameID, a.projectPathEdit.createGroup,
			a.selectedProjectID, a.remoteHostStates())
		for _, m := range a.machines {
			out += fmt.Sprintf("|m:%s:%s", m.Name, m.State)
		}
		for _, p := range a.projects {
			out += fmt.Sprintf("|%s:%s:%s:%s:%s:%s", p.ID, p.Name, p.Path, p.Machine, p.HostID, p.Env)
		}
		return out
	})
	ui.DynamicOn(pageKey.Get, func(string) {
		t := ui.Current().Theme()
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space24)).Label("machines page").Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Spacer()
				machineNewProjectButton(a.projectSaving, func() {
					a.openNewProject()
				})
			})
			if cleanName(a.sidebarFilter) != "" && len(a.filteredProjects()) == 0 {
				settingsCard(func() { a.machinesFilterEmpty() })
				return
			}
			if a.projectCreating && !a.projectPathEdit.open && !a.projectPathEdit.renameOpen && a.projectPathEdit.createGroup == "" {
				settingsCard(func() {
					a.machineEditor("project editor 新建项目", func() {
						a.projectCreateForm(t, true)
					})
				})
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space32)).Children(func() {
				for _, g := range a.settingsMachineGroups() {
					a.settingsMachineSection(g, t)
				}
			})
		})
	})
}

func (a *App) machinesFilterEmpty() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space24, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(jui.IconSearch).Style(s.FontSize(18), s.TextColor(s.Palette.TextMuted)).Label("no matching projects")
		ui.Text("没有匹配的项目").Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(settingsTextSecondary(ui.Current().Theme())))
		machineButton(machineButtonNeutral, "清空过滤", "clear project filter", "", false, func() {
			a.sidebarFilter = ""
			a.publishUI()
		})
	})
}

func (a *App) machineEditor(label string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16), s.Padding(jui.Space16)).Label(label).Children(body)
}

func (a *App) machineGroupAlert(g machineSettingsGroup) bool {
	if id, ok := strings.CutPrefix(g.key, "host:"); ok {
		found := false
		for _, st := range a.remoteHostStates() {
			if st.HostID != id {
				continue
			}
			found = true
			if strings.TrimSpace(st.LastError) != "" {
				return true
			}
			break
		}
		if !found {
			return true
		}
		for _, p := range g.projects {
			if projectHostUnpaired(p, a.localDeviceID(), a.remoteHostStates()) {
				return true
			}
		}
		return false
	}
	_, status, _ := a.machineHeaderInfo(g.key)
	switch status {
	case machineStatusWord("needs_login"), machineStatusWord("unreachable"):
		return true
	}
	return false
}

func (a *App) settingsMachineSection(g machineSettingsGroup, t *ui.Theme) {
	nameText := sel(a, func() string { name, _, _ := a.machineHeaderInfo(g.key); return name })
	statusTip := sel(a, func() string { _, _, tip := a.machineHeaderInfo(g.key); return tip })
	color := sel(a, func() s.Color { return a.machineHeaderColor(g.key) })
	alert := sel(a, func() bool { return a.machineGroupAlert(g) })
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12)).Label("machine group " + g.key).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Group().Children(func() {
			statusLabel := "machine status " + g.key
			if alert.Get() {
				statusLabel = "machine alert " + g.key
			}
			ui.Box().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Label(statusLabel).Tooltip(statusTip).Children(func() {
				if alert.Get() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(18), s.TextColor(s.Palette.Danger)).Tooltip(statusTip)
				} else {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(jui.RadiusPill), s.Background(func() s.Color { return color.Get() }), s.NoShrink(true))
				}
			})
			ui.Text(nameText).Style(s.FontSize(textSize(textInterface, 4)), s.FontWeight(600), s.TextColor(settingsTextPrimary(t)), s.SingleLine(true), s.MinWidth(0), s.Shrink(1)).Tooltip(statusTip)
			if g.kind != "" {
				ui.Text(g.kind).Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(settingsTextSecondary(t)), s.SingleLine(true), s.NoShrink(true))
			}
			ui.Spacer()
			machineIconButton(jui.IconPlus, "machine new project "+g.key, i18n.T("New project on this machine", "在这台机器上新建项目"), a.projectSaving, func() {
				a.openNewProjectOnMachine(g.key)
			})
		})
		settingsCard(func() {
			inlineCreate := a.projectCreating && !a.projectPathEdit.open && !a.projectPathEdit.renameOpen && a.projectPathEdit.createGroup == g.key
			if inlineCreate {
				a.machineEditor("project editor 新建项目", func() {
					a.projectCreateForm(t, false)
				})
			}
			if len(g.projects) == 0 {
				if !inlineCreate {
					ui.Text("还没有项目").Label("machine empty "+g.key).
						Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(settingsTextSecondary(t)), s.Padding(jui.Space16, jui.Space16))
				}
				return
			}
			tr := jui.ListRowExitMotion()
			for _, p := range g.projects {
				project := p
				switch {
				case a.projectPathEdit.open && a.projectPathEdit.id == project.ID:
					a.machineEditor("project editor 编辑路径", func() {
						a.projectPathEditPanel()
					})
				case a.projectPathEdit.renameOpen && a.projectPathEdit.renameID == project.ID:
					a.machineEditor("project editor 重命名", func() {
						a.projectRenamePanel()
					})
				default:
					a.projectSettingsRow(project, tr)
				}
			}
		})
	})
}

func (a *App) openNewProject() {
	if a.projectSaving {
		return
	}
	a.closeProjectPathEdit()
	a.closeProjectRename()
	st := &a.projectPathEdit
	st.createNameTouched = false
	st.createNameErr = ""
	st.createErr = ""
	st.createPathSeen = ""
	st.createGroup = ""
	if a.projectForm.Machine == "" && a.projectForm.HostID == "" {
		a.projectForm.Machine = "local"
	}
	if id := a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID); id != "" {
		a.ensureProjectHostLink(id)
	}
	a.projectCreating = true
	a.publishUI()
}

func (a *App) closeProjectCreate() {
	a.projectCreating = false
	a.projectPathEdit.createGroup = ""
	a.releaseProjectHostLinkIfUnused()
}

func (a *App) openNewProjectOnMachine(key string) {
	if a.projectSaving {
		return
	}
	a.closeProjectPathEdit()
	a.closeProjectRename()
	form := projectForm{Machine: "local"}
	if id, ok := strings.CutPrefix(key, "host:"); ok {
		form.HostID = id
	} else if key != "" {
		form.Machine = key
	}
	a.projectForm = form
	st := &a.projectPathEdit
	st.createNameTouched = false
	st.createNameErr = ""
	st.createErr = ""
	st.createPathSeen = ""
	st.createGroup = key
	if form.HostID != "" {
		a.ensureProjectHostLink(form.HostID)
	}
	a.projectCreating = true
	a.publishUI()
}

func machineFieldBackground(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfaceHover
	}
	return jui.RaisedSurface(t)
}

type machineButtonKind uint8

const (
	machineButtonNeutral machineButtonKind = iota
	machineButtonSoft
	machineButtonPrimary
)

func machineButton(kind machineButtonKind, text, label, tip string, disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	attrs := []s.Attr{
		s.Height(36), s.Padding(0, jui.Space16), s.Gap(jui.Space4),
		s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
		s.Disabled(s.Opacity(0.4)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Colors: true}),
	}
	fg := settingsTextPrimary(t)
	switch kind {
	case machineButtonPrimary:
		fg = s.Palette.AccentText
		attrs = append(attrs, s.Background(settingsAccent(t)), s.Hover(s.Background(settingsAccent(t).Mix(t.Background, 0.10))))
	case machineButtonSoft:
		attrs = append(attrs, s.Background(machineFieldBackground(t)), s.Hover(s.Background(t.SurfaceHover)))
	case machineButtonNeutral:
		fg = settingsTextSecondary(t)
		attrs = append(attrs, s.Hover(s.Background(settingsSurfaceHover(t))))
	}
	attrs = append(attrs, s.TextColor(fg))
	b := ui.ButtonBase().Style(attrs...).Label(label).Disabled(disabled)
	if tip != "" {
		b.Tooltip(tip)
	}
	b.Children(func() {
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 2)), s.FontWeight(500), s.SingleLine(true))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}

func machineNewProjectButton(disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	b := ui.ButtonBase().Style(
		s.Height(36), s.Padding(0, jui.Space16), s.Gap(jui.Space4),
		s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
		s.Background(settingsAccent(t)),
		s.Hover(s.Background(settingsAccent(t).Mix(t.Background, 0.10))),
		s.TextColor(s.Palette.AccentText), s.Disabled(s.Opacity(0.4)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Colors: true}),
	).Label("new project").Disabled(disabled)
	b.Children(func() {
		ui.Icon(jui.IconPlus).Style(s.FontSize(18), s.TextColor(s.Palette.AccentText), s.NoShrink(true))
		ui.Text(i18n.T("New project", "新建项目")).Style(s.FontSize(textSize(textInterface, 2)), s.FontWeight(500), s.SingleLine(true))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}

func machineIconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	hovered := ui.NewSignal(false)
	b := ui.ButtonBase().Style(
		s.Width(32), s.Height(32), s.Radius(jui.RadiusSM),
		s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(settingsSurfaceHover(t))),
		s.Disabled(s.Opacity(0.35)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut}, Colors: true}),
	).Label(label).Tooltip(tip).Disabled(disabled)
	b.OnHover(func(in bool) {
		hovered.Set(in)
	})
	b.Children(func() {
		ui.Box().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(ic).Style(s.FontSize(18), s.TextColor(func() s.Color {
				return jui.ActionInk(ui.Current().Theme(), hovered.Get() && !disabled)
			}))
		})
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}
