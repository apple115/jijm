package settings

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func terminalPresetsSection(m Model, dispatch func(Command)) {
	t := ui.Current().Theme()
	ed := m.Presets.Editor
	presets := m.Presets.List

	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16), s.Padding(jui.Space16, 0, 0, 0)).Label("terminal presets section").Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space12)).Children(func() {
			pageIconBox(jui.IconTerminal, pageTextSecondary(t))
			ui.Text(i18n.T("Terminal quick launch", "终端快捷启动")).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary(t)), s.Grow(1))
			addBtn := ui.ButtonBase().Style(s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center), s.Background(pageSurface(t)), s.Hover(s.Background(pageSurfaceHover(t)))).Label("add terminal preset").
				Children(func() {
					ui.Icon(jui.IconPlus).Style(s.FontSize(14), s.TextColor(pageTextPrimary(t)))
					ui.Text(i18n.T("Add preset", "添加预设")).Style(s.FontSize(14), s.TextColor(pageTextPrimary(t)))
				})
			addBtn.OnClick(func() {
				dispatch(AddTerminalPreset{})
			})
		})

		if len(presets) == 0 && !ed.Open {
			ui.Text(i18n.T("No quick-launch presets configured yet.", "还没有配置快捷启动预设。")).Style(s.FontSize(14), s.TextColor(pageTextSecondary(t)))
		}

		for _, preset := range presets {
			pr := preset
			ui.Row().Key("terminal-preset:"+pr.ID).Style(m.Presets.Transition,
				s.Width(s.Fill), s.Padding(jui.Space12, 0), s.Gap(jui.Space12), s.Align(s.Center)).Group().Label("terminal preset row " + pr.Name).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space4)).Children(func() {
					ui.Text(pr.Name).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(pageTextPrimary(t)), s.SingleLine(true))
					sub := pr.Command
					if pr.HostOverrides > 0 {
						sub += fmt.Sprintf(i18n.T("  ·  %d hosts with overrides", "  ·  %d 台主机覆盖"), pr.HostOverrides)
					}
					ui.Text(sub).Style(s.Font("monospace"), s.FontSize(14), s.TextColor(pageTextSecondary(t)), s.SingleLine(true))
				})
				revealActions(func() {
					editBtn := ui.ButtonBase().Style(s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Hover(s.Background(pageSurfaceHover(t)))).
						Label("edit terminal preset " + pr.ID).Children(func() {
						ui.Text(i18n.T("Edit", "编辑")).Style(s.FontSize(14), s.TextColor(pageTextSecondary(t)))
					})
					editBtn.OnClick(func() {
						dispatch(EditTerminalPreset{ID: pr.ID})
					})
					jui.IconButton(jui.IconTrash, "delete terminal preset "+pr.ID, i18n.T("Delete this preset", "删除此预设"), false, func() {
						dispatch(DeleteTerminalPreset{ID: pr.ID})
					})
				})
			})
		}

		if ed.Open {
			ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space16, 0), s.Gap(jui.Space12)).
				Label("terminal preset editor").Children(func() {
				title := i18n.T("New terminal preset", "新建终端预设")
				if ed.EditingID != "" {
					title = i18n.T("Edit terminal preset", "编辑终端预设")
				}
				ui.Text(title).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary(t)))

				name := ui.NewSignal(ed.Name)
				jui.TextField(name, i18n.T("Name (e.g. agy)", "名称（例如 agy）"), false).Label("terminal preset name").
					OnChange(func() { dispatch(SetTerminalPresetName{Value: name.Peek()}) }).
					Style(s.Width(s.Fill))

				command := ui.NewSignal(ed.Command)
				jui.TextField(command, i18n.T("Default command (e.g. agy)", "默认命令（例如 agy）"), true).Label("terminal preset command").
					OnChange(func() { dispatch(SetTerminalPresetCommand{Value: command.Peek()}) }).
					Style(s.Width(s.Fill))

				for _, h := range ed.Hosts {
					hostID := h.ID
					if hostID == "" {
						continue
					}
					value := ui.NewSignal(h.Value)
					ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
						ui.Text(h.Name).Style(s.FontSize(14), s.TextColor(pageTextSecondary(t)), s.Width(96), s.SingleLine(true))
						jui.TextField(value, i18n.T("Leave empty to use the default command", "留空使用默认命令"), true).Label("terminal preset host override " + hostID).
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
