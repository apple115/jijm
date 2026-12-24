package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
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
func hostRoleOffWarning() string {
	return settingspage.HostRoleOffWarning()
}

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
	return remoteHostSyncLineT(lastSync, now, func(en, _ string) string { return en })
}

// remoteHostSyncLineT is remoteHostSyncLine through a (english, chinese)
// template pair, so the mobile row localizes the same thresholds the
// desktop row shows.
func remoteHostSyncLineT(lastSync, now time.Time, tr func(en, zh string) string) string {
	if lastSync.IsZero() {
		return tr("Never synced", "从未同步")
	}
	d := now.Sub(lastSync)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return tr("Synced just now", "刚刚同步")
	case d < time.Hour:
		return fmt.Sprintf(tr("Synced %d min ago", "%d 分钟前同步"), int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf(tr("Synced %d hr ago", "%d 小时前同步"), int(d/time.Hour))
	case d < 7*24*time.Hour:
		return fmt.Sprintf(tr("Synced %d days ago", "%d 天前同步"), int(d/(24*time.Hour)))
	default:
		return fmt.Sprintf(tr("Synced %s", "同步于 %s"), lastSync.Format("2006-01-02 15:04"))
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
	// Pairings minted before links carried a host name have no Name in the
	// record; once sync has delivered the host's workspace row, backfill
	// the record so every surface labels the host instead of its raw id.
	if a.localDocs != nil && a.remoteHosts.PairedHostManager != nil {
		for i := range states {
			if strings.TrimSpace(states[i].Name) != "" {
				continue
			}
			if name := strings.TrimSpace(a.localDocs.HostName(states[i].HostID)); name != "" {
				a.remoteHosts.FillHostName(states[i].HostID, name)
				states[i].Name = name
			}
		}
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

// remoteHostsSignature names everything a host row shows, so a change in the
// manager wakes the section that draws the rows.
func remoteHostsSignature(states []RemoteHostState, now time.Time) string {
	var b strings.Builder
	for _, state := range states {
		b.WriteString(state.HostID)
		b.WriteByte(0)
		b.WriteString(state.Name)
		b.WriteByte(0)
		b.WriteString(state.Kind)
		b.WriteByte(0)
		if state.Local {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		if state.Connected {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		b.WriteString(state.LastError)
		b.WriteByte(0)
		b.WriteString(remoteHostSyncLine(state.LastSync, now))
		b.WriteByte(0)
	}
	return b.String()
}

// settingsRemoteHosts draws the 远端 host section: the empty state, one row
// per paired host, and the entry to the add dialog.
func (a *App) settingsRemoteHosts() {
	signature := sel(a, func() string {
		return a.settingsForm.hosts.removeHostID + "\x00" + remoteHostsSignature(a.remoteHostStates(), time.Now())
	})
	ui.Dynamic(func() {
		_ = signature.Get()
		states := a.remoteHostStates()
		now := time.Now()
		ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Label("remote hosts settings").Children(func() {
			if len(states) == 0 {
				ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space16), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("No remote hosts yet", i18n.T("No remote hosts yet", "还没有添加远端 host"))).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(ui.Current().Theme())), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
					a.addRemoteHostButton()
				})
				return
			}
			keys := make([]string, len(states))
			for i, state := range states {
				keys[i] = "remote host " + state.HostID
			}
			tr := a.listExitTransition("settings-remote-hosts", keys, jui.ListRowExitMotion())
			for _, state := range states {
				a.settingsRemoteHostRow(state, now, tr)
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space16), s.Justify(s.End)).Children(func() {
				a.addRemoteHostButton()
			})
		})
	})
}

func (a *App) addRemoteHostButton() {
	actionButton(actionNeutral, i18n.T("Add host…", i18n.T("Add host…", "添加 host…")), "add remote host",
		i18n.T("Paste the pairing link from the host", i18n.T("Paste a pairing link from a host", "粘贴 host 生成的配对链接")), false, a.openAddRemoteHost)
}

// settingsRemoteHostRow is one host: status, name, kind and the two
// actions, then the last sync or the last failure. Removal asks in place
// and only forgets this machine's pairing record.
func (a *App) settingsRemoteHostRow(state RemoteHostState, now time.Time, tr s.Attr) {
	f := &a.settingsForm
	name := strings.TrimSpace(state.Name)
	if name == "" {
		name = state.HostID
	}
	status := remoteHostStatusFor(state)
	color, statusTip := s.Palette.TextMuted, i18n.T("Offline", "离线")
	switch status {
	case remoteHostConnected:
		color, statusTip = s.Palette.Success, i18n.T("Connected", "已连接")
	case remoteHostFailed:
		color, statusTip = s.Palette.Danger, i18n.T("Connection error", "连接出错")
	}
	t := ui.Current().Theme()
	row := ui.Column().Key("remote host "+state.HostID).Style(tr).
		Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Padding(jui.Space12, jui.Space16), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(t.Border))
	if f.hosts.revealHostID == state.HostID {
		row.ScrollIntoView(ui.ScrollIntoViewOptions{})
		f.hosts.revealHostID = ""
	}
	syncLine := remoteHostSyncLineT(state.LastSync, now, func(en, zh string) string { return i18n.T(en, zh) })
	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Group().Children(func() {
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(jui.RadiusXS), s.Background(color), s.NoShrink(true)).Tooltip(statusTip)
			ui.Text(name).Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(settingsTextPrimary(t)), s.SingleLine(true), s.NoShrink(true)).Tooltip(state.HostID)
			ui.Text(syncLine).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(settingsTextSecondary(t)), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
			if status == remoteHostOffline {
				a.spinner("sync-host-"+state.HostID, s.Palette.TextMuted)
			}
			ui.Text(remoteHostKindLabel(state.Kind)).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(settingsTextSecondary(t)), s.SingleLine(true), s.NoShrink(true))
			actions := ui.Row().Style(s.Gap(jui.Space4), s.NoShrink(true),
				s.Opacity(0.55),
				s.GroupHover(s.Opacity(1)),
				s.GroupFocusWithin(s.Opacity(1)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
			actions.Children(func() {
				settingsIconButton(iconRefresh, "sync remote host "+state.HostID, i18n.T("Sync now", "立即同步"), false,
					func() { a.syncRemoteHostNow(state.HostID) })
				if !state.Local {
					settingsIconButton(iconTrash, "remove remote host "+state.HostID, i18n.T("Remove pairing", "移除配对"), false,
						func() { a.requestRemoveRemoteHost(state.HostID) })
				}
			})
		})
		if state.LastError != "" {
			ui.Text(remoteHostErrorLine(state.LastError)).
				Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Width(s.Fill), s.Padding(0, 0, 0, jui.Space20)).
				Tooltip(state.LastError)
		}
		if f.hosts.removeHostID != state.HostID {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Padding(jui.Space16, 0, jui.Space8, 0)).Children(func() {
			ui.Text(i18n.T("Remove this host?", "移除这台 host？")).Style(s.FontSize(textSize(textInterface, 0.5)), s.FontWeight(600), s.TextColor(settingsTextPrimary(t)), s.Width(s.Fill))
			ui.Text(i18n.T("Only this Mac's pairing record is deleted; documents and sessions on the host are unaffected.", "只删除本机的配对记录，host 上的文档和会话不受影响。")).
				Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)), s.Width(s.Fill))
			destructiveFooter("cancel remove remote host", i18n.T("Remove", "移除"), "confirm remove remote host",
				i18n.T("Remove the pairing record from this Mac", "从本机移除配对记录"), "", false,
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
	a.publishUI()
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
	a.publishUI()
}

func (a *App) cancelRemoveRemoteHost() {
	a.settingsForm.hosts.removeHostID = ""
	a.publishUI()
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
	a.publishUI()
}

// syncRemoteHostNow asks one host for an immediate session. The manager
// reports an unknown or stopped host, and the row keeps showing the result
// through RemoteHosts on later frames.
func (a *App) syncRemoteHostNow(hostID string) {
	if err := a.RemoteHostSyncNow(hostID); err != nil {
		a.notify(err.Error(), true)
	}
	a.publishUI()
}

// changeHostRole is the 移动端 switch's change handler. The switch is the
// local host role: turning it on starts the listener at once, while turning
// it off must be confirmed because bound chats queue until it is back on.
func (a *App) changeHostRole(on bool) {
	f := &a.settingsForm
	f.mobileErr = ""
	if !on {
		f.mobileOffConfirm = true
		a.publishUI()
		return
	}
	f.mobileOffConfirm = false
	if err := a.setMobileEnabled(true); err != nil {
		f.mobileErr = err.Error()
	}
	f.mobilePort = strconv.Itoa(a.mobile.Port)
	a.publishUI()
}

func (a *App) cancelHostRoleOff() {
	a.settingsForm.mobileOffConfirm = false
	a.publishUI()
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
	a.publishUI()
}

// addRemoteHostView is the small add dialog: one field for the pasted link.
// A pairing URI is text, not a path, so a text field is the right input.
func (a *App) addRemoteHostView() {
	f := &a.settingsForm.hosts
	addOpen := a.bindBool(&f.addOpen)
	addURI := a.bindString(&f.addURI)
	empty := ui.NewMemo(func() bool { return strings.TrimSpace(addURI.Get()) == "" })
	errShown := sel(a, func() bool { return f.addErr != "" })
	errText := sel(a, func() string { return f.addErr })
	closeDialog := func() {
		f.addOpen = false
		addOpen.Set(false)
		a.publishUI()
	}
	submit := func() {
		f.addURI = addURI.Peek()
		if strings.TrimSpace(f.addURI) == "" {
			f.addErr = "请粘贴 host 的配对链接"
			a.publishUI()
			return
		}
		a.submitAddRemoteHost()
		a.publishUI()
	}
	dialogPanelWidth(addOpen, "add remote host dialog", dialogWidthForm, 320,
		func(width, height float32) {
			dialogHeader(jui.IconServer, "添加远端 host", "", "close add remote host", closeDialog)
			ui.Text("在 host 上生成配对链接，粘贴到这里。").
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			in := ui.TextInput(addURI).Placeholder("jijm://pair?...")
			in.OnChange(func() {
				f.addURI = addURI.Peek()
				f.addErr = ""
				a.publishUI()
			})
			in.OnSubmit(submit)
			in.Label("remote host pairing uri").Style(s.FontSize(textSize(textInterface, 0)), s.BorderWidth(0.5), s.Width(s.Fill), s.Height(28))
			ui.Show(errShown, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.Width(18), s.NoShrink(true))
					ui.Text(errText).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(errText)
				})
			})
			dialogActions("esc 关闭", func() {
				actionButton(actionNeutral, i18n.T("Cancel", "取消"), "cancel add remote host",
					"", false, closeDialog)
				btn := actionButton(actionPrimary, "添加", "confirm add remote host",
					"添加配对记录", false, submit)
				btn.Disabled(empty)
			})
		})
}
