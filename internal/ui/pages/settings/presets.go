package settings

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func terminalPresetsSection(m Model, dispatch func(Command)) {
	ed := m.Presets.Editor
	presets := m.Presets.List

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Label("terminal presets section").Children(func() {
		jui.Hairline(s.Palette.Border, false).Style(s.Margin(4, 0, 4, 0))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Icon(jui.IconTerminal).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
			ui.Text("终端快捷启动").Style(s.FontSize(m.textSize(TextInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Grow(1))
			addBtn := ui.ButtonBase().Style(s.Height(26), s.Padding(0, 10), s.Radius(6), s.Gap(4), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.
				Border), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("add terminal preset").
				Children(func() {
					ui.Icon(jui.IconPlus).Style(s.FontSize(11), s.TextColor(s.Palette.Text))
					ui.Text("添加预设").Style(s.FontSize(m.textSize(TextInterface, -1)), s.TextColor(s.Palette.Text))
				})
			addBtn.OnClick(func() {
				dispatch(AddTerminalPreset{})
			})
		})
		formHelp(m, "新建项目终端默认只开普通 Shell；在此添加 agy 等 CLI 工具后，本地和远程项目以及 iOS 均可一键启动。")

		if len(presets) == 0 && !ed.Open {
			ui.Text("还没有配置快捷启动预设。").Style(s.FontSize(m.textSize(TextInterface, -1)), s.TextColor(s.Palette.TextMuted))
		}

		for _, preset := range presets {
			pr := preset
			ui.Row().Key("terminal-preset:"+pr.ID).Style(m.Presets.Transition,
				s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Gap(8), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.
					Border)).Label("terminal preset row " + pr.Name).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(pr.Name).Style(s.FontSize(m.textSize(TextInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
					sub := pr.Command
					if pr.HostOverrides > 0 {
						sub += fmt.Sprintf("  ·  %d 台主机覆盖", pr.HostOverrides)
					}
					ui.Text(sub).Style(s.Font("monospace"), s.FontSize(m.textSize(TextCode, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
				editBtn := ui.ButtonBase().Style(s.Height(24), s.Padding(0, 8), s.Radius(5), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
					Label("edit terminal preset " + pr.ID).Children(func() {
					ui.Text("编辑").Style(s.FontSize(m.textSize(TextInterface, -1)), s.TextColor(s.Palette.TextMuted))
				})
				editBtn.OnClick(func() {
					dispatch(EditTerminalPreset{ID: pr.ID})
				})
				iconButton(jui.IconTrash, "delete terminal preset "+pr.ID, "删除此预设", false, func() {
					dispatch(DeleteTerminalPreset{ID: pr.ID})
				})
			})
		}

		if ed.Open {
			ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Radius(8), s.Gap(8), s.BorderWidth(0.5), s.BorderColor(s.Palette.
				Border), s.Background(s.Palette.
				Surface)).
				Label("terminal preset editor").Children(func() {
				title := "新建终端预设"
				if ed.EditingID != "" {
					title = "编辑终端预设"
				}
				ui.Text(title).Style(s.FontSize(m.textSize(TextInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text))

				name := ui.NewSignal(ed.Name)
				ui.TextInputBase(name).
					Placeholder("名称（例如 agy）").Label("terminal preset name").
					OnChange(func() { dispatch(SetTerminalPresetName{Value: name.Peek()}) }).
					Style(s.FontSize(m.textSize(TextInterface, 0)), s.BorderWidth(0.5), s.BorderColor(s.Palette.
						Border), s.Radius(6), s.Padding(0, 8), s.Width(s.Fill), s.Height(30))

				command := ui.NewSignal(ed.Command)
				ui.TextInputBase(command).
					Placeholder("默认命令（例如 agy）").Label("terminal preset command").
					OnChange(func() { dispatch(SetTerminalPresetCommand{Value: command.Peek()}) }).
					Style(s.Font("monospace"), s.FontSize(m.textSize(TextInterface, 0)), s.BorderWidth(0.5), s.BorderColor(s.Palette.
						Border), s.Radius(6), s.Padding(0, 8), s.Width(s.Fill), s.Height(30))

				for _, h := range ed.Hosts {
					hostID := h.ID
					if hostID == "" {
						continue
					}
					value := ui.NewSignal(h.Value)
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(h.Name).Style(s.FontSize(m.textSize(TextInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Width(96), s.SingleLine(true))
						ui.TextInputBase(value).
							Placeholder("留空使用默认命令").Label("terminal preset host override "+hostID).
							OnChange(func() { dispatch(SetTerminalPresetHostCommand{HostID: hostID, Value: value.Peek()}) }).
							Style(s.Font("monospace"), s.FontSize(m.textSize(TextInterface, -1)), s.BorderWidth(0.5), s.BorderColor(s.Palette.
								Border), s.Radius(6), s.Padding(0, 8), s.MinWidth(0), s.Grow(1), s.Height(28))
					})
				}

				if ed.Err != "" {
					ui.Text(ed.Err).Style(s.FontSize(m.textSize(TextInterface, -1)), s.TextColor(s.Palette.Danger))
				}

				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					cancelBtn := ui.ButtonBase().Style(s.Height(28), s.Padding(0, 12), s.Radius(6), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
						Label("cancel terminal preset").Children(func() {
						ui.Text("取消").Style(s.FontSize(m.textSize(TextInterface, -1)), s.TextColor(s.Palette.TextMuted))
					})
					cancelBtn.OnClick(func() {
						dispatch(CancelTerminalPreset{})
					})
					saveBtn := ui.ButtonBase().Style(s.Height(28), s.Padding(0, 12), s.Radius(6), s.Align(s.Center), s.Background(s.Palette.
						Accent)).Label("save terminal preset").Children(func() {
						ui.Text("保存").Style(s.FontSize(m.textSize(TextInterface, -1)), s.TextColor(s.Palette.AccentText))
					})
					saveBtn.OnClick(func() {
						dispatch(SaveTerminalPreset{})
					})
				})
			})
		}
	})
}
