package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func toneColor(t *ui.Theme, tone Tone) ui.Color {
	switch tone {
	case ToneSuccess:
		return t.Success
	case ToneWarning:
		return t.Warning
	case ToneDanger:
		return t.Danger
	default:
		return t.TextMuted
	}
}

func toneGlyph(glyph Glyph, tone Tone) *ui.SVG {
	if glyph == GlyphAlert || tone == ToneDanger {
		return jui.IconAlert
	}
	return jui.IconDot
}

func connectionsSection(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(24).Children(func() {
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			groupHeading(c, m, "移动端")
			mobileSection(c, m, dispatch)
		})
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			groupHeading(c, m, "远端 host")
			remoteHostsSection(c, m, dispatch)
		})
	})
}

func mobileSection(c *ui.Context, m Model, dispatch func(Command)) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(24).Children(func() {
		ui.Column(c).FillWidth().Gap(16).Label("mobile settings").Children(func() {
			formRow(c, m, "mobile access row", "移动端", func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					enabled := m.Mobile.Enabled
					if ui.Switch(c, &enabled).Label("mobile access").
						Tooltip("允许手机通过局域网或 Tailscale 连接").Changed() {
						dispatch(SetMobileEnabled{Enabled: enabled})
					}
					color := toneColor(t, m.Mobile.StatusTone)
					glyph := toneGlyph(m.Mobile.StatusGlyph, m.Mobile.StatusTone)
					ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0)
						ui.Text(c, m.Mobile.Status).FontSize(m.textSize(TextInterface, 1)).TextColor(color).SingleLine().
							MinWidth(0).Grow(1).Label("mobile status " + m.Mobile.Status)
					})
					pairTip := "配对设备…"
					if !m.Mobile.Listening {
						pairTip = "移动端未监听：打开可查看设备，启用移动端后才能新建设备"
					}
					jui.IconButton(c, jui.IconKey, "pair devices", pairTip, false, func() {
						dispatch(OpenMobilePairing{})
					})
				})
				if m.Mobile.OffConfirm {
					title, button, consequence := "关闭本机 host？", "关闭 host", HostRoleOffWarning
					if m.Mobile.GUIMode {
						title, button, consequence = "关闭移动端连接？", "关闭连接", "已连接的手机会断开，本机会话继续由 host 执行。"
					}
					ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
						Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
						ui.Text(c, title).FontSize(m.textSize(TextInterface, 1)).Bold().FillWidth()
						ui.Text(c, consequence).FontSize(m.textSize(TextInterface, 0)).TextColor(t.TextMuted).FillWidth()
						destructiveFooter(c, m, "cancel disable host", button, "confirm disable host",
							title, "", false, func() {
								dispatch(CancelMobileOff{})
							}, func() {
								dispatch(ConfirmMobileOff{})
							})
					})
				}
			})
			formRow(c, m, "mobile port row", "端口", func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					port := m.Mobile.Port
					in := ui.TextInput(c, &port).Label("mobile port").
						FontSize(m.textSize(TextInterface, 1)).BorderWidth(0.5).
						MinWidth(0).Grow(1).Height(30)
					if m.Mobile.PortLocked {
						in.Disabled(true).Tooltip("先移除全部配对设备，再修改端口")
					}
					if in.Changed() {
						dispatch(SetMobilePort{Value: port})
					}
					switch {
					case in.Submitted():
						dispatch(ApplyMobilePort{})
					case m.Mobile.PortFocused && !in.Focused():
						dispatch(ApplyMobilePort{})
					}
					focused := in.Focused() && !m.Mobile.PortLocked
					if focused != m.Mobile.PortFocused {
						dispatch(SetMobilePortFocus{Focused: focused})
					}
					jui.IconButton(c, jui.IconCheck, "apply mobile port", "应用端口", m.Mobile.PortLocked, func() {
						dispatch(ApplyMobilePort{})
					})
				})
				if m.Mobile.PortLocked {
					formHelp(c, m, "已配对设备时端口锁定；移除全部设备后可修改")
				}
				if m.Mobile.Err != "" {
					ui.Text(c, m.Mobile.Err).FontSize(m.textSize(TextInterface, -1)).
						TextColor(t.Danger).FillWidth()
				}
			})
			if m.Mobile.GUIMode {
				formHelp(c, m, "手机用系统相机扫码。退出桌面后，本机 host 继续提供连接。")
			} else {
				if m.Mobile.ScreenCast {
					screenCastSection(c, m, dispatch)
				}
				formHelp(c, m, "手机用系统相机扫码；需同一局域网或 Tailscale；jijm 退出后断开")
			}
		})

		ui.Column(c).FillWidth().Gap(16).Label("relay settings").Children(func() {
			groupHeading(c, m, "Cloudflare 中转")
			formRow(c, m, "relay enabled row", "中转", func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					enabled := m.Mobile.Relay.Enabled
					if ui.Switch(c, &enabled).Label("relay enabled").
						Tooltip("Cloudflare 中转：手机离开局域网和 Tailscale 时仍可连接").Changed() {
						dispatch(SetRelayEnabled{Enabled: enabled})
					}
					color := toneColor(t, m.Mobile.Relay.StatusTone)
					glyph := toneGlyph(m.Mobile.Relay.StatusGlyph, m.Mobile.Relay.StatusTone)
					ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0)
						status := ui.Text(c, m.Mobile.Relay.Status).FontSize(m.textSize(TextInterface, 1)).TextColor(color).SingleLine().
							MinWidth(0).Grow(1).Label("relay status " + m.Mobile.Relay.Status)
						if m.Mobile.Relay.Error != "" {
							status.Tooltip(m.Mobile.Relay.Error)
						}
					})
				})
			})
			formRow(c, m, "relay url row", "中转地址", func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					url := m.Mobile.Relay.URL
					in := ui.TextInput(c, &url).Label("relay url").
						FontSize(m.textSize(TextInterface, 1)).
						Placeholder("https://<name>.workers.dev").BorderWidth(0.5).
						MinWidth(0).Grow(1).Height(30)
					if in.Changed() {
						dispatch(SetRelayURL{Value: url})
					}
					switch {
					case in.Submitted():
						dispatch(ApplyRelayURL{})
					case m.Mobile.Relay.Focused && !in.Focused():
						dispatch(ApplyRelayURL{})
					}
					if in.Focused() != m.Mobile.Relay.Focused {
						dispatch(SetRelayURLFocus{Focused: in.Focused()})
					}
					jui.IconButton(c, jui.IconCheck, "apply relay url", "应用中转地址", false, func() {
						dispatch(ApplyRelayURL{})
					})
				})
			})
			if m.Mobile.Relay.Room != "" {
				room := m.Mobile.Relay.Room
				formRow(c, m, "relay room row", "房间", func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInputBase(c, &room).Label("relay room").ReadOnly(true).
							FontSize(m.textSize(TextCode, 0)).Font("monospace").TextColor(t.TextMuted).
							BorderWidth(0.5).MinWidth(0).Grow(1).Height(30)
						jui.IconButton(c, jui.IconClipboard, "copy relay room", "复制房间号", false, func() {
							c.WriteClipboard(room)
							c.Toast("已复制房间号")
						})
						jui.IconButton(c, jui.IconRefresh, "regenerate relay room", "重新生成房间", false, func() {
							dispatch(RequestRelayReset{})
						})
					})
				})
				if m.Mobile.Relay.ResetOpen {
					ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
						Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
						ui.Text(c, "重新生成房间？").FontSize(m.textSize(TextInterface, 1)).Bold().FillWidth()
						destructiveFooter(c, m, "cancel regenerate room", "重新生成", "confirm regenerate relay room",
							"旧配对链接与已配对手机将无法再通过中转连接",
							"房间与主机密钥都会轮换；直连配对不受影响", false,
							func() { dispatch(CancelRelayReset{}) },
							func() { dispatch(ConfirmRelayReset{}) })
					})
				}
			}
			if m.Mobile.Relay.Err != "" {
				ui.Text(c, m.Mobile.Relay.Err).FontSize(m.textSize(TextInterface, -1)).
					TextColor(t.Danger).FillWidth()
			}
		})
	})
}

const HostRoleOffWarning = "关闭后，绑定本机的会话会显示 host 离线；它们仍可读写，消息会排队，重新开启后继续执行。v1 不提供迁移。"

func screenCastSection(c *ui.Context, m Model, dispatch func(Command)) {
	formRow(c, m, "screen cast permissions", "投屏", func() {
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, "录屏权限").Label("screen cast recording permission").Clicked() {
				dispatch(RequestScreenRecording{})
			}
			if ui.Button(c, "操控权限").Label("screen cast control permission").Clicked() {
				dispatch(RequestScreenControl{})
			}
		})
		formHelp(c, m, "只允许通过局域网或 Tailscale 直连投屏")
	})
}

func remoteHostsSection(c *ui.Context, m Model, dispatch func(Command)) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(8).Label("remote hosts settings").Children(func() {
		if len(m.Hosts.List) == 0 {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "还没有添加远端 host").FontSize(m.textSize(TextInterface, 0)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Grow(1)
				addRemoteHostButton(c, m, dispatch)
			})
			return
		}
		for _, host := range m.Hosts.List {
			remoteHostRow(c, m, host, dispatch)
		}
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			addRemoteHostButton(c, m, dispatch)
		})
	})
}

func addRemoteHostButton(c *ui.Context, m Model, dispatch func(Command)) {
	actionButton(c, m, actionNeutral, "添加 host…", "add remote host",
		"粘贴 host 生成的配对链接", false, func() {
			dispatch(OpenAddRemoteHost{})
		})
}

func remoteHostRow(c *ui.Context, m Model, host RemoteHost, dispatch func(Command)) {
	t := c.Theme()
	name := strings.TrimSpace(host.Name)
	if name == "" {
		name = host.ID
	}
	glyph, color, statusTip := jui.IconDot, t.TextMuted, "离线"
	switch host.Status {
	case HostConnected:
		color, statusTip = t.Success, "已连接"
	case HostFailed:
		glyph, color, statusTip = jui.IconAlert, t.Danger, "连接出错"
	}
	row := ui.Column(c).Key("remote host "+host.ID).Transition(m.Hosts.Transition).
		FillWidth().Gap(3).Padding(0, 0, 2, 0)
	if m.Hosts.RevealID == host.ID {
		row.ScrollIntoView()
		dispatch(HostRevealed{HostID: host.ID})
	}
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0).Tooltip(statusTip)
			ui.Text(c, name).FontSize(m.textSize(TextInterface, 1)).SingleLine().MinWidth(0).Grow(1).Tooltip(host.ID)
			if host.Version != "" {
				version := ui.Text(c, host.Version).FontSize(m.textSize(TextInterface, 0)).
					TextColor(t.TextMuted).SingleLine().Shrink(0)
				if host.VersionTip != "" {
					version.Tooltip(host.VersionTip)
				}
			}
			ui.Text(c, host.Kind).FontSize(m.textSize(TextInterface, 0)).
				TextColor(t.TextMuted).SingleLine().Shrink(0)
			jui.IconButton(c, jui.IconRefresh, "sync remote host "+host.ID, "立即同步", false, func() {
				dispatch(SyncRemoteHost{HostID: host.ID})
			})
			if !host.Local {
				jui.IconButton(c, jui.IconTrash, "remove remote host "+host.ID, "移除配对", false, func() {
					dispatch(RequestRemoveRemoteHost{HostID: host.ID})
				})
			}
		})
		line, lineColor, tip := host.SyncLine, t.TextMuted, ""
		if host.ErrorLine != "" {
			line, lineColor, tip = host.ErrorLine, t.Danger, host.ErrorTip
		}
		second := ui.Text(c, line).FontSize(m.textSize(TextInterface, 0)).TextColor(lineColor).SingleLine().
			MinWidth(0).Grow(1).Padding(20, 0, 0, 0)
		if tip != "" {
			second.Tooltip(tip)
		}
		if m.Hosts.RemoveID != host.ID {
			return
		}
		ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
			ui.Text(c, "移除这台 host？").FontSize(m.textSize(TextInterface, 1)).Bold().FillWidth()
			ui.Text(c, "只删除本机的配对记录，host 上的文档和会话不受影响。").
				FontSize(m.textSize(TextInterface, 0)).TextColor(t.TextMuted).FillWidth()
			destructiveFooter(c, m, "cancel remove remote host", "移除", "confirm remove remote host",
				"从本机移除配对记录", "", false, func() {
					dispatch(CancelRemoveRemoteHost{})
				}, func() {
					dispatch(ConfirmRemoveRemoteHost{})
				})
		})
	})
}
