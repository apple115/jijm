package app

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// machineSettingsGroup is one machine on the Machines settings page:
// every known machine (local, hc machines, paired hosts, and any
// machine a project points at), with the projects that live on it.
type machineSettingsGroup struct {
	key      string
	kind     string
	projects []Project
}

func (a *App) settingsMachineGroups() []machineSettingsGroup {
	projects := a.workProjects()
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
		groups = append(groups, g)
	}
	return groups
}

func (a *App) settingsMachines() {
	t := ui.Current().Theme()
	pageKey := sel(a, func() string {
		out := fmt.Sprintf("%d|%v", len(a.machines), a.remoteHostStates())
		for _, m := range a.machines {
			out += fmt.Sprintf("|%s:%s", m.Name, m.State)
		}
		for _, p := range a.projects {
			out += fmt.Sprintf("|%s:%s:%s:%s:%s", p.ID, p.Name, p.Machine, p.HostID, p.Path)
		}
		return out
	})
	ui.DynamicOn(pageKey.Get, func(string) {
		groups := a.settingsMachineGroups()
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space24)).Label("machines page").Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.Tf("%d machines", "%d 台机器", len(groups))).
					Style(s.FontSize(14), s.TextColor(settingsTextSecondary(t)), s.SingleLine(true), s.NoShrink(true)).
					Label("machine count")
			})
			for _, g := range groups {
				a.settingsMachineSection(g)
			}
		})
	})
}

func (a *App) settingsMachineSection(g machineSettingsGroup) {
	nameText := sel(a, func() string { name, _, _ := a.machineHeaderInfo(g.key); return name })
	statusText := sel(a, func() string { _, status, _ := a.machineHeaderInfo(g.key); return status })
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Label("machine group " + g.key).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(jui.IconServer).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(nameText).
				Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(settingsTextPrimary(ui.Current().Theme())), s.SingleLine(true), s.MinWidth(0)).
				Tooltip(func() string { _, _, tip := a.machineHeaderInfo(g.key); return tip })
			if g.kind != "" {
				ui.Text(g.kind).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
			}
			pill := ui.Row().Label("machine status "+g.key).Style(s.Height(18), s.Padding(0, jui.Space4), s.Radius(jui.RadiusMD), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Align(s.Center), s.Gap(jui.Space4), s.NoShrink(true))
			pill.Children(func() {
				ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(func() s.Color { return a.machineHeaderColor(g.key) }), s.NoShrink(true))
				ui.Text(statusText).
					Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(func() s.Color { return a.machineHeaderColor(g.key) }), s.SingleLine(true), s.NoShrink(true))
			})
			pill.Tooltip(func() string { _, _, tip := a.machineHeaderInfo(g.key); return tip })
			ui.Spacer()
			if len(g.projects) > 0 {
				ui.Text(strconv.Itoa(len(g.projects))).Style(s.FontSize(textSize(textInterface, -1)), s.FontFeatures("tnum"), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
			}
			iconButton(iconPlus, "machine new project "+g.key, i18n.T("New project on this machine", "在这台机器上新建项目"), a.projectSaving, func() {
				a.openNewProjectOnMachine(g.key)
			})
		})
		settingsCard(func() {
			if len(g.projects) == 0 {
				ui.Text(i18n.T("No projects yet", "还没有项目")).Label("machine empty "+g.key).
					Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space12, jui.Space16))
				return
			}
			tr := jui.ListRowExitMotion()
			for _, p := range g.projects {
				a.projectSettingsRow(p, tr)
			}
		})
	})
}

// openNewProjectOnMachine switches to the Projects page with the new
// project form targeted at the given sidebar machine key.
func (a *App) openNewProjectOnMachine(key string) {
	form := projectForm{Machine: "local"}
	if id, ok := strings.CutPrefix(key, "host:"); ok {
		form.HostID = id
	} else if key != "" {
		form.Machine = key
	}
	a.projectForm = form
	a.projectPathEdit.open = false
	a.projectPathEdit.renameOpen = false
	a.projectPathEdit.createNameTouched = false
	a.projectPathEdit.createNameErr = ""
	a.projectPathEdit.createErr = ""
	if form.HostID != "" {
		a.ensureProjectHostLink(form.HostID)
	}
	a.projectCreating = true
	a.settingsForm.section = settingsSectionProjects
	a.publishUI()
}
