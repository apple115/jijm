package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

type terminalPresetEditorState struct {
	open         bool
	editingID    string
	name         string
	command      string
	hostCommands map[string]string
	errText      string
}

func (a *App) terminalPresetEditor() *terminalPresetEditorState {
	if a.terminalPresetEdit == nil {
		a.terminalPresetEdit = &terminalPresetEditorState{
			hostCommands: make(map[string]string),
		}
	}
	if a.terminalPresetEdit.hostCommands == nil {
		a.terminalPresetEdit.hostCommands = make(map[string]string)
	}
	return a.terminalPresetEdit
}

func (a *App) openNewTerminalPresetEditor() {
	ed := a.terminalPresetEditor()
	ed.open = true
	ed.editingID = ""
	ed.name = ""
	ed.command = ""
	ed.hostCommands = make(map[string]string)
	ed.errText = ""
}

func (a *App) openEditTerminalPresetEditor(p TerminalPreset) {
	ed := a.terminalPresetEditor()
	ed.open = true
	ed.editingID = p.ID
	ed.name = p.Name
	ed.command = p.Command
	ed.hostCommands = make(map[string]string, len(p.HostCommands))
	for k, v := range p.HostCommands {
		ed.hostCommands[k] = v
	}
	ed.errText = ""
}

func (a *App) saveTerminalPresetEditor() {
	ed := a.terminalPresetEditor()
	name := strings.TrimSpace(ed.name)
	cmd := strings.TrimSpace(ed.command)
	if name == "" || cmd == "" {
		ed.errText = "名称和默认命令不能为空"
		return
	}
	overrides := make(map[string]string)
	for hostID, hc := range ed.hostCommands {
		if trimmed := strings.TrimSpace(hc); trimmed != "" {
			overrides[hostID] = trimmed
		}
	}
	err := a.upsertTerminalPreset(TerminalPreset{
		ID:           ed.editingID,
		Name:         name,
		Command:      cmd,
		HostCommands: overrides,
	})
	if err != nil {
		ed.errText = err.Error()
		return
	}
	ed.open = false
	ed.errText = ""
}

// settingsTerminalPresetsSection renders the synced quick-launch terminal
// presets list and editor inside Settings.
func (a *App) settingsTerminalPresetsSection(c *ui.Context) {
	t := c.Theme()
	ed := a.terminalPresetEditor()
	presets := a.terminalPresets()

	ui.Column(c).FillWidth().Gap(10).Label("terminal presets section").Children(func() {
		hairline(c, t.Border, false).Margin(4, 0, 4, 0)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Icon(c, iconTerminal).FontSize(13).TextColor(t.TextMuted)
			ui.Text(c, "Launch presets").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).Grow(1)
			addBtn := ui.ButtonBase(c).Height(26).Padding(0, 10).Radius(6).Gap(4).AlignItems(ui.Center).
				BorderWidth(0.5).BorderColor(t.Border).Label("add terminal preset").
				Children(func() {
					ui.Icon(c, iconPlus).FontSize(11).TextColor(t.Text)
					ui.Text(c, "Add preset").FontSize(textSize(textInterface, -1)).TextColor(t.Text)
				})
			if addBtn.Hovered() {
				addBtn.Background(t.SurfaceHover)
			}
			if addBtn.Clicked() {
				a.openNewTerminalPresetEditor()
			}
		})
		settingsFormHelp(c, "A new project terminal opens a plain shell; add CLI tools such as agy here to launch them from local and remote projects and iOS.")

		if len(presets) == 0 && !ed.open {
			ui.Text(c, "No launch presets yet.").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
		}

		presetKeys := make([]string, len(presets))
		for i, pr := range presets {
			presetKeys[i] = "terminal-preset:" + pr.ID
		}
		presetTr := a.listExitTransition(c, "terminal-presets", presetKeys, listRowExitTransition)
		for _, preset := range presets {
			pr := preset
			ui.Row(c).Key("terminal-preset:"+pr.ID).Transition(presetTr).
				FillWidth().Padding(8, 10).Radius(8).Gap(8).AlignItems(ui.Center).
				BorderWidth(0.5).BorderColor(t.Border).Label("terminal preset row " + pr.Name).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, pr.Name).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).SingleLine()
					sub := pr.Command
					if len(pr.HostCommands) > 0 {
						sub += fmt.Sprintf("  ·  %d 台主机覆盖", len(pr.HostCommands))
					}
					ui.Text(c, sub).Font("monospace").FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).SingleLine()
				})
				editBtn := ui.ButtonBase(c).Height(24).Padding(0, 8).Radius(5).AlignItems(ui.Center).
					Label("edit terminal preset " + pr.ID).Children(func() {
					ui.Text(c, "编辑").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
				})
				if editBtn.Hovered() {
					editBtn.Background(t.SurfaceHover)
				}
				if editBtn.Clicked() {
					a.openEditTerminalPresetEditor(pr)
				}
				settingsIconButton(c, iconTrash, "delete terminal preset "+pr.ID, "删除此预设", false, func() {
					_ = a.deleteTerminalPreset(pr.ID)
				})
			})
		}

		if ed.open {
			ui.Column(c).FillWidth().Padding(10).Radius(8).Gap(8).
				BorderWidth(0.5).BorderColor(t.Border).Background(t.Surface).
				Label("terminal preset editor").Children(func() {
				title := "新建终端预设"
				if ed.editingID != "" {
					title = "编辑终端预设"
				}
				ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text)

				ui.TextInputBase(c, &ed.name).Label("terminal preset name").
					Placeholder("名称（例如 agy）").FontSize(textSize(textInterface, 0)).
					BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).FillWidth().Height(30)

				ui.TextInputBase(c, &ed.command).Label("terminal preset command").
					Placeholder("默认命令（例如 agy）").Font("monospace").FontSize(textSize(textInterface, 0)).
					BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).FillWidth().Height(30)

				// Optional per-host command overrides for paired remote hosts.
				for _, h := range a.remoteHostStates() {
					hostID := strings.TrimSpace(h.HostID)
					if hostID == "" {
						continue
					}
					hostName := strings.TrimSpace(h.Name)
					if hostName == "" {
						hostName = hostID
					}
					val := ed.hostCommands[hostID]
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, hostName).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Width(96).SingleLine()
						ui.TextInputBase(c, &val).Label("terminal preset host override "+hostID).
							Placeholder("留空使用默认命令").Font("monospace").FontSize(textSize(textInterface, -1)).
							BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).MinWidth(0).Grow(1).Height(28)
					})
					ed.hostCommands[hostID] = val
				}

				if ed.errText != "" {
					ui.Text(c, ed.errText).FontSize(textSize(textInterface, -1)).TextColor(t.Danger)
				}

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spacer(c)
					cancelBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(6).AlignItems(ui.Center).
						Label("cancel terminal preset").Children(func() {
						ui.Text(c, "取消").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
					})
					if cancelBtn.Hovered() {
						cancelBtn.Background(t.SurfaceHover)
					}
					if cancelBtn.Clicked() {
						ed.open = false
						ed.errText = ""
					}
					saveBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(6).AlignItems(ui.Center).
						Background(t.Accent).Label("save terminal preset").Children(func() {
						ui.Text(c, "保存").FontSize(textSize(textInterface, -1)).TextColor(t.AccentText)
					})
					if saveBtn.Clicked() {
						a.saveTerminalPresetEditor()
					}
				})
			})
		}
	})
}
