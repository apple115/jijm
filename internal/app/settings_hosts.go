package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
	settingspage "jijm/internal/ui/pages/settings"
)

// settingsHostsForm is the 远端 host section's editing state. It lives on
// the UI thread with the rest of settingsFormState; RemoteHostState itself
// is read fresh from the manager every frame.
type settingsHostsForm struct {
	addOpen bool
	// addURI is the pasted pairing link. addErr is why the last one was
	// refused; the dialog stays open while it shows.
	addURI string
	addErr string
	// removeHostID is the host whose removal is waiting for confirmation.
	// An empty id means no confirmation is open.
	removeHostID string
	revealHostID string
}

// remoteHostStatus is the one state a host row shows. An error outranks a
// live connection: LastError is cleared only by the next complete session,
// so the row keeps saying what is wrong until it is fixed.
type remoteHostStatus int

const (
	remoteHostOffline remoteHostStatus = iota
	remoteHostConnected
	remoteHostFailed
)

func remoteHostStatusFor(state RemoteHostState) remoteHostStatus {
	switch {
	case state.LastError != "":
		return remoteHostFailed
	case state.Connected:
		return remoteHostConnected
	}
	return remoteHostOffline
}

// remoteHostKindLabel is the kind's display spelling; the stored value stays
// the wire's lowercase enum.
func remoteHostKindLabel(kind string) string {
	switch kind {
	case "macos":
		return "macOS"
	case "linux":
		return "Linux"
	case "vps":
		return "VPS"
	}
	return kind
}

func remoteHostVersionLabel(version string) string {
	version = strings.TrimSpace(version)
	version = strings.TrimPrefix(version, "v")
	if version == "" {
		return ""
	}
	return "v" + version
}

// hostRoleOffWarning is the exact consequence of disabling the local host
// (spec 11.2): bound chats keep their data and queue, and v1 has no
// migration to another host.
const hostRoleOffWarning = settingspage.HostRoleOffWarning

// remoteHostErrorLineMax is how much of a failure the row's second line
// shows. The whole message stays in its tooltip.
const remoteHostErrorLineMax = 160

// remoteHostErrorLine flattens a failure to one line and cuts it to the
// row's budget without splitting a rune.
func remoteHostErrorLine(msg string) string {
	msg = strings.Join(strings.Fields(msg), " ")
	runes := []rune(msg)
	if len(runes) <= remoteHostErrorLineMax {
		return msg
	}
	return string(runes[:remoteHostErrorLineMax]) + "…"
}

// remoteHostSyncLine is the row's quiet second line: when the last complete
// session finished, or that the host has never synced. Recent ages read as
// data ("5 分钟前"); older ones keep the absolute time.
func remoteHostSyncLine(lastSync, now time.Time) string {
	if lastSync.IsZero() {
		return "Never synced"
	}
	d := now.Sub(lastSync)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "Synced just now"
	case d < time.Hour:
		return fmt.Sprintf("Synced %d min ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("Synced %d hr ago", int(d/time.Hour))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("Synced %d days ago", int(d/(24*time.Hour)))
	default:
		return "Synced " + lastSync.Format("2006-01-02 15:04")
	}
}

// resetSettingsHostsForm closes everything the host section had open when
// the settings modal opens; a previous visit's dialog must not reappear.
func (a *App) resetSettingsHostsForm() {
	a.settingsForm.hosts = settingsHostsForm{}
	a.settingsForm.mobileOffConfirm = false
}

// remoteHostStates reads the manager without going through onStateLoop.
// The frame already runs on the state loop, and RemoteHosts would queue
// behind itself (or behind a headless caller that never drains) if called
// here. The manager's states call is the same snapshot RemoteHosts returns.
func (a *App) remoteHostStates() []RemoteHostState {
	if a.remoteHosts == nil {
		return nil
	}
	states := a.remoteHosts.states()
	if !a.guiClient {
		return states
	}
	for i := range states {
		link := a.remoteChats[states[i].HostID]
		if link == nil {
			continue
		}
		switch link.State() {
		case remoteChatOnline:
			states[i].Connected = true
			states[i].LastError = ""
		case remoteChatConnecting:
			states[i].Connected = false
			if errText := link.LastError(); errText != "" {
				states[i].LastError = errText
			}
		default:
			states[i].Connected = false
			if errText := link.LastError(); errText != "" {
				states[i].LastError = errText
			}
		}
	}
	return states
}

// settingsRemoteHosts draws the 远端 host section: the empty state, one row
// per paired host, and the entry to the add dialog.
func (a *App) settingsRemoteHosts(c *ui.Context) {
	t := c.Theme()
	states := a.remoteHostStates()
	now := time.Now()
	ui.Column(c).FillWidth().Gap(8).Label("remote hosts settings").Children(func() {
		if len(states) == 0 {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "No remote hosts yet").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Grow(1)
				a.addRemoteHostButton(c)
			})
			return
		}
		keys := make([]string, len(states))
		for i, state := range states {
			keys[i] = "remote host " + state.HostID
		}
		tr := a.listExitTransition(c, "settings-remote-hosts", keys, listRowExitTransition)
		for _, state := range states {
			a.settingsRemoteHostRow(c, state, now, tr)
		}
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			a.addRemoteHostButton(c)
		})
	})
}

func (a *App) addRemoteHostButton(c *ui.Context) {
	actionButton(c, actionNeutral, "Add host…", "add remote host",
		"Paste the pairing link from the host", false, a.openAddRemoteHost)
}

// settingsRemoteHostRow is one host: status, name, kind and the two
// actions, then the last sync or the last failure. Removal asks in place
// and only forgets this machine's pairing record.
func (a *App) settingsRemoteHostRow(c *ui.Context, state RemoteHostState, now time.Time, tr ui.ElementTransition) {
	t, f := c.Theme(), &a.settingsForm
	name := strings.TrimSpace(state.Name)
	if name == "" {
		name = state.HostID
	}
	glyph, color, statusTip := iconDot, t.TextMuted, "离线"
	switch remoteHostStatusFor(state) {
	case remoteHostConnected:
		color, statusTip = t.Success, "已连接"
	case remoteHostFailed:
		glyph, color, statusTip = iconAlert, t.Danger, "连接出错"
	}
	row := ui.Column(c).Key("remote host "+state.HostID).Transition(tr).
		FillWidth().Gap(3).Padding(0, 0, 2, 0)
	if f.hosts.revealHostID == state.HostID {
		row.ScrollIntoView()
		f.hosts.revealHostID = ""
	}
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0).Tooltip(statusTip)
			ui.Text(c, name).FontSize(textSize(textInterface, 1)).SingleLine().MinWidth(0).Grow(1).Tooltip(state.HostID)
			ui.Text(c, remoteHostKindLabel(state.Kind)).FontSize(textSize(textInterface, 0)).
				TextColor(t.TextMuted).SingleLine().Shrink(0)
			iconButton(c, iconRefresh, "sync remote host "+state.HostID, "立即同步", false,
				func() { a.syncRemoteHostNow(state.HostID) })
			if !state.Local {
				iconButton(c, iconTrash, "remove remote host "+state.HostID, "移除配对", false,
					func() { a.requestRemoveRemoteHost(state.HostID) })
			}
		})
		line, lineColor, tip := remoteHostSyncLine(state.LastSync, now), t.TextMuted, ""
		if state.LastError != "" {
			line, lineColor, tip = remoteHostErrorLine(state.LastError), t.Danger, state.LastError
		}
		second := ui.Text(c, line).FontSize(textSize(textInterface, 0)).TextColor(lineColor).SingleLine().
			MinWidth(0).Grow(1).Padding(20, 0, 0, 0)
		if tip != "" {
			second.Tooltip(tip)
		}
		if f.hosts.removeHostID != state.HostID {
			return
		}
		ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
			ui.Text(c, "移除这台 host？").FontSize(textSize(textInterface, 1)).Bold().FillWidth()
			ui.Text(c, "只删除本机的配对记录，host 上的文档和会话不受影响。").
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
			destructiveFooter(c, "cancel remove remote host", "移除", "confirm remove remote host",
				"从本机移除配对记录", "", false,
				a.cancelRemoveRemoteHost, a.confirmRemoveRemoteHost)
		})
	})
}

// openAddRemoteHost starts the add dialog with an empty field. A previous
// refusal never carries into the next attempt.
func (a *App) openAddRemoteHost() {
	f := &a.settingsForm.hosts
	f.addOpen = true
	f.addURI = ""
	f.addErr = ""
}

// submitAddRemoteHost pairs the pasted link. A refusal keeps the dialog
// open with its reason next to the field; success closes it and the next
// frame lists the new host from the manager.
func (a *App) submitAddRemoteHost() {
	f := &a.settingsForm.hosts
	uri := strings.TrimSpace(f.addURI)
	if uri == "" {
		f.addErr = "请粘贴 host 的配对链接"
		return
	}
	if _, err := a.AddRemoteHost(uri); err != nil {
		f.addErr = err.Error()
		return
	}
	f.addOpen = false
	f.addURI = ""
	f.addErr = ""
}

func (a *App) requestRemoveRemoteHost(hostID string) {
	a.settingsForm.hosts.removeHostID = hostID
}

func (a *App) cancelRemoveRemoteHost() {
	a.settingsForm.hosts.removeHostID = ""
}

// confirmRemoveRemoteHost forgets the pairing. A failure (the record was
// already gone) is surfaced like every other action and the row refreshes
// from the registry.
func (a *App) confirmRemoveRemoteHost() {
	f := &a.settingsForm.hosts
	hostID := f.removeHostID
	if hostID == "" {
		return
	}
	f.removeHostID = ""
	if err := a.RemoveRemoteHost(hostID); err != nil {
		a.notify(err.Error(), true)
	}
}

// syncRemoteHostNow asks one host for an immediate session. The manager
// reports an unknown or stopped host, and the row keeps showing the result
// through RemoteHosts on later frames.
func (a *App) syncRemoteHostNow(hostID string) {
	if err := a.RemoteHostSyncNow(hostID); err != nil {
		a.notify(err.Error(), true)
	}
}

// changeHostRole is the 移动端 switch's change handler. The switch is the
// local host role: turning it on starts the listener at once, while turning
// it off must be confirmed because bound chats queue until it is back on.
func (a *App) changeHostRole(on bool) {
	f := &a.settingsForm
	f.mobileErr = ""
	if !on {
		f.mobileOffConfirm = true
		return
	}
	f.mobileOffConfirm = false
	if err := a.setMobileEnabled(true); err != nil {
		f.mobileErr = err.Error()
	}
	f.mobilePort = strconv.Itoa(a.mobile.Port)
}

func (a *App) cancelHostRoleOff() {
	a.settingsForm.mobileOffConfirm = false
}

// confirmHostRoleOff disables the local host after the person accepted the
// queueing consequence. The existing error handling still applies.
func (a *App) confirmHostRoleOff() {
	f := &a.settingsForm
	f.mobileOffConfirm = false
	f.mobileErr = ""
	if err := a.setMobileEnabled(false); err != nil {
		f.mobileErr = err.Error()
	}
	f.mobilePort = strconv.Itoa(a.mobile.Port)
}

// addRemoteHostView is the small add dialog: one field for the pasted link.
// A pairing URI is text, not a path, so a text field is the right input.
func (a *App) addRemoteHostView(c *ui.Context) {
	if !a.settingsOpen {
		return
	}
	f := &a.settingsForm.hosts
	dialogPanelWidth(c, &f.addOpen, "add remote host dialog", dialogWidthForm, 320,
		func(width, height float32) {
			t := c.Theme()
			dialogHeader(c, jui.IconServer, "添加远端 host", "", "close add remote host",
				func() { f.addOpen = false })
			ui.Text(c, "在 host 上生成配对链接，粘贴到这里。").
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
			in := ui.TextInput(c, &f.addURI).Label("remote host pairing uri").
				FontSize(textSize(textInterface, 0)).Placeholder("jijm://pair?...").BorderWidth(0.5).
				FillWidth().Height(28)
			if in.Changed() {
				f.addErr = ""
			}
			if in.Submitted() {
				a.submitAddRemoteHost()
			}
			if f.addErr != "" {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger).Width(18).Shrink(0)
					ui.Text(c, f.addErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
						SingleLine().MinWidth(0).Grow(1).Tooltip(f.addErr)
				})
			}
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel add remote host",
					"取消并关闭", false, func() { f.addOpen = false })
				actionButton(c, actionPrimary, "添加", "confirm add remote host",
					"添加配对记录", strings.TrimSpace(f.addURI) == "", a.submitAddRemoteHost)
			})
		})
}
