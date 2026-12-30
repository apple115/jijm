package settings

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func terminalPresetsSection(m Model, dispatch func(Command)) {
	ed := m.Presets.Editor
	presets := m.Presets.List

	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16), s.Padding(jui.Space16, 0, 0, 0)).Label("terminal presets section").Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space12)).Children(func() {
			pageIconBox(jui.IconTerminal, pageTextSecondary())
			ui.Text(i18n.T("Quick launch", "快捷启动")).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary()), s.Grow(1))
			addBtn := ui.ButtonBase().Style(s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center), s.Background(pageSurface()), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("add terminal preset").
				Children(func() {
					ui.Icon(jui.IconPlus).Style(s.FontSize(14), s.TextColor(pageTextPrimary()))
					ui.Text(i18n.T("Add", "添加")).Style(s.FontSize(14), s.TextColor(pageTextPrimary()))
				})
			addBtn.OnClick(func() {
				dispatch(AddTerminalPreset{})
			})
		})

		if len(presets) == 0 && !ed.Open {
			ui.Text(i18n.T("No presets", "暂无预设")).Style(s.FontSize(14), s.TextColor(pageTextSecondary()))
		}

		for _, preset := range presets {
			pr := preset
			ui.Row().Key("terminal-preset:"+pr.ID).Style(m.Presets.Transition,
				s.Width(s.Fill), s.Padding(jui.Space12, 0), s.Gap(jui.Space12), s.Align(s.Center)).Group().Label("terminal preset row " + pr.Name).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space4)).Children(func() {
					ui.Text(pr.Name).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(pageTextPrimary()), s.SingleLine(true))
					sub := pr.Command
					if pr.HostOverrides > 0 {
						sub += fmt.Sprintf(i18n.T(" · %d overrides", " · %d 覆盖"), pr.HostOverrides)
					}
					ui.Text(sub).Style(s.Font("monospace"), s.FontSize(14), s.TextColor(pageTextSecondary()), s.SingleLine(true))
				})
				revealActions(func() {
					editBtn := ui.ButtonBase().Style(s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
						Label("edit terminal preset " + pr.ID).Children(func() {
						ui.Text(i18n.T("Edit", "编辑")).Style(s.FontSize(14), s.TextColor(pageTextSecondary()))
					})
					editBtn.OnClick(func() {
						dispatch(EditTerminalPreset{ID: pr.ID})
					})
					jui.IconButton(jui.IconTrash, "delete terminal preset "+pr.ID, i18n.T("Delete", "删除"), false, func() {
						dispatch(DeleteTerminalPreset{ID: pr.ID})
					})
				})
			})
		}

		if ed.Open {
			ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space16, 0), s.Gap(jui.Space12)).
				Label("terminal preset editor").Children(func() {
				title := i18n.T("New preset", "新建预设")
				if ed.EditingID != "" {
					title = i18n.T("Edit preset", "编辑预设")
				}
				ui.Text(title).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary()))

				name := ui.NewSignal(ed.Name)
				jui.TextField(name, i18n.T("Name", "名称"), false).Label("terminal preset name").
					OnChange(func() { dispatch(SetTerminalPresetName{Value: name.Peek()}) }).
					Style(s.Width(s.Fill))

				command := ui.NewSignal(ed.Command)
				jui.TextField(command, i18n.T("Command", "命令"), true).Label("terminal preset command").
					OnChange(func() { dispatch(SetTerminalPresetCommand{Value: command.Peek()}) }).
					Style(s.Width(s.Fill))

				for _, h := range ed.Hosts {
					hostID := h.ID
					if hostID == "" {
						continue
					}
					value := ui.NewSignal(h.Value)
					ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
						ui.Text(h.Name).Style(s.FontSize(14), s.TextColor(pageTextSecondary()), s.Width(96), s.SingleLine(true))
						jui.TextField(value, i18n.T("Use default", "使用默认"), true).Label("terminal preset host override " + hostID).
							OnChange(func() { dispatch(SetTerminalPresetHostCommand{HostID: hostID, Value: value.Peek()}) })
					})
				}

				if ed.Err != "" {
					ui.Text(ed.Err).Style(s.FontSize(14), s.TextColor(s.Palette.Danger))
				}

				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					jui.Button(jui.ButtonGhost, i18n.T("Cancel", "取消"), "cancel terminal preset", "", false, func() {
						dispatch(CancelTerminalPreset{})
					})
					jui.Button(jui.ButtonPrimary, i18n.T("Save", "保存"), "save terminal preset", "", false, func() {
						dispatch(SaveTerminalPreset{})
					})
				})
			})
		}
	})
}
