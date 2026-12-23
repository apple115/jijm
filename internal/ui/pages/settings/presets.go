package settings

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func terminalPresetsSection(m Model, dispatch func(Command)) {
	t := ui.Current().Theme()
	ed := m.Presets.Editor
	presets := m.Presets.List

	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16), s.Padding(jui.Space16, 0, 0, 0)).Label("terminal presets section").Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space12)).Children(func() {
			pageIconBox(jui.IconTerminal, pageTextSecondary(t))
			ui.Text("终端快捷启动").Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary(t)), s.Grow(1))
			addBtn := ui.ButtonBase().Style(s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center), s.Background(pageSurface(t)), s.Hover(s.Background(pageSurfaceHover(t)))).Label("add terminal preset").
				Children(func() {
					ui.Icon(jui.IconPlus).Style(s.FontSize(14), s.TextColor(pageTextPrimary(t)))
					ui.Text("添加预设").Style(s.FontSize(14), s.TextColor(pageTextPrimary(t)))
				})
			addBtn.OnClick(func() {
				dispatch(AddTerminalPreset{})
			})
		})

		if len(presets) == 0 && !ed.Open {
			ui.Text("还没有配置快捷启动预设。").Style(s.FontSize(14), s.TextColor(pageTextSecondary(t)))
		}

		for _, preset := range presets {
			pr := preset
			ui.Row().Key("terminal-preset:"+pr.ID).Style(m.Presets.Transition,
				s.Width(s.Fill), s.Padding(jui.Space12, 0), s.Gap(jui.Space12), s.Align(s.Center)).Group().Label("terminal preset row " + pr.Name).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space4)).Children(func() {
					ui.Text(pr.Name).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(pageTextPrimary(t)), s.SingleLine(true))
					sub := pr.Command
					if pr.HostOverrides > 0 {
						sub += fmt.Sprintf("  ·  %d 台主机覆盖", pr.HostOverrides)
					}
					ui.Text(sub).Style(s.Font("monospace"), s.FontSize(14), s.TextColor(pageTextSecondary(t)), s.SingleLine(true))
				})
				revealActions(func() {
					editBtn := ui.ButtonBase().Style(s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Hover(s.Background(pageSurfaceHover(t)))).
						Label("edit terminal preset " + pr.ID).Children(func() {
						ui.Text("编辑").Style(s.FontSize(14), s.TextColor(pageTextSecondary(t)))
					})
					editBtn.OnClick(func() {
						dispatch(EditTerminalPreset{ID: pr.ID})
					})
					iconButton(jui.IconTrash, "delete terminal preset "+pr.ID, "删除此预设", false, func() {
						dispatch(DeleteTerminalPreset{ID: pr.ID})
					})
				})
			})
		}

		if ed.Open {
			ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space16, 0), s.Gap(jui.Space12)).
				Label("terminal preset editor").Children(func() {
				title := "新建终端预设"
				if ed.EditingID != "" {
					title = "编辑终端预设"
				}
				ui.Text(title).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary(t)))

				name := ui.NewSignal(ed.Name)
				ui.TextInputBase(name).
					Placeholder("名称（例如 agy）").Label("terminal preset name").
					OnChange(func() { dispatch(SetTerminalPresetName{Value: name.Peek()}) }).
					Style(s.FontSize(14), s.BorderWidth(0), s.Background(pageSurface(t)), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.Width(s.Fill), s.Height(36))

				command := ui.NewSignal(ed.Command)
				ui.TextInputBase(command).
					Placeholder("默认命令（例如 agy）").Label("terminal preset command").
					OnChange(func() { dispatch(SetTerminalPresetCommand{Value: command.Peek()}) }).
					Style(s.Font("monospace"), s.FontSize(14), s.BorderWidth(0), s.Background(pageSurface(t)), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.Width(s.Fill), s.Height(36))

				for _, h := range ed.Hosts {
					hostID := h.ID
					if hostID == "" {
						continue
					}
					value := ui.NewSignal(h.Value)
					ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
						ui.Text(h.Name).Style(s.FontSize(14), s.TextColor(pageTextSecondary(t)), s.Width(96), s.SingleLine(true))
						ui.TextInputBase(value).
							Placeholder("留空使用默认命令").Label("terminal preset host override "+hostID).
							OnChange(func() { dispatch(SetTerminalPresetHostCommand{HostID: hostID, Value: value.Peek()}) }).
							Style(s.Font("monospace"), s.FontSize(14), s.BorderWidth(0), s.Background(pageSurface(t)), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36))
					})
				}

				if ed.Err != "" {
					ui.Text(ed.Err).Style(s.FontSize(14), s.TextColor(s.Palette.Danger))
				}

				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					cancelBtn := ui.ButtonBase().Style(s.Height(36), s.Padding(0, jui.Space16), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Hover(s.Background(pageSurfaceHover(t)))).
						Label("cancel terminal preset").Children(func() {
						ui.Text("取消").Style(s.FontSize(14), s.TextColor(pageTextSecondary(t)))
					})
					cancelBtn.OnClick(func() {
						dispatch(CancelTerminalPreset{})
					})
					saveBtn := ui.ButtonBase().Style(s.Height(36), s.Padding(0, jui.Space16), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Background(pageAccent(t))).Label("save terminal preset").Children(func() {
						ui.Text("保存").Style(s.FontSize(14), s.FontWeight(500), s.TextColor(s.Hex("#FFFFFF")))
					})
					saveBtn.OnClick(func() {
						dispatch(SaveTerminalPreset{})
					})
				})
			})
		}
	})
}
