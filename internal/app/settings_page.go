package app

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
	settingspage "jijm/internal/ui/pages/settings"
)

type settingsSection = settingspage.Section

const (
	settingsSectionAppearance    = settingspage.SectionAppearance
	settingsSectionNotifications = settingspage.SectionNotifications
	settingsSectionProjects      = settingspage.SectionProjects
	settingsSectionPaths         = settingspage.SectionPaths
	settingsSectionConnections   = settingspage.SectionConnections
	settingsSectionAbout         = settingspage.SectionAbout
)

func (a *App) settingsFrame(c *ui.Context) {
	settingspage.Render(c, a.settingsModel(c), a.dispatchSettings)
}

func (a *App) settingsModel(c *ui.Context) settingspage.Model {
	f := &a.settingsForm
	m := settingspage.Model{
		SidebarWidth: a.sidebarWidth,
		Section:      f.section,
		Text:         a.settingsTextModel(),
		Body:         a.settingsSectionBody,
	}
	switch f.section {
	case settingsSectionAppearance:
		m.Fonts = a.settingsFontsModel()
		m.ModelChoice = f.modelChoice
		m.ModelCustom = f.modelCustom
		m.ModelErr = f.modelErr
		m.ModelApplied = a.modelChoiceApplied()
		m.ModelFocused = f.modelFocused
		m.Theme = f.theme
	case settingsSectionPaths:
		m.Paths = settingspage.Paths{
			HC:        a.cfg.HCPath,
			Claude:    a.cfg.ClaudePath,
			GitHub:    a.cfg.GitHubPath,
			Repos:     a.cfg.GitHubReposDir,
			HCRestart: a.runCtx == nil,
		}
		m.Presets = a.settingsPresetsModel(c)
	case settingsSectionConnections:
		m.Mobile = a.settingsMobileModel()
		m.Hosts = a.settingsHostsModel(c)
	}
	return m
}

func (a *App) settingsSectionBody(c *ui.Context) {
	switch a.settingsForm.section {
	case settingsSectionNotifications:
		a.settingsNotifications(c)
	case settingsSectionProjects:
		a.settingsProjects(c)
	case settingsSectionAbout:
		a.settingsAbout(c)
	}
}

func (a *App) settingsTextModel() settingspage.TextSizes {
	return settingspage.TextSizes{
		Base: [4]float32{
			textSize(textInterface, 0),
			textSize(textBody, 0),
			textSize(textCode, 0),
			textSize(textTerminal, 0),
		},
		Selected: [4]uint8{
			uint8(textSizePresetForOffset(a.cfg.Sizes.offset(textInterface))),
			uint8(textSizePresetForOffset(a.cfg.Sizes.offset(textBody))),
			uint8(textSizePresetForOffset(a.cfg.Sizes.offset(textCode))),
			uint8(textSizePresetForOffset(a.cfg.Sizes.offset(textTerminal))),
		},
		Family: [4]string{
			a.fontFamily(fontInterface),
			a.fontFamily(fontBody),
			"monospace",
			a.fontFamily(fontTerminal),
		},
	}
}

func (a *App) settingsFonts(c *ui.Context) {
	m := settingspage.Model{
		Text:  a.settingsTextModel(),
		Fonts: a.settingsFontsModel(),
	}
	settingspage.RenderFonts(c, m, a.dispatchSettings)
}

func (a *App) settingsFontsModel() settingspage.Fonts {
	fonts := availableFonts()
	return settingspage.Fonts{
		All:       fonts.all,
		Mono:      fonts.mono,
		Interface: a.settingsFontChoice(fontInterface),
		Body:      a.settingsFontChoice(fontBody),
		Terminal:  a.settingsFontChoice(fontTerminal),
	}
}

func (a *App) settingsFontChoice(target fontTarget) settingspage.FontChoice {
	value := *a.cfg.Fonts.value(target)
	choice := resolvedFont(value, target)
	if choice == "" {
		choice = fontDefaultLabel
	}
	return settingspage.FontChoice{Choice: choice, Default: value == "", Family: a.fontFamily(target)}
}

func (a *App) settingsPresetsModel(c *ui.Context) settingspage.Presets {
	ed := a.terminalPresetEditor()
	presets := a.terminalPresets()
	keys := make([]string, len(presets))
	list := make([]settingspage.TerminalPreset, len(presets))
	for i, p := range presets {
		keys[i] = "terminal-preset:" + p.ID
		list[i] = settingspage.TerminalPreset{
			ID:            p.ID,
			Name:          p.Name,
			Command:       p.Command,
			HostOverrides: len(p.HostCommands),
		}
	}
	editor := settingspage.PresetEditor{
		Open:      ed.open,
		EditingID: ed.editingID,
		Name:      ed.name,
		Command:   ed.command,
		Err:       ed.errText,
	}
	if ed.open {
		for _, h := range a.remoteHostStates() {
			hostID := strings.TrimSpace(h.HostID)
			if hostID == "" {
				continue
			}
			name := strings.TrimSpace(h.Name)
			if name == "" {
				name = hostID
			}
			editor.Hosts = append(editor.Hosts, settingspage.PresetHost{
				ID:    hostID,
				Name:  name,
				Value: ed.hostCommands[hostID],
			})
		}
	}
	return settingspage.Presets{
		List:       list,
		Editor:     editor,
		Transition: a.listExitTransition(c, "terminal-presets", keys, jui.ListRowExitTransition),
	}
}

func (a *App) settingsHostsModel(c *ui.Context) settingspage.Hosts {
	states := a.remoteHostStates()
	now := time.Now()
	hosts := make([]settingspage.RemoteHost, len(states))
	keys := make([]string, len(states))
	for i, state := range states {
		keys[i] = "remote host " + state.HostID
		host := settingspage.RemoteHost{
			ID:       state.HostID,
			Name:     state.Name,
			Kind:     remoteHostKindLabel(state.Kind),
			SyncLine: remoteHostSyncLine(state.LastSync, now),
			Local:    state.Local,
		}
		if version := remoteHostVersionLabel(state.Version); version != "" {
			host.Version = version
			host.VersionTip = "Host 版本 " + strings.TrimSpace(state.Version)
		}
		switch remoteHostStatusFor(state) {
		case remoteHostConnected:
			host.Status = settingspage.HostConnected
		case remoteHostFailed:
			host.Status = settingspage.HostFailed
		}
		if state.LastError != "" {
			host.ErrorLine = remoteHostErrorLine(state.LastError)
			host.ErrorTip = state.LastError
		}
		hosts[i] = host
	}
	return settingspage.Hosts{
		List:       hosts,
		RemoveID:   a.settingsForm.hosts.removeHostID,
		RevealID:   a.settingsForm.hosts.revealHostID,
		Transition: a.listExitTransition(c, "settings-remote-hosts", keys, jui.ListRowExitTransition),
	}
}

func (a *App) settingsMobileModel() settingspage.Mobile {
	f := &a.settingsForm
	status, tone, glyph := a.mobileStatusText()
	relayStatus, relayTone, relayGlyph := a.mobileRelayStatusText()
	return settingspage.Mobile{
		Enabled:     a.mobile.Enabled,
		Port:        f.mobilePort,
		PortLocked:  len(a.mobile.Devices) > 0,
		PortFocused: f.mobilePortFocused,
		Err:         f.mobileErr,
		OffConfirm:  f.mobileOffConfirm,
		Listening:   a.mobileListening(),
		Status:      status,
		StatusTone:  tone,
		StatusGlyph: glyph,
		Relay: settingspage.Relay{
			Enabled:     a.mobile.Relay.Enabled,
			URL:         f.mobileRelayURL,
			Focused:     f.mobileRelayFocused,
			Err:         f.mobileRelayErr,
			Status:      relayStatus,
			StatusTone:  relayTone,
			StatusGlyph: relayGlyph,
			Error:       a.mobileRelayError(),
			Room:        a.mobile.Relay.Room,
			ResetOpen:   f.relayResetOpen,
		},
		GUIMode:    a.guiClient,
		ScreenCast: runtime.GOOS == "darwin",
	}
}

func (a *App) mobileRelayStatusText() (string, settingspage.Tone, settingspage.Glyph) {
	if !a.mobile.Relay.Enabled {
		return "未启用", settingspage.ToneMuted, settingspage.GlyphDot
	}
	state := a.localMobile.state
	if state.RelayConnected {
		return "已连接", settingspage.ToneSuccess, settingspage.GlyphDot
	}
	if state.RelayError != "" {
		return "连接失败", settingspage.ToneDanger, settingspage.GlyphAlert
	}
	if state.Listening {
		return "连接中", settingspage.ToneWarning, settingspage.GlyphDot
	}
	return "未启用", settingspage.ToneMuted, settingspage.GlyphDot
}

func (a *App) mobileStatusText() (string, settingspage.Tone, settingspage.Glyph) {
	link := a.remoteChatLinkForHost(a.localExecutionHostID())
	if link == nil || link.State() != remoteChatOnline {
		return "本机 host 未连接", settingspage.ToneWarning, settingspage.GlyphAlert
	}
	if a.localMobile.state.Port == 0 {
		return "正在读取设置", settingspage.ToneMuted, settingspage.GlyphDot
	}
	if !a.mobileListening() {
		if a.mobile.Enabled {
			return "未监听", settingspage.ToneWarning, settingspage.GlyphAlert
		}
		return "未启用", settingspage.ToneMuted, settingspage.GlyphDot
	}
	if n := a.mobileConnectedCount(); n > 0 {
		return fmt.Sprintf("已连接 %d 台", n), settingspage.ToneSuccess, settingspage.GlyphDot
	}
	host := "127.0.0.1"
	if len(a.mobile.Hosts) > 1 {
		host = a.mobile.Hosts[0]
	}
	return fmt.Sprintf("监听中 · %s:%d", host, a.mobile.Port), settingspage.ToneSuccess, settingspage.GlyphDot
}

func (a *App) selectSettingsSection(section settingsSection) {
	if a.settingsForm.section == settingsSectionProjects && section != settingsSectionProjects {
		a.leaveProjectSettings()
	}
	a.settingsForm.section = section
}

func pathTargetFor(target settingspage.PathTarget) string {
	switch target {
	case settingspage.PathClaude:
		return pathTargetClaude
	case settingspage.PathGitHub:
		return pathTargetGitHub
	case settingspage.PathRepos:
		return pathTargetGitHubRepos
	default:
		return pathTargetHC
	}
}

func fontTargetFor(target settingspage.FontTarget) fontTarget {
	switch target {
	case settingspage.FontBody:
		return fontBody
	case settingspage.FontTerminal:
		return fontTerminal
	default:
		return fontInterface
	}
}

func textCategoryFor(category settingspage.TextCategory) textCategory {
	switch category {
	case settingspage.TextBody:
		return textBody
	case settingspage.TextCode:
		return textCode
	case settingspage.TextTerminal:
		return textTerminal
	default:
		return textInterface
	}
}

func (a *App) dispatchSettings(cmd settingspage.Command) {
	switch cmd := cmd.(type) {
	case settingspage.Close:
		a.closeSettings()
	case settingspage.SelectSection:
		a.selectSettingsSection(cmd.Section)
	case settingspage.SetModelChoice:
		a.settingsForm.modelChoice = cmd.Value
		a.onModelChoiceChanged()
	case settingspage.SetModelCustom:
		a.settingsForm.modelCustom = cmd.Value
		a.settingsForm.modelErr = ""
	case settingspage.SetModelFocus:
		a.settingsForm.modelFocused = cmd.Focused
	case settingspage.ApplyModel:
		a.applySettingsModel()
	case settingspage.SetTheme:
		a.settingsForm.theme = cmd.Value
		a.applySettingsTheme()
	case settingspage.SetFont:
		a.applySettingsFont(fontTargetFor(cmd.Target), cmd.Choice)
	case settingspage.ResetFont:
		a.applySettingsFont(fontTargetFor(cmd.Target), "")
	case settingspage.SetTextSize:
		a.applySettingsTextSize(textCategoryFor(cmd.Category), textSizePreset(cmd.Preset))
	case settingspage.BrowsePath:
		a.openSettingsFilePicker(pathTargetFor(cmd.Target))
	case settingspage.DetectPath:
		a.detectPath(pathTargetFor(cmd.Target))
	case settingspage.ResetPath:
		a.resetPath(pathTargetFor(cmd.Target))
	case settingspage.AddTerminalPreset:
		a.openNewTerminalPresetEditor()
	case settingspage.EditTerminalPreset:
		if preset, ok := a.terminalPresetByID(cmd.ID); ok {
			a.openEditTerminalPresetEditor(preset)
		}
	case settingspage.DeleteTerminalPreset:
		_ = a.deleteTerminalPreset(cmd.ID)
	case settingspage.SetTerminalPresetName:
		a.terminalPresetEditor().name = cmd.Value
	case settingspage.SetTerminalPresetCommand:
		a.terminalPresetEditor().command = cmd.Value
	case settingspage.SetTerminalPresetHostCommand:
		a.terminalPresetEditor().hostCommands[cmd.HostID] = cmd.Value
	case settingspage.SaveTerminalPreset:
		a.saveTerminalPresetEditor()
	case settingspage.CancelTerminalPreset:
		ed := a.terminalPresetEditor()
		ed.open = false
		ed.errText = ""
	case settingspage.SetMobileEnabled:
		a.changeHostRole(cmd.Enabled)
	case settingspage.SetMobilePort:
		a.settingsForm.mobilePort = cmd.Value
	case settingspage.SetMobilePortFocus:
		a.settingsForm.mobilePortFocused = cmd.Focused
	case settingspage.ApplyMobilePort:
		a.applyMobilePort()
	case settingspage.CancelMobileOff:
		a.cancelHostRoleOff()
	case settingspage.ConfirmMobileOff:
		a.confirmHostRoleOff()
	case settingspage.SetRelayEnabled:
		f := &a.settingsForm
		f.mobileRelayErr = ""
		if err := a.setMobileRelayEnabled(cmd.Enabled); err != nil {
			f.mobileRelayErr = err.Error()
		}
		f.mobileRelayURL = a.mobile.Relay.URL
	case settingspage.SetRelayURL:
		a.settingsForm.mobileRelayURL = cmd.Value
		a.settingsForm.mobileRelayErr = ""
	case settingspage.SetRelayURLFocus:
		a.settingsForm.mobileRelayFocused = cmd.Focused
	case settingspage.ApplyRelayURL:
		a.applyMobileRelayURL()
	case settingspage.RequestRelayReset:
		a.settingsForm.relayResetOpen = true
	case settingspage.CancelRelayReset:
		a.settingsForm.relayResetOpen = false
	case settingspage.ConfirmRelayReset:
		f := &a.settingsForm
		f.relayResetOpen = false
		if err := a.regenerateMobileRelayRoom(); err != nil {
			f.mobileRelayErr = err.Error()
		}
	case settingspage.RequestScreenRecording:
		a.requestScreenRecording()
	case settingspage.RequestScreenControl:
		a.requestScreenControl()
	case settingspage.OpenMobilePairing:
		a.openMobilePairing()
	case settingspage.SyncRemoteHost:
		a.syncRemoteHostNow(cmd.HostID)
	case settingspage.RequestRemoveRemoteHost:
		a.requestRemoveRemoteHost(cmd.HostID)
	case settingspage.CancelRemoveRemoteHost:
		a.cancelRemoveRemoteHost()
	case settingspage.ConfirmRemoveRemoteHost:
		a.confirmRemoveRemoteHost()
	case settingspage.OpenAddRemoteHost:
		a.openAddRemoteHost()
	case settingspage.HostRevealed:
		if a.settingsForm.hosts.revealHostID == cmd.HostID {
			a.settingsForm.hosts.revealHostID = ""
		}
	}
}

func settingsActionInk(t *ui.Theme, hovered bool) ui.Color {
	return settingspage.ActionInk(t, hovered)
}
