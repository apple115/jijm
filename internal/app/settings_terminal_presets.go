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

type terminalPresetEditorState struct {
	open         bool
	editingID    string
	name         string
	command      string
	hostCommands map[string]string
	errText      string
	hostVals     map[string]*string
	nameSig      *ui.Signal[string]
	commandSig   *ui.Signal[string]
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

// hostValue is the stable field one host's override is typed into, so its
// text input keeps a signal of its own across rebuilds.
func (ed *terminalPresetEditorState) hostValue(hostID string) *string {
	if ed.hostVals == nil {
		ed.hostVals = make(map[string]*string)
	}
	if value, ok := ed.hostVals[hostID]; ok {
		return value
	}
	value := new(string)
	*value = ed.hostCommands[hostID]
	ed.hostVals[hostID] = value
	return value
}

func (a *App) openNewTerminalPresetEditor() {
	ed := a.terminalPresetEditor()
	ed.open = true
	ed.editingID = ""
	ed.name = ""
	ed.command = ""
	ed.hostCommands = make(map[string]string)
	ed.hostVals = nil
	ed.errText = ""
	if ed.nameSig != nil {
		ed.nameSig.Set("")
	}
	if ed.commandSig != nil {
		ed.commandSig.Set("")
	}
	a.publishUI()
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
	ed.hostVals = nil
	ed.errText = ""
	if ed.nameSig != nil {
		ed.nameSig.Set(ed.name)
	}
	if ed.commandSig != nil {
		ed.commandSig.Set(ed.command)
	}
	a.publishUI()
}

func (a *App) saveTerminalPresetEditor() {
	ed := a.terminalPresetEditor()
	name := strings.TrimSpace(ed.name)
	cmd := strings.TrimSpace(ed.command)
	if name == "" || cmd == "" {
		ed.errText = "名称和默认命令不能为空"
		a.publishUI()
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
		a.publishUI()
		return
	}
	ed.open = false
	ed.errText = ""
	a.publishUI()
}

// terminalPresetsSignature names what the preset rows show, so saving,
// deleting or editing a preset wakes the list that draws them.
func terminalPresetsSignature(presets []TerminalPreset) string {
	var b strings.Builder
	for _, p := range presets {
		b.WriteString(p.ID)
		b.WriteByte(0)
		b.WriteString(p.Name)
		b.WriteByte(0)
		b.WriteString(p.Command)
		b.WriteByte(0)
		fmt.Fprintf(&b, "%d", len(p.HostCommands))
		b.WriteByte(0)
	}
	return b.String()
}

// settingsTerminalPresetsSection renders the synced quick-launch terminal
// presets list and editor inside Settings.
func (a *App) settingsTerminalPresetsSection() {
	ed := a.terminalPresetEditor()
	nameSig := a.bindString(&ed.name)
	commandSig := a.bindString(&ed.command)
	ed.nameSig, ed.commandSig = nameSig, commandSig
	signature := sel(a, func() string {
		state := "closed"
		if ed.open {
			state = "open:" + ed.editingID
		}
		return state + "\x00" + terminalPresetsSignature(a.terminalPresets())
	})
	errShown := sel(a, func() bool { return ed.errText != "" })
	errText := sel(a, func() string { return ed.errText })

	t := ui.Current().Theme()
	ui.Column().Style(s.Width(s.Fill), s.Gap(16), s.Padding(16, 0, 0, 0)).Label("terminal presets section").Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
			settingsIconBox(iconTerminal, settingsTextSecondary(t))
			ui.Text(i18n.T("Launch presets", "终端快捷启动")).Style(s.FontSize(textSize(textInterface, 0.5)), s.FontWeight(600), s.TextColor(settingsTextPrimary(t)), s.Grow(1))
			addBtn := ui.ButtonBase().Style(s.Height(26), s.Padding(0, 12), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Background(settingsSurface(t)), s.Hover(s.Background(settingsSurfaceHover(t)))).Label("add terminal preset").
				Children(func() {
					ui.Icon(iconPlus).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextPrimary(t)))
					ui.Text(i18n.T("Add preset", "添加预设")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextPrimary(t)))
				})
			addBtn.OnClick(func() {
				a.openNewTerminalPresetEditor()
			})
		})

		presets := selFunc(a, func() []TerminalPreset { return a.terminalPresets() }, func(x, y []TerminalPreset) bool {
			return terminalPresetsSignature(x) == terminalPresetsSignature(y)
		})
		_ = signature
		ui.Show(sel(a, func() bool { return len(presets.Get()) == 0 && !ed.open }), func() {
			ui.Text(i18n.T("No launch presets yet.", "还没有配置快捷启动预设。")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)))
		})
		ui.For(presets, func(pr TerminalPreset) string { return pr.ID }, func(pr TerminalPreset) {
			a.terminalPresetRow(pr, jui.ListRowExitTransition)
		})
		ui.Show(sel(a, func() bool { return ed.open }), func() {
			a.terminalPresetEditorView(ed, nameSig, commandSig, errShown, errText)
		})
	})
}

func (a *App) terminalPresetRow(pr TerminalPreset, tr s.Attr) {
	t := ui.Current().Theme()
	ui.Row().Key("terminal-preset:"+pr.ID).Style(tr).
		Style(s.Width(s.Fill), s.Padding(12, 0), s.Gap(12), s.Align(s.Center)).Group().Label("terminal preset row " + pr.Name).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Text(pr.Name).Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(600), s.TextColor(settingsTextPrimary(t)), s.SingleLine(true))
			sub := pr.Command
			if len(pr.HostCommands) > 0 {
				sub += fmt.Sprintf("  ·  %d 台主机覆盖", len(pr.HostCommands))
			}
			ui.Text(sub).Style(s.Font("monospace"), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)), s.SingleLine(true))
		})
		actions := ui.Row().Style(s.Gap(4), s.NoShrink(true),
			s.Opacity(0),
			s.GroupHover(s.Opacity(1)),
			s.GroupFocusWithin(s.Opacity(1)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
		actions.Children(func() {
			editBtn := ui.ButtonBase().Style(s.Height(26), s.Padding(0, 12), s.Radius(6), s.Align(s.Center), s.Hover(s.Background(settingsSurfaceHover(t)))).
				Label("edit terminal preset " + pr.ID).Children(func() {
				ui.Text(i18n.T("Edit", "编辑")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)))
			})
			editBtn.OnClick(func() {
				a.openEditTerminalPresetEditor(pr)
			})
			settingsIconButton(iconTrash, "delete terminal preset "+pr.ID, i18n.T("Delete preset", "删除此预设"), false, func() {
				_ = a.deleteTerminalPreset(pr.ID)
				a.publishUI()
			})
		})
	})
}

func (a *App) terminalPresetEditorView(ed *terminalPresetEditorState, nameSig, commandSig *ui.Signal[string], errShown *ui.Memo[bool], errText *ui.Memo[string]) {
	t := ui.Current().Theme()
	title := i18n.T("New launch preset", "新建终端预设")
	if ed.editingID != "" {
		title = i18n.T("Edit launch preset", "编辑终端预设")
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(16, 0), s.Gap(12)).
		Label("terminal preset editor").Children(func() {
		ui.Text(title).Style(s.FontSize(textSize(textInterface, 0.5)), s.FontWeight(600), s.TextColor(settingsTextPrimary(t)))

		nameIn := ui.TextInputBase(nameSig).
			Placeholder(i18n.T("Name (e.g. agy)", "名称（例如 agy）")).Label("terminal preset name").
			Style(s.FontSize(textSize(textInterface, -0.5)), s.BorderWidth(0), s.Background(settingsSurface(t)), s.Radius(6), s.Padding(0, 12), s.Width(s.Fill), s.Height(28))
		nameIn.OnChange(func() {
			ed.name = nameSig.Peek()
			a.publishUI()
		})

		commandIn := ui.TextInputBase(commandSig).
			Placeholder(i18n.T("Default command (e.g. agy)", "默认命令（例如 agy）")).Label("terminal preset command").
			Style(s.Font("monospace"), s.FontSize(textSize(textInterface, -0.5)), s.BorderWidth(0), s.Background(settingsSurface(t)), s.Radius(6), s.Padding(0, 12), s.Width(s.Fill), s.Height(28))
		commandIn.OnChange(func() {
			ed.command = commandSig.Peek()
			a.publishUI()
		})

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
			hostValue := ed.hostValue(hostID)
			hostSig := a.bindString(hostValue)
			ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
				ui.Text(hostName).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)), s.Width(96), s.SingleLine(true))
				in := ui.TextInputBase(hostSig).
					Placeholder("留空使用默认命令").Label("terminal preset host override "+hostID).
					Style(s.Font("monospace"), s.FontSize(textSize(textInterface, -0.5)), s.BorderWidth(0), s.Background(settingsSurface(t)), s.Radius(6), s.Padding(0, 12), s.MinWidth(0), s.Grow(1), s.Height(28))
				in.OnChange(func() {
					ed.hostCommands[hostID] = hostSig.Peek()
					a.publishUI()
				})
			})
		}

		ui.Show(errShown, func() {
			ui.Text(errText).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Danger))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Spacer()
			cancelBtn := ui.ButtonBase().Style(s.Height(28), s.Padding(0, 16), s.Radius(6), s.Align(s.Center), s.Hover(s.Background(settingsSurfaceHover(t)))).
				Label("cancel terminal preset").Children(func() {
				ui.Text(i18n.T("Cancel", "取消")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)))
			})
			cancelBtn.OnClick(func() {
				ed.open = false
				ed.errText = ""
				a.publishUI()
			})
			saveBtn := ui.ButtonBase().Style(s.Height(28), s.Padding(0, 16), s.Radius(6), s.Align(s.Center), s.Background(settingsAccent(t))).Label("save terminal preset").Children(func() {
				ui.Text(i18n.T("Save", "保存")).Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(s.Hex("#FFFFFF")))
			})
			saveBtn.OnClick(func() {
				a.saveTerminalPresetEditor()
			})
		})
	})
}
