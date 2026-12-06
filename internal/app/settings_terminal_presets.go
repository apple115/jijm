package app

import (
	"strings"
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
