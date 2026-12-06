package settings

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func terminalPresetsSection(c *ui.Context, m Model, dispatch func(Command)) {
	t := c.Theme()
	ed := m.Presets.Editor
	presets := m.Presets.List

	ui.Column(c).FillWidth().Gap(10).Label("terminal presets section").Children(func() {
		jui.Hairline(c, t.Border, false).Margin(4, 0, 4, 0)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, jui.IconTerminal).FontSize(13).TextColor(t.TextMuted)
			ui.Text(c, "终端快捷启动").FontSize(m.textSize(TextInterface, 1)).FontWeight(600).TextColor(t.Text).Grow(1)
			addBtn := ui.ButtonBase(c).Height(26).Padding(0, 10).Radius(6).Gap(4).AlignItems(ui.Center).
				BorderWidth(0.5).BorderColor(t.Border).Label("add terminal preset").
				Children(func() {
					ui.Icon(c, jui.IconPlus).FontSize(11).TextColor(t.Text)
					ui.Text(c, "添加预设").FontSize(m.textSize(TextInterface, -1)).TextColor(t.Text)
				})
			if addBtn.Hovered() {
				addBtn.Background(t.SurfaceHover)
			}
			if addBtn.Clicked() {
				dispatch(AddTerminalPreset{})
			}
		})
		formHelp(c, m, "新建项目终端默认只开普通 Shell；在此添加 agy 等 CLI 工具后，本地和远程项目以及 iOS 均可一键启动。")

		if len(presets) == 0 && !ed.Open {
			ui.Text(c, "还没有配置快捷启动预设。").FontSize(m.textSize(TextInterface, -1)).TextColor(t.TextMuted)
		}

		for _, preset := range presets {
			pr := preset
			ui.Row(c).Key("terminal-preset:"+pr.ID).Transition(m.Presets.Transition).
				FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).
				BorderWidth(0.5).BorderColor(t.Border).Label("terminal preset row " + pr.Name).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, pr.Name).FontSize(m.textSize(TextInterface, 0)).FontWeight(600).TextColor(t.Text).SingleLine()
					sub := pr.Command
					if pr.HostOverrides > 0 {
						sub += fmt.Sprintf("  ·  %d 台主机覆盖", pr.HostOverrides)
					}
					ui.Text(c, sub).Font("monospace").FontSize(m.textSize(TextCode, -1)).TextColor(t.TextMuted).SingleLine()
				})
				editBtn := ui.ButtonBase(c).Height(24).Padding(0, 8).Radius(5).AlignItems(ui.Center).
					Label("edit terminal preset " + pr.ID).Children(func() {
					ui.Text(c, "编辑").FontSize(m.textSize(TextInterface, -1)).TextColor(t.TextMuted)
				})
				if editBtn.Hovered() {
					editBtn.Background(t.SurfaceHover)
				}
				if editBtn.Clicked() {
					dispatch(EditTerminalPreset{ID: pr.ID})
				}
				iconButton(c, jui.IconTrash, "delete terminal preset "+pr.ID, "删除此预设", false, func() {
					dispatch(DeleteTerminalPreset{ID: pr.ID})
				})
			})
		}

		if ed.Open {
			ui.Column(c).FillWidth().Padding(10).Radius(8).Gap(8).
				BorderWidth(0.5).BorderColor(t.Border).Background(t.Surface).
				Label("terminal preset editor").Children(func() {
				title := "新建终端预设"
				if ed.EditingID != "" {
					title = "编辑终端预设"
				}
				ui.Text(c, title).FontSize(m.textSize(TextInterface, 0)).FontWeight(600).TextColor(t.Text)

				name := ed.Name
				in := ui.TextInputBase(c, &name).Label("terminal preset name").
					Placeholder("名称（例如 agy）").FontSize(m.textSize(TextInterface, 0)).
					BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).FillWidth().Height(30)
				if in.Changed() {
					dispatch(SetTerminalPresetName{Value: name})
				}

				command := ed.Command
				cmdIn := ui.TextInputBase(c, &command).Label("terminal preset command").
					Placeholder("默认命令（例如 agy）").Font("monospace").FontSize(m.textSize(TextInterface, 0)).
					BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).FillWidth().Height(30)
				if cmdIn.Changed() {
					dispatch(SetTerminalPresetCommand{Value: command})
				}

				for _, h := range ed.Hosts {
					hostID := h.ID
					if hostID == "" {
						continue
					}
					value := h.Value
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, h.Name).FontSize(m.textSize(TextInterface, -1)).TextColor(t.TextMuted).Width(96).SingleLine()
						override := ui.TextInputBase(c, &value).Label("terminal preset host override "+hostID).
							Placeholder("留空使用默认命令").Font("monospace").FontSize(m.textSize(TextInterface, -1)).
							BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).MinWidth(0).Grow(1).Height(28)
						if override.Changed() {
							dispatch(SetTerminalPresetHostCommand{HostID: hostID, Value: value})
						}
					})
				}

				if ed.Err != "" {
					ui.Text(c, ed.Err).FontSize(m.textSize(TextInterface, -1)).TextColor(t.Danger)
				}

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spacer(c)
					cancelBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(6).AlignItems(ui.Center).
						Label("cancel terminal preset").Children(func() {
						ui.Text(c, "取消").FontSize(m.textSize(TextInterface, -1)).TextColor(t.TextMuted)
					})
					if cancelBtn.Hovered() {
						cancelBtn.Background(t.SurfaceHover)
					}
					if cancelBtn.Clicked() {
						dispatch(CancelTerminalPreset{})
					}
					saveBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(6).AlignItems(ui.Center).
						Background(t.Accent).Label("save terminal preset").Children(func() {
						ui.Text(c, "保存").FontSize(m.textSize(TextInterface, -1)).TextColor(t.AccentText)
					})
					if saveBtn.Clicked() {
						dispatch(SaveTerminalPreset{})
					}
				})
			})
		}
	})
}
