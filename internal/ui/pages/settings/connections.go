package settings

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func toneColor(tone Tone) s.Color {
	switch tone {
	case ToneSuccess:
		return s.Palette.Success
	case ToneWarning:
		return s.Palette.Warning
	case ToneDanger:
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func toneGlyph(glyph Glyph, tone Tone) *ui.SVG {
	if glyph == GlyphAlert || tone == ToneDanger {
		return jui.IconAlert
	}
	return jui.IconDot
}

func connectionsSection(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space24)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
			groupHeading(m, i18n.T("Mobile", "移动端"))
			mobileSection(m, dispatch)
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
			groupHeading(m, i18n.T("Remote hosts", "远端 host"))
			remoteHostsSection(m, dispatch)
		})
	})
}

func mobileSection(m Model, dispatch func(Command)) {
	c := ui.Current()
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space32)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Label("mobile settings").Children(func() {
			formRow(m, "mobile access row", i18n.T("Mobile", "移动端"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
					enabled := ui.NewSignal(m.Mobile.Enabled)
					ui.Switch(enabled, "").Label("mobile access").
						Tooltip(i18n.T("LAN / Tailscale", "局域网 / Tailscale")).
						OnChange(func() { dispatch(SetMobileEnabled{Enabled: enabled.Peek()}) })
					color := toneColor(m.Mobile.StatusTone)
					glyph := toneGlyph(m.Mobile.StatusGlyph, m.Mobile.StatusTone)
					ui.Row().Style(s.Gap(jui.Space8), s.MinWidth(0), s.Grow(1), s.Align(s.Center)).Children(func() {
						ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color), s.NoShrink(true))
						ui.Text(m.Mobile.Status).Style(s.FontSize(14), s.TextColor(color), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Label("mobile status " + m.Mobile.Status)
					})
					pairTip := i18n.T("Pair…", "配对…")
					if !m.Mobile.Listening {
						pairTip = i18n.T("Enable first", "先启用移动端")
					}
					jui.IconButton(jui.IconKey, "pair devices", pairTip, false, func() {
						dispatch(OpenMobilePairing{})
					})
				})
				if m.Mobile.OffConfirm {
					title, button, consequence := i18n.T("Turn off host?", "关闭主机？"), i18n.T("Disable", "停用"), HostRoleOffWarning()
					if m.Mobile.GUIMode {
						title, button, consequence = i18n.T("Turn off mobile?", "关闭移动端？"), i18n.T("Disable", "停用"), i18n.T("Phones drop; host runs.", "手机断开，主机继续。")
					}
					ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Padding(jui.Space16, 0, jui.Space8, 0)).Children(func() {
						ui.Text(title).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary()), s.Width(s.Fill))
						ui.Text(consequence).Style(s.FontSize(14), s.TextColor(pageTextSecondary()), s.Width(s.Fill))
						destructiveFooter(m, "cancel disable host", button, "confirm disable host",
							title, "", false, func() {
								dispatch(CancelMobileOff{})
							}, func() {
								dispatch(ConfirmMobileOff{})
							})
					})
				}
			})
			formRow(m, "mobile port row", i18n.T("Port", "端口"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					port := ui.NewSignal(m.Mobile.Port)
					in := ui.TextInput(port).
						OnChange(func() { dispatch(SetMobilePort{Value: port.Peek()}) }).
						OnSubmit(func() { dispatch(ApplyMobilePort{}) }).
						Label("mobile port").
						OnFocus(func(focused bool) {
							if !focused && m.Mobile.PortFocused {
								dispatch(ApplyMobilePort{})
							}
							effective := focused && !m.Mobile.PortLocked
							if effective != m.Mobile.PortFocused {
								dispatch(SetMobilePortFocus{Focused: effective})
							}
						})
					if m.Mobile.PortLocked {
						in.Disabled(true).Tooltip(i18n.T("Unpair devices first", "先移除设备"))
					}
					in.Style(s.FontSize(14), s.BorderWidth(0), s.Background(pageSurface()), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36))
					revealActions(func() {
						jui.IconButton(jui.IconCheck, "apply mobile port", i18n.T("Apply", "应用"), m.Mobile.PortLocked, func() {
							dispatch(ApplyMobilePort{})
						})
					})
				})
				if m.Mobile.Err != "" {
					ui.Text(m.Mobile.Err).Style(s.FontSize(14), s.TextColor(s.Palette.
						Danger), s.Width(s.Fill))
				}
			})
			if !m.Mobile.GUIMode && m.Mobile.ScreenCast {
				screenCastSection(m, dispatch)
			}
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Label("relay settings").Children(func() {
			groupHeading(m, i18n.T("Cloudflare Relay", "Cloudflare 中转"))
			formRow(m, "relay enabled row", i18n.T("Relay", "中转"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
					enabled := ui.NewSignal(m.Mobile.Relay.Enabled)
					ui.Switch(enabled, "").Label("relay enabled").
						Tooltip(i18n.T("Off-LAN relay", "外网中转")).
						OnChange(func() { dispatch(SetRelayEnabled{Enabled: enabled.Peek()}) })
					color := toneColor(m.Mobile.Relay.StatusTone)
					glyph := toneGlyph(m.Mobile.Relay.StatusGlyph, m.Mobile.Relay.StatusTone)
					ui.Row().Style(s.Gap(jui.Space8), s.MinWidth(0), s.Grow(1), s.Align(s.Center)).Children(func() {
						ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color), s.NoShrink(true))
						status := ui.Text(m.Mobile.Relay.Status).Style(s.FontSize(14), s.TextColor(color), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Label("relay status " + m.Mobile.Relay.Status)
						if m.Mobile.Relay.Error != "" {
							status.Tooltip(m.Mobile.Relay.Error)
						}
					})
				})
			})
			formRow(m, "relay url row", i18n.T("Relay URL", "中转地址"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					url := ui.NewSignal(m.Mobile.Relay.URL)
					ui.TextInput(url).
						Placeholder("https://<name>.workers.dev").
						OnChange(func() { dispatch(SetRelayURL{Value: url.Peek()}) }).
						OnSubmit(func() { dispatch(ApplyRelayURL{}) }).
						Label("relay url").
						OnFocus(func(focused bool) {
							if !focused && m.Mobile.Relay.Focused {
								dispatch(ApplyRelayURL{})
							}
							if focused != m.Mobile.Relay.Focused {
								dispatch(SetRelayURLFocus{Focused: focused})
							}
						}).
						Style(s.FontSize(14), s.BorderWidth(0), s.Background(pageSurface()), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36))
					revealActions(func() {
						jui.IconButton(jui.IconCheck, "apply relay url", i18n.T("Apply", "应用"), false, func() {
							dispatch(ApplyRelayURL{})
						})
					})
				})
			})
			if m.Mobile.Relay.Room != "" {
				room := m.Mobile.Relay.Room
				roomSig := ui.NewSignal(room)
				formRow(m, "relay room row", i18n.T("Room", "房间"), func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
						ui.TextInputBase(roomSig).Label("relay room").ReadOnly(true).
							Style(s.FontSize(14), s.Font("monospace"), s.TextColor(pageTextSecondary()), s.BorderWidth(0), s.Background(pageSurface()), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36))
						revealActions(func() {
							jui.IconButton(jui.IconClipboard, "copy relay room", i18n.T("Copy room ID", "复制房间号"), false, func() {
								c.WriteClipboard(room)
								c.Toast(i18n.T("Room ID copied", "已复制房间号"))
							})
							jui.IconButton(jui.IconRefresh, "regenerate relay room", i18n.T("Reset room", "重置房间"), false, func() {
								dispatch(RequestRelayReset{})
							})
						})
					})
				})
				if m.Mobile.Relay.ResetOpen {
					ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Padding(jui.Space16, 0, jui.Space8, 0)).Children(func() {
						ui.Text(i18n.T("Reset room?", "重置房间？")).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary()), s.Width(s.Fill))
						destructiveFooter(m, "cancel regenerate room", i18n.T("Reset", "重置"), "confirm regenerate relay room",
							i18n.T("Old relay links break", "旧中转链接失效"),
							i18n.T("Keys rotate; LAN stays.", "密钥轮换，直连不变。"), false,
							func() { dispatch(CancelRelayReset{}) },
							func() { dispatch(ConfirmRelayReset{}) })
					})
				}
			}
			if m.Mobile.Relay.Err != "" {
				ui.Text(m.Mobile.Relay.Err).Style(s.FontSize(14), s.TextColor(s.Palette.
					Danger), s.Width(s.Fill))
			}
		})
	})
}

func HostRoleOffWarning() string {
	return i18n.T("Chats queue offline.", "会话离线排队。")
}

func screenCastSection(m Model, dispatch func(Command)) {
	formRow(m, "screen cast permissions", i18n.T("Screen Cast", "投屏"), func() {
		ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
			jui.Button(jui.ButtonSecondary, i18n.T("Screen Recording", "录屏"), "screen cast recording permission", "", false, func() {
				dispatch(RequestScreenRecording{})
			})
			jui.Button(jui.ButtonSecondary, i18n.T("Accessibility", "辅助功能"), "screen cast control permission", "", false, func() {
				dispatch(RequestScreenControl{})
			})
		})
	})
}

func remoteHostsSection(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Label("remote hosts settings").Children(func() {
		if len(m.Hosts.List) == 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("No hosts", "暂无主机")).Style(s.FontSize(m.textSize(TextInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
				addRemoteHostButton(m, dispatch)
			})
			return
		}
		for _, host := range m.Hosts.List {
			remoteHostRow(m, host, dispatch)
		}
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
			addRemoteHostButton(m, dispatch)
		})
	})
}

func addRemoteHostButton(m Model, dispatch func(Command)) {
	jui.Button(jui.ButtonSecondary, i18n.T("Add…", "添加…"), "add remote host",
		i18n.T("Paste pairing link", "粘贴链接"), false, func() {
			dispatch(OpenAddRemoteHost{})
		})
}

func remoteHostRow(m Model, host RemoteHost, dispatch func(Command)) {
	name := strings.TrimSpace(host.Name)
	if name == "" {
		name = host.ID
	}
	glyph, color, statusTip := jui.IconDot, s.Palette.TextMuted, i18n.T("Offline", "离线")
	switch host.Status {
	case HostConnected:
		color, statusTip = s.Palette.Success, i18n.T("Connected", "已连接")
	case HostFailed:
		glyph, color, statusTip = jui.IconAlert, s.Palette.Danger, i18n.T("Error", "出错")
	}
	row := ui.Column().Key("remote host "+host.ID).Style(m.Hosts.Transition,
		s.Width(s.Fill), s.Gap(jui.Space4), s.Padding(jui.Space8, 0))
	if m.Hosts.RevealID == host.ID {
		row.ScrollIntoView(ui.ScrollIntoViewOptions{})
		dispatch(HostRevealed{HostID: host.ID})
	}
	row.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Group().Children(func() {
			ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color), s.NoShrink(true)).Tooltip(statusTip)
			ui.Text(name).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(pageTextPrimary()), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(host.ID)
			if host.Version != "" {
				version := ui.Text(host.Version).Style(s.FontSize(14), s.TextColor(pageTextSecondary()), s.SingleLine(true), s.NoShrink(true))
				if host.VersionTip != "" {
					version.Tooltip(host.VersionTip)
				}
			}
			ui.Text(host.Kind).Style(s.FontSize(14), s.TextColor(pageTextSecondary()), s.SingleLine(true), s.NoShrink(true))
			ui.Row().Style(s.Gap(jui.Space4), s.NoShrink(true),
				s.Opacity(0.55),
				s.GroupHover(s.Opacity(1)),
				s.GroupFocusWithin(s.Opacity(1)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true})).
				Children(func() {
					jui.IconButton(jui.IconRefresh, "sync remote host "+host.ID, i18n.T("Sync", "同步"), false, func() {
						dispatch(SyncRemoteHost{HostID: host.ID})
					})
					if !host.Local {
						jui.IconButton(jui.IconTrash, "remove remote host "+host.ID, i18n.T("Remove", "移除"), false, func() {
							dispatch(RequestRemoveRemoteHost{HostID: host.ID})
						})
					}
				})
		})
		line, tip := host.SyncLine, ""
		lineColor := s.TextColor(pageTextSecondary())
		if host.ErrorLine != "" {
			line, lineColor, tip = host.ErrorLine, s.TextColor(s.Palette.Danger), host.ErrorTip
		}
		second := ui.Text(line).Style(s.FontSize(14), lineColor, s.SingleLine(true), s.MinWidth(0), s.Grow(1), s.Padding(jui.Space24, 0, 0, 0))
		if tip != "" {
			second.Tooltip(tip)
		}
		if m.Hosts.RemoveID != host.ID {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Padding(jui.Space16, 0, jui.Space8, 0)).Children(func() {
			ui.Text(i18n.T("Remove host?", "移除主机？")).Style(s.FontSize(16), s.FontWeight(600), s.TextColor(pageTextPrimary()), s.Width(s.Fill))
			ui.Text(i18n.T("Unpairs Mac only.", "仅删本机配对。")).
				Style(s.FontSize(14), s.TextColor(pageTextSecondary()), s.Width(s.Fill))
			destructiveFooter(m, "cancel remove remote host", i18n.T("Remove", "移除"), "confirm remove remote host",
				i18n.T("Unpair Mac", "移除配对"), "", false, func() {
					dispatch(CancelRemoveRemoteHost{})
				}, func() {
					dispatch(ConfirmRemoveRemoteHost{})
				})
		})
	})
}
