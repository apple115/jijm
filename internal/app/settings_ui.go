package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type filePickerList struct {
	rows []filePickerEntry
}

func (l *filePickerList) Key(i int) any {
	if i < 0 || i >= len(l.rows) {
		return nil
	}
	return l.rows[i].path
}

type filePickerViewState struct {
	list          filePickerList
	listSelection *ui.Signal[string]
}

func (s *filePickerViewState) initList(selected *int) {
	if s.listSelection == nil {
		s.listSelection = ui.NewSignal("")
		return
	}
	s.listSelection.Set("")
}

func (s *filePickerViewState) selection() *ui.Signal[string] {
	if s.listSelection == nil {
		s.listSelection = ui.NewSignal("")
	}
	return s.listSelection
}

func (a *App) applyTheme() {
	c := a.uiCtx
	if c == nil {
		c = ui.Current()
	}
	setTextSizePreferences(a.cfg.Sizes)
	light, dark := *jui.LightAppearance, *jui.DarkAppearance
	for _, theme := range []*ui.Theme{&light, &dark} {
		theme.Font = a.fontFamily(fontInterface)

		theme.FontSize = textSize(textBody, 0)
	}
	switch a.cfg.Theme {
	case "light":
		c.SetTheme(&light)
	case "dark":
		c.SetTheme(&dark)
	default:
		c.SetThemes(&light, &dark)
	}
	a.applyTerminalFontSizes()
}

func (a *App) settingsView() {
	f := &a.settingsForm
	a.syncSettingsPickerMirror()

	tick := a.uiRevStore()
	wasOpen := false
	ui.Watch(func() bool {
		tick.Get()
		return a.settingsOpen
	}, func(open, prev bool) {
		if wasOpen && !open {
			f.hosts.addOpen = false
			if !a.commitMobilePortDraft() || !a.commitMobileRelayURLDraft() {
				err := f.mobileErr
				if err == "" {
					err = f.mobileRelayErr
				}
				a.notify(err, true)
			}
		}
		wasOpen = open
	})
	ui.Watch(func() bool { tick.Get(); return a.pathPicker.open }, func(open, prev bool) {
		if open != prev {
			a.syncSettingsPickerMirror()
			a.publishUI()
		}
	})
	a.addRemoteHostView()
	a.filePickerView()

	a.pathPickerInSettings()
}

func (a *App) settingsMobile() {
	c := ui.Current()
	f := &a.settingsForm
	tick := a.uiRevStore()
	offConfirm := sel(a, func() bool { return f.mobileOffConfirm })
	relayResetOpen := sel(a, func() bool { return f.relayResetOpen })
	relayErr := sel(a, func() string { return f.mobileRelayErr })

	mobileOn := ui.NewSignal(a.mobile.Enabled)
	ui.Watch(sel(a, func() int {
		if f.mobileOffConfirm {
			return 1
		}
		if a.mobile.Enabled {
			return 2
		}
		return 0
	}).Get, func(state, prev int) {
		if state != 1 {
			mobileOn.Set(a.mobile.Enabled)
		}
	})
	relayOn := ui.NewSignal(a.mobile.Relay.Enabled)
	ui.Watch(sel(a, func() bool { return a.mobile.Relay.Enabled }).Get, func(on, prev bool) {
		relayOn.Set(on)
	})
	portSig := a.bindString(&f.mobilePort)
	relayURLSig := a.bindString(&f.mobileRelayURL)
	roomSig := a.bindString(&a.mobile.Relay.Room)

	ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Label("mobile settings").Children(func() {
			a.settingsFormRow("mobile access row", i18n.T("Mobile", "移动端"), func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
					ui.Row().Style(style.Gap(jui.Space8), style.MinWidth(0), style.Grow(1), style.Align(style.Center)).Children(func() {
						ui.Icon(func() *ui.SVG {
							tick.Get()
							_, _, glyph := a.mobileStatusText(c.Theme())
							return glyph
						}).Style(style.FontSize(12), style.TextColor(func() style.Color {
							tick.Get()
							_, color, _ := a.mobileStatusText(c.Theme())
							return color
						}), style.NoShrink(true))
						ui.Text(func() string {
							tick.Get()
							label, _, _ := a.mobileStatusText(c.Theme())
							return label
						}).Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(func() style.Color {
							tick.Get()
							_, color, _ := a.mobileStatusText(c.Theme())
							return color
						}), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).Label(func() string {
							tick.Get()
							label, _, _ := a.mobileStatusText(c.Theme())
							return "mobile status " + label
						})
					})
					settingsIconButton(iconKey, "pair devices", i18n.T("Pair…", "配对…"), false, a.openMobilePairing).
						Tooltip(func() string {
							tick.Get()
							if !a.mobileListening() {
								return i18n.T("Enable first", "先启用移动端")
							}
							return i18n.T("Pair…", "配对…")
						})
					ui.Switch(mobileOn, "").Label("mobile access").
						Tooltip(i18n.T("LAN / Tailscale", "局域网 / Tailscale")).OnChange(func() {
						a.changeHostRole(mobileOn.Peek())
					})
				})
				ui.Show(offConfirm, func() {
					title, button, consequence := i18n.T("Turn off mobile?", "关闭移动端？"), i18n.T("Disable", "停用"), i18n.T("Phones drop.", "手机断开。")
					ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Padding(jui.Space16, 0, jui.Space8, 0)).Children(func() {
						ui.Text(title).Style(style.FontSize(textSize(textInterface, 0.5)), style.FontWeight(600), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.Width(style.Fill))
						ui.Text(consequence).Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }), style.Width(style.Fill))
						destructiveFooter("cancel disable host", button, "confirm disable host",
							title, "", false, a.cancelHostRoleOff, a.confirmHostRoleOff)
					})
				})
			})
			a.settingsFormRow("mobile port row", i18n.T("Port", "端口"), func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
					in := ui.TextInput(portSig)
					in.OnSubmit(func() {
						f.mobilePort = portSig.Peek()
						a.applyMobilePort()
						a.publishUI()
					})
					in.OnFocus(func(on bool) {
						if !on && f.mobilePortFocused {
							f.mobilePort = portSig.Peek()
							a.commitMobilePortDraft()
						}
						f.mobilePortFocused = on && len(a.mobile.Devices) == 0
						a.publishUI()
					})
					in.Label("mobile port").Style(style.FontSize(textSize(textInterface, -0.5)), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space12), style.MinWidth(0), style.Grow(1), style.Height(28))
					in.Disabled(func() bool {
						tick.Get()
						return len(a.mobile.Devices) > 0
					})
					in.Tooltip(func() string {
						tick.Get()
						if len(a.mobile.Devices) > 0 {
							return i18n.T("Unpair devices first", "先移除设备")
						}
						return i18n.T("Listen port", "监听端口")
					})
					settingsRevealActions(func() {
						settingsIconButton(iconCheck, "apply mobile port", i18n.T("Apply", "应用"), false, func() {
							if len(a.mobile.Devices) > 0 {
								return
							}
							f.mobilePort = portSig.Peek()
							a.applyMobilePort()
							a.publishUI()
						})
					})
				})
				ui.Show(func() bool { tick.Get(); return f.mobileErr != "" }, func() {
					ui.Text(func() string { tick.Get(); return f.mobileErr }).Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(style.Palette.
						Danger), style.Width(style.Fill))
				})
			})
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Label("relay settings").Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Padding(jui.Space12, jui.Space16, jui.Space4, jui.Space16)).Children(func() {
				settingsGroupHeading(i18n.T("Cloudflare Relay", "Cloudflare 中转"))
			})
			a.settingsFormRow("relay enabled row", i18n.T("Relay", "中转"), func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
					ui.Row().Style(style.Gap(jui.Space8), style.MinWidth(0), style.Grow(1), style.Align(style.Center)).Children(func() {
						ui.Icon(func() *ui.SVG {
							tick.Get()
							_, _, glyph := a.mobileRelayStatusText(c.Theme())
							return glyph
						}).Style(style.FontSize(12), style.TextColor(func() style.Color {
							tick.Get()
							_, color, _ := a.mobileRelayStatusText(c.Theme())
							return color
						}), style.NoShrink(true))
						status := ui.Text(func() string {
							tick.Get()
							label, _, _ := a.mobileRelayStatusText(c.Theme())
							return label
						}).Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(func() style.Color {
							tick.Get()
							_, color, _ := a.mobileRelayStatusText(c.Theme())
							return color
						}), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).Label(func() string {
							tick.Get()
							label, _, _ := a.mobileRelayStatusText(c.Theme())
							return "relay status " + label
						})
						status.Tooltip(func() string {
							tick.Get()
							return a.mobileRelayError()
						})
					})
					ui.Switch(relayOn, "").Label("relay enabled").
						Tooltip(i18n.T("Off-LAN relay", "外网中转")).OnChange(func() {
						f.mobileRelayErr = ""
						if err := a.setMobileRelayEnabled(relayOn.Peek()); err != nil {
							f.mobileRelayErr = err.Error()
						}
						f.mobileRelayURL = a.mobile.Relay.URL
						a.publishUI()
					})
				})
			})
			a.settingsFormRow("relay url row", i18n.T("Relay URL", "中转地址"), func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
					in := ui.TextInput(relayURLSig).Placeholder("https://<name>.workers.dev")
					in.OnChange(func() {
						f.mobileRelayURL = relayURLSig.Peek()
						f.mobileRelayErr = ""
						a.publishUI()
					})
					in.OnSubmit(func() {
						f.mobileRelayURL = relayURLSig.Peek()
						a.applyMobileRelayURL()
						a.publishUI()
					})
					in.OnFocus(func(on bool) {
						if !on && f.mobileRelayFocused {
							f.mobileRelayURL = relayURLSig.Peek()
							a.commitMobileRelayURLDraft()
						}
						f.mobileRelayFocused = on
						a.publishUI()
					})
					in.Label("relay url").Style(style.FontSize(textSize(textInterface, -0.5)), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space12), style.MinWidth(0), style.Grow(1), style.Height(28))
					settingsRevealActions(func() {
						settingsIconButton(iconCheck, "apply relay url", i18n.T("Apply", "应用"), false, func() {
							f.mobileRelayURL = relayURLSig.Peek()
							a.applyMobileRelayURL()
							a.publishUI()
						})
					})
				})
			})
			ui.Show(func() bool { tick.Get(); return a.mobile.Relay.Room != "" }, func() {
				a.settingsFormRow("relay room row", i18n.T("Room", "房间"), func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
						ui.TextInputBase(roomSig).ReadOnly(true).Label("relay room").
							Style(style.FontSize(textSize(textInterface, -0.5)), style.Font("monospace"), style.TextColor(func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space12), style.MinWidth(0), style.Grow(1), style.Height(28))
						settingsRevealActions(func() {
							settingsIconButton(iconClipboard, "copy relay room", i18n.T("Copy room ID", "复制房间号"), false, func() {
								room := a.mobile.Relay.Room
								c.WriteClipboard(room)
								c.Toast(i18n.T("Room ID copied", "已复制房间号"))
							})
							settingsIconButton(iconRefresh, "regenerate relay room", i18n.T("Reset room", "重置房间"), false, func() {
								f.relayResetOpen = true
								a.publishUI()
							})
						})
					})
				})
				ui.Show(relayResetOpen, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Padding(jui.Space16, 0, jui.Space8, 0)).Children(func() {
						ui.Text(i18n.T("Reset room?", "重置房间？")).Style(style.FontSize(textSize(textInterface, 0.5)), style.FontWeight(600), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.Width(style.Fill))
						destructiveFooter("cancel regenerate room", i18n.T("Reset", "重置"), "confirm regenerate relay room",
							i18n.T("Old relay links break", "旧中转链接失效"),
							i18n.T("Keys rotate.", "密钥轮换。"), false,
							func() {
								f.relayResetOpen = false
								a.publishUI()
							},
							func() {
								f.relayResetOpen = false
								if err := a.regenerateMobileRelayRoom(); err != nil {
									f.mobileRelayErr = err.Error()
								}
								a.publishUI()
							})
					})
				})
			})
			ui.Show(func() bool { return relayErr.Get() != "" }, func() {
				ui.Text(relayErr).Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(style.Palette.
					Danger), style.Width(style.Fill))
			})
		})
	})
}

func (a *App) mobileRelayStatusText(t *ui.Theme) (string, style.Color, *ui.SVG) {
	if !a.mobile.Relay.Enabled {
		return i18n.T("Disabled", "已停用"), t.TextMuted, iconDot
	}
	state := a.localMobile.state
	if state.RelayConnected {
		return i18n.T("Connected", "已连接"), t.Success, iconDot
	}
	if state.RelayError != "" {
		return i18n.T("Failed", "失败"), t.Danger, iconAlert
	}
	if state.Listening {
		return i18n.T("Connecting", "连接中"), t.Warning, iconDot
	}
	return i18n.T("Disabled", "已停用"), t.TextMuted, iconDot
}

func (a *App) mobileStatusText(t *ui.Theme) (string, style.Color, *ui.SVG) {
	link := a.remoteChatLinkForHost(a.localExecutionHostID())
	if link == nil || link.State() != remoteChatOnline {
		return i18n.T("Host offline", "主机离线"), t.Warning, iconAlert
	}
	if a.localMobile.state.Port == 0 {
		return i18n.T("Loading…", "加载中…"), t.TextMuted, iconDot
	}
	if !a.mobileListening() {
		if a.mobile.Enabled {
			return i18n.T("Not listening", "未监听"), t.Warning, iconAlert
		}
		return i18n.T("Disabled", "已停用"), t.TextMuted, iconDot
	}
	if n := a.mobileConnectedCount(); n > 0 {
		return i18n.Tf("%d connected", "已连接 %d 台", n), t.Success, iconDot
	}
	host := "127.0.0.1"
	if len(a.mobile.Hosts) > 1 {
		host = a.mobile.Hosts[0]
	}
	return fmt.Sprintf("%s · %s:%d", i18n.T("Listening", "监听中"), host, a.mobile.Port), t.Success, iconDot
}

func (a *App) mobilePairingView() {
	c := ui.Current()
	p := &a.mobilePairing
	tick := a.uiRevStore()
	uriSig := a.bindString(&p.uri)
	deviceName := a.bindString(&p.deviceName)
	qrShown := func() bool { tick.Get(); return p.qr != nil }
	errShown := func() bool { tick.Get(); return p.err != "" }
	resetShown := func() bool { tick.Get(); return p.resetOpen && len(a.mobile.Devices) > 0 }
	devicesKey := func() string {
		tick.Get()
		var b strings.Builder
		for _, device := range a.mobile.Devices {
			b.WriteString(device.ID)
			b.WriteByte(0)
			b.WriteString(device.Name)
			b.WriteByte(0)
			fmt.Fprintf(&b, "%d", device.LastSeen)
			b.WriteByte(0)
		}
		return b.String()
	}
	managementDialog(a.bindBool(&p.open), "mobile pairing dialog", func(panelWidth, panelHeight float32, panel ui.Element) {
		dialogHeader(iconPhone, i18n.T("Pair devices", "配对设备"), "", "close pairing", func() {
			p.open = false
			a.publishUI()
		})
		ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(max(float32(120), panelHeight-104)), style.MinHeight(0)).Label("pairing content").Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space16)).Children(func() {

				ui.Column().Style(
					style.Width(style.Fill), style.Padding(jui.Space12), style.Radius(jui.RadiusMD), style.Gap(jui.Space12),
					style.Background(func() style.Color { return jui.GroupSurface(c.Theme()) }),
				).Children(func() {
					size := min(float32(220), max(float32(160), panelWidth-114))
					ui.Show(qrShown, func() {
						ui.Row().Style(style.Width(style.Fill)).Children(func() {
							ui.Spacer()
							ui.Image(func() ui.ImageSource {
								tick.Get()
								return p.qr
							}).Fit(ui.Contain).Style(style.Width(size), style.Height(size), style.Radius(jui.RadiusXS)).
								Label("pairing QR code")
							ui.Spacer()
						})
					}, func() {
						ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
							ui.Icon(iconPhone).Style(style.FontSize(36), style.TextColor(style.Palette.TextMuted))
							ui.Text(i18n.T("Add device", "添加设备")).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted))
						})
					})

					ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
						ui.TextInputBase(uriSig).
							Placeholder(i18n.T("Enable Mobile first", "先启用移动端")).ReadOnly(true).Label("pairing link").
							Style(style.FontSize(textSize(textCode, -1)), style.Font("monospace"), style.TextColor(style.Palette.TextMuted), style.MinWidth(0), style.Grow(1), style.Height(26))
						iconButton(iconClipboard, "copy pairing link", i18n.T("Copy link", "复制链接"), false, func() {
							if strings.TrimSpace(p.uri) == "" {
								return
							}
							c.WriteClipboard(p.uri)
							c.Toast(i18n.T("Copied", "已复制"))
						})
					})
				})

				ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space12)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
						ui.Icon(iconPhone).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.Width(18), style.NoShrink(true))
						in := ui.TextInput(deviceName).Placeholder(i18n.T("Device name", "设备名称"))
						in.OnChange(func() {
							p.deviceName = deviceName.Peek()
						})
						in.OnSubmit(func() {
							p.deviceName = deviceName.Peek()
							_ = a.newMobileDevice()
							a.publishUI()
						})
						in.Label("device name").Style(style.FontSize(textSize(textInterface, 0)), style.BorderWidth(0.5), style.MinWidth(0), style.Grow(1), style.Height(26))
						actionButton(actionPrimary, i18n.T("New device", "新建设备"), "new device",
							i18n.T("Create QR", "生成二维码"), false, func() {
								if !a.mobileListening() {
									return
								}
								p.deviceName = deviceName.Peek()
								_ = a.newMobileDevice()
								a.publishUI()
							}).Disabled(func() bool {
							tick.Get()
							return !a.mobileListening()
						})
					})

					ui.Show(errShown, func() {
						ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
							ui.Icon(iconAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger), style.Width(18), style.NoShrink(true))
							ui.Text(func() string { tick.Get(); return p.err }).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).Tooltip(func() string { tick.Get(); return p.err })
						})
					})

					ui.DynamicOn(devicesKey, func(key string) {
						if len(a.mobile.Devices) == 0 {
							return
						}
						dialogRule()
						ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Children(func() {
							for i, device := range a.mobile.Devices {
								if i > 0 {
									mobileHairline(26)
								}
								d := device
								ui.Row().Key("mobile device "+d.ID).Style(style.Width(style.Fill), style.Padding(jui.Space8, 0), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
									ui.Icon(iconPhone).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.Width(18), style.NoShrink(true))
									ui.Text(d.Name).Style(style.FontSize(textSize(textInterface, 0)), style.SingleLine(true), style.MinWidth(0), style.Grow(1))
									ui.Text(mobileLastSeenLabel(d.LastSeen)).Style(style.Font("monospace"), style.FontFeatures("tnum"), style.FontSize(textSize(textCode, -1)), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
									iconButton(iconTrash, "remove device "+d.Name,
										i18n.T("Remove ", "移除 ")+d.Name, false, func() {
											_ = a.removeMobileDevice(d.ID)
											a.publishUI()
										})
								})
							}
						})
					})

					ui.Text(i18n.T("Scan · LAN / Tailscale", "扫码 · 局域网/Tailscale")).
						Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(style.Palette.TextMuted), style.Width(style.Fill)).Tooltip(i18n.T("Contains secrets", "含密钥，勿外传"))
				})
			})
		})

		dialogRule()
		ui.Show(resetShown, func() {
			ui.Column().Style(
				style.Width(style.Fill), style.Gap(jui.Space8), style.Padding(jui.Space12, jui.Space12), style.Radius(jui.RadiusSM),
				style.Background(func() style.Color { return jui.GroupSurface(c.Theme()) }),
			).Children(func() {
				ui.Textf(i18n.T("Remove %d devices?", "移除 %d 台设备？"), len(a.mobile.Devices)).
					Style(style.FontSize(textSize(textInterface, 1)), style.FontWeight(style.Bold), style.Width(style.Fill))
				destructiveFooter("cancel reset pairing", i18n.T("Reset", "重置"), "confirm reset pairing",
					i18n.T("Drops all pairings", "断开全部配对"),
					i18n.T("Re-scan needed.", "需重扫。"), false,
					func() {
						p.resetOpen = false
						a.publishUI()
					}, func() {
						a.resetMobilePairing()
						a.publishUI()
					})
			})
		}, func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Spacer()
				b := ui.Button(i18n.T("Reset pairings", "重置配对")).Style(style.FontSize(textSize(textInterface, 0)), style.Padding(jui.Space4, jui.Space12), style.Radius(jui.RadiusSM)).
					Label("reset pairing").Tooltip(i18n.T("Drops all pairings", "断开全部配对"))
				b.Disabled(func() bool {
					tick.Get()
					return len(a.mobile.Devices) == 0
				})
				b.OnClick(func() {
					p.resetOpen = true
					a.publishUI()
				})
			})
		})
	})
}

func (a *App) settingsChoices() {
	f := &a.settingsForm
	themeOptions := settingsThemeLabels()
	langOptions := settingsLanguageLabels()
	ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Children(func() {
		a.settingsFormRow("language", i18n.T("Language", "语言"), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Spacer()
				label := settingsLanguageLabel(f.language)
				langSig := a.bindString(&label)
				langEl := ui.Select(langSig, langOptions).Label("language").
					Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space12), style.MinWidth(160), style.Height(28))
				langEl.OnChange(func() {
					f.language = settingsLanguageValue(langSig.Peek())
					a.applySettingsLanguage()
					a.publishUI()
				})
			})
		})
		a.settingsFormRow("theme", i18n.T("Theme", "主题"), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Spacer()
				label := settingsThemeLabel(f.theme)
				themeSig := a.bindString(&label)
				themeEl := ui.Select(themeSig, themeOptions).Label("theme").
					Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space12), style.MinWidth(160), style.Height(28))
				themeEl.OnChange(func() {
					f.theme = settingsThemeValue(themeSig.Peek())
					a.applySettingsTheme()
					a.publishUI()
				})
			})
		})
	})
}

type settingsChoiceOption struct {
	value string
	en    string
	zh    string
}

func (o settingsChoiceOption) label() string {
	if o.zh == "" {
		return o.en
	}
	return i18n.T(o.en, o.zh)
}

var settingsLanguageChoices = []settingsChoiceOption{
	{value: "system", en: "System", zh: "跟随系统"},
	{value: "zh-CN", en: "简体中文"},
	{value: "en", en: "English"},
}

var settingsThemeChoices = []settingsChoiceOption{
	{value: "system", en: "System", zh: "跟随系统"},
	{value: "light", en: "Light", zh: "浅色"},
	{value: "dark", en: "Dark", zh: "深色"},
}

func settingsChoiceLabels(opts []settingsChoiceOption) []string {
	labels := make([]string, len(opts))
	for i, o := range opts {
		labels[i] = o.label()
	}
	return labels
}

func settingsChoiceLabel(opts []settingsChoiceOption, value, fallback string) string {
	for _, o := range opts {
		if o.value == value {
			return o.label()
		}
	}
	return fallback
}

func settingsChoiceValue(opts []settingsChoiceOption, label, fallback string) string {
	for _, o := range opts {
		if label == o.label() || label == o.en || (o.zh != "" && label == o.zh) {
			return o.value
		}
	}
	return fallback
}

func settingsLanguageLabels() []string { return settingsChoiceLabels(settingsLanguageChoices) }
func settingsLanguageLabel(value string) string {
	return settingsChoiceLabel(settingsLanguageChoices, value, settingsLanguageChoices[0].label())
}
func settingsLanguageValue(label string) string {
	return settingsChoiceValue(settingsLanguageChoices, label, "system")
}

func settingsThemeLabels() []string { return settingsChoiceLabels(settingsThemeChoices) }
func settingsThemeLabel(value string) string {
	return settingsChoiceLabel(settingsThemeChoices, value, value)
}
func settingsThemeValue(label string) string {
	return settingsChoiceValue(settingsThemeChoices, label, label)
}

func settingsRevealActions(build func()) {
	ui.Row().Style(style.Gap(jui.Space4), style.NoShrink(true),
		style.Opacity(0),
		style.GroupHover(style.Opacity(1)),
		style.GroupFocusWithin(style.Opacity(1)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true})).
		Children(build)
}

func settingsIconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	hovered := ui.NewSignal(false)
	b := ui.ButtonBase().Style(style.Padding(jui.Space4), style.Radius(jui.RadiusSM), style.Hover(style.Background(style.Palette.SurfaceHover))).Label(label).Tooltip(tip).Disabled(disabled)
	b.OnHover(func(in bool) {
		hovered.Set(in)
	})
	b.Children(func() {
		settingsIconBox(ic, func() style.Color {
			return jui.ActionInk(ui.Current().Theme(), hovered.Get())
		})
	})
	if disabled {
		b.Style(ui.LiveOpacity(0.35))
	}
	b.OnClick(func() {
		fn()
	})
	return b
}

func (a *App) openSettingsFilePicker(target string) {
	a.openPathPicker(pathPickerField(target), "")
	m := &a.settingsForm.picker
	m.target = target
	m.open = true
	m.linked = true
	m.dir = a.pathPicker.path
	m.selected = a.pathPicker.picked
	m.err = ""
	m.selectedRow = -1
	m.initList(&m.selectedRow)
	m.scrollTop = true
	a.publishUI()
}

func settingsPathRowLabel(name string) string {
	switch name {
	case "claude":
		return i18n.T("claude", "claude")
	case "gh":
		return i18n.T("gh", "gh")
	case "repos":
		return i18n.T("Repos", "仓库")
	default:
		return i18n.T("hc", "hc")
	}
}

func (a *App) settingsPathRow(ic *ui.SVG, name, target, fieldLabel, browseTip string, value *string, detect, reset func(), _ bool) {
	configured := sel(a, func() bool { return strings.TrimSpace(*value) != "" })
	rowLabel := settingsPathRowLabel(name)
	a.settingsFormRow(name+" path row", rowLabel, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
			settingsIconBox(ic, func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }).Tooltip(fieldLabel)
			placeholder := i18n.T("Auto-detect", "自动检测")
			if target == pathTargetGitHubRepos {
				placeholder = i18n.T("Default ~/Develop", "默认 ~/Develop")
			}
			field := ui.TextInputBase(a.bindString(value)).Placeholder(placeholder).ReadOnly(true).Label(fieldLabel).
				Style(style.FontSize(textSize(textInterface, -0.5)), style.Font("monospace"), style.TextColor(func() style.Color {
					rt := ui.Current().Theme()
					if configured.Get() {
						return settingsTextPrimary(rt)
					}
					return settingsTextSecondary(rt)
				}), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space12), style.MinWidth(0), style.Grow(1), style.Height(28))
			field.Tooltip(func() string {
				if !configured.Get() {
					return ""
				}
				return strings.TrimSpace(*value)
			})
			settingsRevealActions(func() {
				settingsIconButton(iconFolder, "browse "+name, browseTip, false, func() {
					a.openSettingsFilePicker(target)
				})
				settingsIconButton(iconRefresh, "detect "+name, "Auto-detect "+pathName(name), false, func() {
					detect()
					a.publishUI()
				})
				resetBtn := settingsIconButton(iconTrash, "reset "+name, "Reset "+pathName(name)+" to auto-detect", false, func() {
					reset()
					a.publishUI()
				})
				resetBtn.Disabled(func() bool { return !configured.Get() })
			})
		})
	})
}

func (a *App) settingsProgramPaths() {
	ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space16)).Label("program paths").Children(func() {
		a.settingsPathRow(iconServer, "hc", pathTargetHC, "hc path", "Choose the hc executable",
			&a.cfg.HCPath, a.detectHCPath, a.resetHCPath, a.runCtx == nil)
		a.settingsPathRow(iconTerminal, "claude", pathTargetClaude, "claude path", "Choose the claude executable",
			&a.cfg.ClaudePath,
			func() { a.detectPath(pathTargetClaude) },
			func() { a.resetPath(pathTargetClaude) }, true)
	})
}

func (a *App) filePickerView() {
	p := &a.settingsForm.picker
	tick := a.uiRevStore()
	selection := p.selection()

	linked := sel(a, func() bool { return p.linked })
	ui.Dynamic(func() {
		if linked.Get() {
			return
		}
		name := a.pickerName()
		ui.Dialog(a.bindBool(&p.open), func(panel ui.Element) {
			dialogBody(dialogWidthContent, func() {
				ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
					ui.Icon(iconFile).Style(style.FontSize(18), style.TextColor(style.Palette.Accent)).Label(name + " file picker")
					ui.Text(func() string { tick.Get(); return p.dir }).Style(style.FontSize(textSize(textCode, 0)), style.Font("monospace"), style.SingleLine(true), style.Grow(1))
				})
				ui.Show(func() bool { tick.Get(); return p.selected != "" }, func() {
					ui.Text(func() string { tick.Get(); return p.selected }).Style(style.FontSize(textSize(textCode, 0)), style.TextColor(style.Palette.TextMuted), style.Font("monospace"), style.SingleLine(true))
				})

				ui.Show(func() bool { tick.Get(); return p.loading }, func() {
					ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
						a.spinner("file-picker", style.Palette.TextMuted)
					})
				}, func() {
					ui.Show(func() bool { tick.Get(); return p.err != "" }, func() {
						ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
							ui.Icon(iconAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger)).Tooltip(func() string { tick.Get(); return p.err })
							ui.Text(func() string { tick.Get(); return p.err }).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.Grow(1))
							iconButton(iconRefresh, "retry "+name+" listing", i18n.T("Retry", "重试"), false, func() {
								a.requestFilePickerListing()
								a.publishUI()
							})
						})
					}, func() {
						a.filePickerList(selection)
					})
				})

				ui.Row().Style(style.Gap(jui.Space4), style.Justify(style.End)).Children(func() {
					iconButton(iconUp, "up "+name+" directory", i18n.T("Up", "上一级"), false, func() {
						if filepath.Dir(p.dir) == p.dir || p.loading {
							return
						}
						a.filePickerUp()
						a.publishUI()
					}).Disabled(func() bool {
						tick.Get()
						return filepath.Dir(p.dir) == p.dir || p.loading
					})
					iconButton(iconRefresh, "refresh "+name+" directory", i18n.T("Refresh", "刷新"), false, func() {
						if p.loading {
							return
						}
						a.requestFilePickerListing()
						a.publishUI()
					}).Disabled(func() bool {
						tick.Get()
						return p.loading
					})
					iconButton(iconCheck, "choose "+name+" file", i18n.T("Select", "选择"), false, func() {
						if p.loading || p.selected == "" || p.err != "" {
							return
						}
						a.confirmFilePicker()
						a.publishUI()
					}).Disabled(func() bool {
						tick.Get()
						return p.loading || p.selected == "" || p.err != ""
					})
					iconButton(iconEsc, "close "+name+" file picker", i18n.T("Close", "关闭"), false,
						func() { p.open = false })
				})
			})
		})
	})
}

func (a *App) filePickerList(selection *ui.Signal[string]) {
	p := &a.settingsForm.picker
	rows := a.filePickerRows()
	p.list.rows = rows
	p.builtRows = 0
	list := ui.List(rows, func(row filePickerEntry) string { return row.path }, func(row filePickerEntry, r ui.ListRow) {
		p.builtRows++
		a.filePickerRow(row, r)
	}).Select(selection).Style(style.MaxHeight(260), style.Width(style.Fill))
	list.ScrollbarStyle(jui.MenuScrollbar)
	if p.scrollTop {
		list.ScrollTo(0, style.Start)
		p.scrollTop = false
	}

	list.OnActivate(func(row filePickerEntry) {
		switch {
		case row.up:
			a.filePickerUp()
		case row.dir:
			a.filePickerEnter(row.name)
		default:
			a.filePickerSelect(row.name)
		}
		a.publishUI()
	})
	ui.Watch(selection.Get, func(path, prev string) {
		if path == "" {
			return
		}
		p.selectedRow = -1
		p.selected = ""
		for i, row := range rows {
			if row.path == path {
				p.selectedRow = i
				if !row.dir {
					p.selected = row.path
				}
				break
			}
		}
		a.publishUI()
	})
}

func (a *App) filePickerRow(row filePickerEntry, listRow ui.ListRow) {
	ic := iconFile
	color := style.Palette.TextMuted
	if row.dir {
		ic = iconFolder
		color = style.Palette.Accent
	}
	b := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Start), style.Padding(jui.Space4, jui.Space8), style.Gap(jui.Space8)).
		Label(a.pickerName() + " entry " + row.name).Children(func() {
		ui.Icon(ic).Style(style.FontSize(12), style.TextColor(color))
		ui.Text(row.name).Style(style.FontSize(textSize(textInterface, 0)), style.SingleLine(true), style.TextColor(func() style.Color {
			if listRow.Selected() {
				return style.Palette.Accent
			}
			return style.Palette.Text
		}))
	})
	if !row.enabled {
		b.Style(ui.LiveOpacity(0.45))
	}
}
