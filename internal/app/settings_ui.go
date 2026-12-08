package app

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
)

// filePickerList records the rows the chooser's List holds, keyed by
// their paths, so a test can ask what a row stands for.
type filePickerList struct {
	rows []filePickerEntry
}

func (l *filePickerList) Key(i int) any {
	if i < 0 || i >= len(l.rows) {
		return nil
	}
	return l.rows[i].path
}

// filePickerViewState holds the chooser list's selection: the path of the
// row the person chose, if any.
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

// settingsFrameTick raises a signal every frame while its component lives,
// for the panels that show state kept outside signals.
func settingsFrameTick() *ui.Signal[int] {
	tick := ui.NewSignal(0)
	ui.OnFrame(func(ui.Frame) bool {
		tick.Update(func(v int) int { return v + 1 })
		return true
	})
	return tick
}

// applyTheme installs the saved light or dark theme. With no choice the
// frame keeps mygo's system theme.
func (a *App) applyTheme() {
	c := ui.Current()
	setTextSizePreferences(a.cfg.Sizes)
	light, dark := *lightAppearance, *darkAppearance
	for _, theme := range []*ui.Theme{&light, &dark} {
		theme.Font = a.fontFamily(fontInterface)
		// Body text is the window's baseline: Markdown headings and inherited
		// text derive from it, while explicit interface tiers resolve on their
		// own category.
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

// settingsView keeps the settings drafts and draws the overlays that sit
// above the content frame. The frame itself is drawn by View in the chat
// area, so the sidebar stays live while Settings is open.
func (a *App) settingsView() {
	f := &a.settingsForm
	a.syncSettingsPickerMirror()
	// A close the header did not see (Escape or a sidebar shortcut) still
	// commits the port: the draft is a setting like every other field,
	// never silently discarded.
	tick := settingsFrameTick()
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
	// The settings file chooser is drawn after the frame, so it stays above
	// the content it belongs to.
	a.pathPickerInSettings()
}

func (a *App) screenCastSettings() {
	if runtime.GOOS != "darwin" {
		return
	}
	t := ui.Current().Theme()
	a.settingsFormRow("screen cast permissions", i18n.T("Screen cast", "投屏"), func() {
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.Button(i18n.T("Screen recording", "录屏权限")).Label("screen cast recording permission").
				Style(style.Height(28), style.Padding(0, 16), style.Radius(6), style.FontSize(textSize(textInterface, -0.5)), style.Background(settingsSurface(t)), style.Hover(style.Background(settingsSurfaceHover(t)))).
				OnClick(func() {
					a.requestScreenRecording()
				})
			ui.Button(i18n.T("Screen control", "操控权限")).Label("screen cast control permission").
				Style(style.Height(28), style.Padding(0, 16), style.Radius(6), style.FontSize(textSize(textInterface, -0.5)), style.Background(settingsSurface(t)), style.Hover(style.Background(settingsSurfaceHover(t)))).
				OnClick(func() {
					a.requestScreenControl()
				})
		})
	})
}

// settingsMobile draws the mobile listener switch, status, port and the
// entry to the pairing modal (spec 8.4).
func (a *App) settingsMobile() {
	c := ui.Current()
	f := &a.settingsForm
	tick := settingsFrameTick()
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
				ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Row().Style(style.Gap(6), style.MinWidth(0), style.Grow(1), style.Align(style.Center)).Children(func() {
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
					settingsRevealActions(func() {
						settingsIconButton(iconKey, "pair devices", "配对设备…", false, a.openMobilePairing).
							Tooltip(func() string {
								tick.Get()
								if !a.mobileListening() {
									return "移动端未监听：打开可查看设备，启用移动端后才能新建设备"
								}
								return "配对设备…"
							})
					})
					ui.Switch(mobileOn, "").Label("mobile access").
						Tooltip(i18n.T("Allow phones to connect over LAN or Tailscale", "允许手机通过局域网或 Tailscale 连接")).OnChange(func() {
						a.changeHostRole(mobileOn.Peek())
					})
				})
				ui.Show(offConfirm, func() {
					title, button, consequence := i18n.T("Turn off local host?", "关闭本机 host？"), i18n.T("Turn off host", "关闭 host"), i18n.T("Sessions bound to this machine will show host offline; they stay readable and messages queue until re-enabled.", hostRoleOffWarning)
					if a.guiClient {
						title, button, consequence = i18n.T("Turn off mobile access?", "关闭移动端连接？"), i18n.T("Turn off", "关闭连接"), i18n.T("Connected phones will disconnect; local sessions continue running on the host.", "已连接的手机会断开，本机会话继续由 host 执行。")
					}
					ui.Column().Style(style.Width(style.Fill), style.Gap(12), style.Padding(16, 0, 8, 0)).Children(func() {
						ui.Text(title).Style(style.FontSize(textSize(textInterface, 0.5)), style.FontWeight(600), style.TextColor(settingsTextPrimary(c.Theme())), style.Width(style.Fill))
						ui.Text(consequence).Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(settingsTextSecondary(c.Theme())), style.Width(style.Fill))
						destructiveFooter("cancel disable host", button, "confirm disable host",
							title, "", false, a.cancelHostRoleOff, a.confirmHostRoleOff)
					})
				})
			})
			a.settingsFormRow("mobile port row", i18n.T("Port", "端口"), func() {
				t := c.Theme()
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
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
					in.Label("mobile port").Style(style.FontSize(textSize(textInterface, -0.5)), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(0), style.Grow(1), style.Height(28))
					in.Disabled(func() bool {
						tick.Get()
						return len(a.mobile.Devices) > 0
					})
					in.Tooltip(func() string {
						tick.Get()
						if len(a.mobile.Devices) > 0 {
							return "先移除全部配对设备，再修改端口"
						}
						return "移动端监听端口"
					})
					settingsRevealActions(func() {
						settingsIconButton(iconCheck, "apply mobile port", "应用端口", false, func() {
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
			if !a.guiClient {
				a.screenCastSettings()
			}
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Label("relay settings").Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Padding(12, 16, 4, 16)).Children(func() {
				settingsGroupHeading(i18n.T("Cloudflare Relay", "Cloudflare 中转"))
			})
			a.settingsFormRow("relay enabled row", i18n.T("Relay", "中转"), func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Row().Style(style.Gap(6), style.MinWidth(0), style.Grow(1), style.Align(style.Center)).Children(func() {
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
						Tooltip(i18n.T("Cloudflare relay: connect even when away from LAN and Tailscale", "Cloudflare 中转：手机离开局域网和 Tailscale 时仍可连接")).OnChange(func() {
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
				t := c.Theme()
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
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
					in.Label("relay url").Style(style.FontSize(textSize(textInterface, -0.5)), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(0), style.Grow(1), style.Height(28))
					settingsRevealActions(func() {
						settingsIconButton(iconCheck, "apply relay url", "应用中转地址", false, func() {
							f.mobileRelayURL = relayURLSig.Peek()
							a.applyMobileRelayURL()
							a.publishUI()
						})
					})
				})
			})
			ui.Show(func() bool { tick.Get(); return a.mobile.Relay.Room != "" }, func() {
				t := c.Theme()
				a.settingsFormRow("relay room row", i18n.T("Room", "房间"), func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.TextInputBase(roomSig).ReadOnly(true).Label("relay room").
							Style(style.FontSize(textSize(textInterface, -0.5)), style.Font("monospace"), style.TextColor(settingsTextSecondary(t)), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(0), style.Grow(1), style.Height(28))
						settingsRevealActions(func() {
							settingsIconButton(iconClipboard, "copy relay room", i18n.T("Copy room ID", "复制房间号"), false, func() {
								room := a.mobile.Relay.Room
								c.WriteClipboard(room)
								c.Toast(i18n.T("Room ID copied", "已复制房间号"))
							})
							settingsIconButton(iconRefresh, "regenerate relay room", i18n.T("Regenerate room", "重新生成房间"), false, func() {
								f.relayResetOpen = true
								a.publishUI()
							})
						})
					})
				})
				ui.Show(relayResetOpen, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(12), style.Padding(16, 0, 8, 0)).Children(func() {
						ui.Text(i18n.T("Regenerate room?", "重新生成房间？")).Style(style.FontSize(textSize(textInterface, 0.5)), style.FontWeight(600), style.TextColor(settingsTextPrimary(t)), style.Width(style.Fill))
						destructiveFooter("cancel regenerate room", i18n.T("Regenerate", "重新生成"), "confirm regenerate relay room",
							i18n.T("Old pairing links and paired phones will no longer connect via relay", "旧配对链接与已配对手机将无法再通过中转连接"),
							i18n.T("Both room and host keys rotate; direct LAN pairing is unaffected", "房间与主机密钥都会轮换；直连配对不受影响"), false,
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

// mobileRelayStatusText is the relay row's one-line state. A relay that was
// enabled but has no live client (the mobile listener is off) reads 未启用,
// which is what the person can act on.
func (a *App) mobileRelayStatusText(t *ui.Theme) (string, style.Color, *ui.SVG) {
	if !a.mobile.Relay.Enabled {
		return i18n.T("Disabled", "未启用"), t.TextMuted, iconDot
	}
	state := a.localMobile.state
	if state.RelayConnected {
		return i18n.T("Connected", "已连接"), t.Success, iconDot
	}
	if state.RelayError != "" {
		return i18n.T("Connection failed", "连接失败"), t.Danger, iconAlert
	}
	if state.Listening {
		return i18n.T("Connecting", "连接中"), t.Warning, iconDot
	}
	return i18n.T("Disabled", "未启用"), t.TextMuted, iconDot
}

// mobileStatusText is the settings row's one-line state: off, listening on
// the first LAN address, or how many phones are connected.
func (a *App) mobileStatusText(t *ui.Theme) (string, style.Color, *ui.SVG) {
	link := a.remoteChatLinkForHost(a.localExecutionHostID())
	if link == nil || link.State() != remoteChatOnline {
		return i18n.T("Local host disconnected", "本机 host 未连接"), t.Warning, iconAlert
	}
	if a.localMobile.state.Port == 0 {
		return i18n.T("Loading settings", "正在读取设置"), t.TextMuted, iconDot
	}
	if !a.mobileListening() {
		if a.mobile.Enabled {
			return i18n.T("Not listening", "未监听"), t.Warning, iconAlert
		}
		return i18n.T("Disabled", "未启用"), t.TextMuted, iconDot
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

// mobilePairingView is the pairing modal: QR, URI with copy, device name,
// paired device list and reset with a second confirmation (spec 8.4).
func (a *App) mobilePairingView() {
	c := ui.Current()
	p := &a.mobilePairing
	tick := settingsFrameTick()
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
		ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(panelHeight-48), style.MinHeight(0)).Label("pairing content").Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
				size := min(float32(220), max(float32(160), panelWidth-90))
				ui.Show(qrShown, func() {
					ui.Row().Style(style.Width(style.Fill)).Children(func() {
						ui.Spacer()
						ui.Image(func() ui.ImageSource {
							tick.Get()
							return p.qr
						}).Fit(ui.Contain).Style(style.Width(size), style.Height(size), style.Radius(4)).
							Label("pairing QR code")
						ui.Spacer()
					})
				}, func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
						ui.Icon(iconPhone).Style(style.FontSize(36), style.TextColor(style.Palette.TextMuted))
						ui.Text(i18n.T("Add a device to show its QR code", "新建设备后显示二维码")).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted))
					})
				})

				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.TextInputBase(uriSig).
						Placeholder(i18n.T("Enable mobile access first", "先启用移动端连接")).ReadOnly(true).Label("pairing link").
						Style(style.FontSize(textSize(textCode, -1)), style.Font("monospace"), style.TextColor(style.Palette.TextMuted), style.MinWidth(0), style.Grow(1), style.Height(26))
					iconButton(iconClipboard, "copy pairing link", i18n.T("Copy pairing link", "复制配对链接"), false, func() {
						if strings.TrimSpace(p.uri) == "" {
							return
						}
						c.WriteClipboard(p.uri)
						c.Toast(i18n.T("Pairing link copied", "已复制配对链接"))
					})
				})

				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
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
						i18n.T("Create pairing link and QR code", "创建配对链接与二维码"), false, func() {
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
					ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(iconAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger), style.Width(18), style.NoShrink(true))
						ui.Text(func() string { tick.Get(); return p.err }).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).Tooltip(func() string { tick.Get(); return p.err })
					})
				})

				ui.DynamicOn(devicesKey, func(key string) {
					if len(a.mobile.Devices) == 0 {
						return
					}
					dialogRule()
					ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
						for _, device := range a.mobile.Devices {
							d := device
							ui.Row().Key("mobile device "+d.ID).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Icon(iconPhone).Style(style.FontSize(12), style.TextColor(style.Palette.
									TextMuted), style.Width(18), style.NoShrink(true))
								ui.Text(d.Name).Style(style.FontSize(textSize(textInterface, 0)), style.SingleLine(true), style.MinWidth(0), style.Grow(1))
								ui.Text(mobileLastSeenLabel(d.LastSeen)).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
									TextMuted), style.NoShrink(true))
								iconButton(iconTrash, "remove device "+d.Name,
									"移除 "+d.Name, false, func() {
										_ = a.removeMobileDevice(d.ID)
										a.publishUI()
									})
							})
						}
					})
				})

				ui.Text("手机用系统相机扫码。直连需要同一局域网或 Tailscale。").
					Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).Tooltip("配对链接包含密钥，不要发送给他人")
				ui.Show(resetShown, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(10), style.Radius(6), style.Background(style.Palette.
						Surface), style.BorderWidth(0.5), style.BorderColor(style.Palette.
						Border)).Children(func() {
						ui.Textf("移除全部 %d 台设备？", len(a.mobile.Devices)).
							Style(style.FontSize(textSize(textInterface, 1)), style.FontWeight(style.Bold), style.Width(style.Fill))
						destructiveFooter("cancel reset pairing", "重置", "confirm reset pairing",
							"移除全部配对设备，旧连接立即断开",
							"旧连接会立即断开，需要重新扫码配对", false,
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
						b := ui.Button("重置配对").Style(style.FontSize(textSize(textInterface, 0)), style.Padding(4, 9), style.Radius(6)).
							Label("reset pairing").Tooltip("移除全部配对设备，旧连接立即断开")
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
		})
	})
}

func (a *App) settingsChoices() {
	f := &a.settingsForm
	customShown := sel(a, func() bool { return f.modelChoice == "custom" })
	modelErr := sel(a, func() string { return f.modelErr })
	t := ui.Current().Theme()
	modelOptions := settingsModelLabels()
	themeOptions := settingsThemeLabels()
	langOptions := settingsLanguageLabels()
	ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Children(func() {
		a.settingsFormRow("language", i18n.T("Language", "语言"), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Spacer()
				label := settingsLanguageLabel(f.language)
				langSig := a.bindString(&label)
				langEl := ui.Select(langSig, langOptions).Label("language").Tooltip(i18n.T("Display language (Simplified Chinese / English)", "界面语言（简体中文 / English）")).
					Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(settingsTextPrimary(t)), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(160), style.Height(28))
				langEl.OnChange(func() {
					f.language = settingsLanguageValue(langSig.Peek())
					a.applySettingsLanguage()
					a.publishUI()
				})
			})
		})
		a.settingsFormRow("model", i18n.T("Model", "模型"), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Spacer()
				label := settingsModelLabel(f.modelChoice)
				modelSig := a.bindString(&label)
				modelEl := ui.Select(modelSig, modelOptions).Label("model").Tooltip(i18n.T("Model used for new chats", "新对话使用的默认模型")).
					Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(func() style.Color {
						if modelSig.Get() == modelOptions[0] {
							return settingsTextSecondary(t)
						}
						return settingsTextPrimary(t)
					}), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(160), style.Height(28))
				modelEl.OnChange(func() {
					f.modelChoice = settingsModelValue(modelSig.Peek())
					a.onModelChoiceChanged()
					a.publishUI()
				})
			})
		})
		ui.Show(customShown, func() {
			a.settingsFormRow("model id row", i18n.T("Model ID", "模型 ID"), func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					modelID := a.bindString(&f.modelCustom)
					in := ui.TextInput(modelID)
					// Typing only edits the draft. Enter, blur and the check commit it.
					in.OnChange(func() {
						f.modelCustom = modelID.Peek()
						f.modelErr = ""
						a.publishUI()
					})
					in.OnSubmit(func() {
						f.modelCustom = modelID.Peek()
						a.applySettingsModel()
						a.publishUI()
					})
					in.OnFocus(func(on bool) {
						if !on && f.modelFocused {
							f.modelCustom = modelID.Peek()
							a.applySettingsModel()
						}
						f.modelFocused = on
						a.publishUI()
					})
					in.Label("model id").Style(style.FontSize(textSize(textInterface, -0.5)), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(0), style.Grow(1), style.Height(28))
					settingsRevealActions(func() {
						settingsIconButton(iconCheck, "apply model", i18n.T("Apply model", "应用模型"), false, func() {
							f.modelCustom = modelID.Peek()
							a.applySettingsModel()
							a.publishUI()
						})
					})
				})
				settingsFormHelpMemo(modelErr)
			})
		})
		a.settingsFormRow("theme", i18n.T("Theme", "外观"), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Spacer()
				label := settingsThemeLabel(f.theme)
				themeSig := a.bindString(&label)
				themeEl := ui.Select(themeSig, themeOptions).Label("theme").Tooltip(i18n.T("Follow the system or pin light/dark", "跟随系统或固定浅色/深色")).
					Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(settingsTextPrimary(t)), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(160), style.Height(28))
				themeEl.OnChange(func() {
					f.theme = settingsThemeValue(themeSig.Peek())
					a.applySettingsTheme()
					a.publishUI()
				})
			})
		})
	})
}

func settingsLanguageLabels() []string {
	return []string{i18n.T("Follow system", "跟随系统"), "简体中文", "English"}
}

func settingsLanguageLabel(value string) string {
	labels := settingsLanguageLabels()
	switch value {
	case "zh-CN":
		return labels[1]
	case "en":
		return labels[2]
	default:
		return labels[0]
	}
}

func settingsLanguageValue(label string) string {
	labels := settingsLanguageLabels()
	switch label {
	case labels[1], "简体中文":
		return "zh-CN"
	case labels[2], "English":
		return "en"
	default:
		return "system"
	}
}

func settingsModelLabels() []string {
	return []string{
		i18n.T("Default (CLI default)", "默认（CLI 默认）"),
		"Haiku",
		"Sonnet",
		"Opus",
		i18n.T("Custom", "自定义"),
	}
}

func settingsThemeLabels() []string {
	return []string{
		i18n.T("Follow system", "跟随系统"),
		i18n.T("Light", "浅色"),
		i18n.T("Dark", "深色"),
	}
}

func settingsModelLabel(value string) string {
	labels := settingsModelLabels()
	switch value {
	case "default":
		return labels[0]
	case "custom":
		return labels[4]
	case "haiku":
		return labels[1]
	case "sonnet":
		return labels[2]
	case "opus":
		return labels[3]
	}
	return value
}

func settingsModelValue(label string) string {
	labels := settingsModelLabels()
	switch label {
	case labels[0], "Default (CLI default)", "默认（CLI 默认）":
		return "default"
	case labels[4], "Custom", "自定义":
		return "custom"
	case labels[1]:
		return "haiku"
	case labels[2]:
		return "sonnet"
	case labels[3]:
		return "opus"
	}
	return label
}

func settingsThemeLabel(value string) string {
	labels := settingsThemeLabels()
	switch value {
	case "system":
		return labels[0]
	case "light":
		return labels[1]
	case "dark":
		return labels[2]
	}
	return value
}

func settingsThemeValue(label string) string {
	labels := settingsThemeLabels()
	switch label {
	case labels[0], "Follow system", "跟随系统":
		return "system"
	case labels[1], "Light", "浅色":
		return "light"
	case labels[2], "Dark", "深色":
		return "dark"
	}
	return label
}

// settingsActionInk is the glyph ink of a settings row action. TextMuted
// alone is too faint for a lone 13px stroke on the dialog surface, so idle
// icons sit closer to body text and hover reaches it outright.
func settingsActionInk(t *ui.Theme, hovered bool) style.Color {
	if hovered {
		return t.Text
	}
	return t.TextMuted.Mix(t.Text, 0.55)
}

// settingsRevealActions hides secondary row actions until the user hovers or
// focuses within the enclosing .Group() row.
func settingsRevealActions(build func()) {
	ui.Row().Style(style.Gap(4), style.NoShrink(true),
		style.Opacity(0),
		style.GroupHover(style.Opacity(1)),
		style.GroupFocusWithin(style.Opacity(1)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true})).
		Children(build)
}

// settingsIconButton is the settings rows' high-contrast glyph action, so
// reset and detect stay legible without turning the row into a button bar.
func settingsIconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	hovered := ui.NewSignal(false)
	b := ui.ButtonBase().Style(style.Padding(4), style.Radius(6), style.Hover(style.Background(settingsSurfaceHover(ui.Current().Theme())))).Label(label).Tooltip(tip).Disabled(disabled)
	b.OnHover(func(in bool) {
		hovered.Set(in)
	})
	b.Children(func() {
		settingsIconBox(ic, func() style.Color {
			return settingsActionInk(ui.Current().Theme(), hovered.Get())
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

// openSettingsFilePicker opens the one path picker in file mode for a
// settings target. The old local chooser's state is mirrored so callers
// that inspect it see the same open, target and directory.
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
		return i18n.T("Claude path", "claude 路径")
	case "gh":
		return i18n.T("GitHub CLI", "gh 路径")
	case "repos":
		return i18n.T("Repos folder", "仓库路径")
	default:
		return i18n.T("HC path", "hc 路径")
	}
}

// Paths remain read-only and copyable, with secondary actions revealed on hover or focus.
func (a *App) settingsPathRow(ic *ui.SVG, name, target, fieldLabel, browseTip string, value *string, detect, reset func(), _ bool) {
	configured := sel(a, func() bool { return strings.TrimSpace(*value) != "" })
	t := ui.Current().Theme()
	rowLabel := settingsPathRowLabel(name)
	a.settingsFormRow(name+" path row", rowLabel, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			settingsIconBox(ic, settingsTextSecondary(t)).Tooltip(fieldLabel)
			placeholder := i18n.T("Auto-detect", "自动检测")
			if target == pathTargetGitHubRepos {
				placeholder = i18n.T("Default ~/Develop", "默认 ~/Develop")
			}
			field := ui.TextInputBase(a.bindString(value)).Placeholder(placeholder).ReadOnly(true).Label(fieldLabel).
				Style(style.FontSize(textSize(textInterface, -0.5)), style.Font("monospace"), style.TextColor(func() style.Color {
					if configured.Get() {
						return settingsTextPrimary(t)
					}
					return settingsTextSecondary(t)
				}), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(6), style.Padding(0, 10), style.MinWidth(0), style.Grow(1), style.Height(28))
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

// settingsProgramPaths is the 程序位置 page.
func (a *App) settingsProgramPaths() {
	ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Label("program paths").Children(func() {
		a.settingsPathRow(iconServer, "hc", pathTargetHC, "hc path", "Choose the hc executable",
			&a.cfg.HCPath, a.detectHCPath, a.resetHCPath, a.runCtx == nil)
		a.settingsPathRow(iconTerminal, "claude", pathTargetClaude, "claude path", "Choose the claude executable",
			&a.cfg.ClaudePath,
			func() { a.detectPath(pathTargetClaude) },
			func() { a.resetPath(pathTargetClaude) }, true)
		a.settingsTerminalPresetsSection()
	})
}

// settingsGitHubPaths is the GitHub page.
func (a *App) settingsGitHubPaths() {
	ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Label("github paths").Children(func() {
		a.settingsPathRow(iconGithub, "gh", pathTargetGitHub, "gh path", "Choose the gh executable",
			&a.cfg.GitHubPath,
			func() { a.detectPath(pathTargetGitHub) },
			func() { a.resetPath(pathTargetGitHub) }, false)
		a.settingsPathRow(iconRepo, "repos", pathTargetGitHubRepos, "github repos path", "Choose the repos folder",
			&a.cfg.GitHubReposDir,
			func() { a.detectPath(pathTargetGitHubRepos) },
			func() { a.resetPath(pathTargetGitHubRepos) }, false)
	})
}

// filePickerView is the local file chooser: directories open, a file is
// selected with one click, and the check writes it to the target's path.
func (a *App) filePickerView() {
	p := &a.settingsForm.picker
	tick := settingsFrameTick()
	selection := p.selection()
	// The shared picker draws every settings browse now; this local chooser
	// remains the fallback the direct openFilePicker calls and tests drive.
	linked := sel(a, func() bool { return p.linked })
	ui.Dynamic(func() {
		if linked.Get() {
			return
		}
		name := a.pickerName()
		ui.Dialog(a.bindBool(&p.open), func(panel ui.Element) {
			dialogBody(dialogWidthContent, func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Icon(iconFile).Style(style.FontSize(18), style.TextColor(style.Palette.Accent)).Label(name + " file picker")
					ui.Text(func() string { tick.Get(); return p.dir }).Style(style.FontSize(textSize(textCode, 0)), style.Font("monospace"), style.SingleLine(true), style.Grow(1))
				})
				ui.Show(func() bool { tick.Get(); return p.selected != "" }, func() {
					ui.Text(func() string { tick.Get(); return p.selected }).Style(style.FontSize(textSize(textCode, 0)), style.TextColor(style.Palette.TextMuted), style.Font("monospace"), style.SingleLine(true))
				})

				ui.Show(func() bool { tick.Get(); return p.loading }, func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						a.spinner("file-picker", style.Palette.TextMuted)
					})
				}, func() {
					ui.Show(func() bool { tick.Get(); return p.err != "" }, func() {
						ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
							ui.Icon(iconAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger)).Tooltip(func() string { tick.Get(); return p.err })
							ui.Text(func() string { tick.Get(); return p.err }).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.SingleLine(true), style.Grow(1))
							iconButton(iconRefresh, "retry "+name+" listing", "重试", false, func() {
								a.requestFilePickerListing()
								a.publishUI()
							})
						})
					}, func() {
						a.filePickerList(selection)
					})
				})

				ui.Row().Style(style.Gap(4), style.Justify(style.End)).Children(func() {
					iconButton(iconUp, "up "+name+" directory", "上一级", false, func() {
						if filepath.Dir(p.dir) == p.dir || p.loading {
							return
						}
						a.filePickerUp()
						a.publishUI()
					}).Disabled(func() bool {
						tick.Get()
						return filepath.Dir(p.dir) == p.dir || p.loading
					})
					iconButton(iconRefresh, "refresh "+name+" directory", "刷新", false, func() {
						if p.loading {
							return
						}
						a.requestFilePickerListing()
						a.publishUI()
					}).Disabled(func() bool {
						tick.Get()
						return p.loading
					})
					iconButton(iconCheck, "choose "+name+" file", "选择", false, func() {
						if p.loading || p.selected == "" || p.err != "" {
							return
						}
						a.confirmFilePicker()
						a.publishUI()
					}).Disabled(func() bool {
						tick.Get()
						return p.loading || p.selected == "" || p.err != ""
					})
					iconButton(iconEsc, "close "+name+" file picker", "关闭", false,
						func() { p.open = false })
				})
			})
		})
	})
}

// filePickerList is the chooser's virtualized list. The List holds the
// chosen row; a change writes the row's path to the draft the check uses.
func (a *App) filePickerList(selection *ui.Signal[string]) {
	p := &a.settingsForm.picker
	rows := a.filePickerRows()
	p.list.rows = rows
	p.builtRows = 0
	list := ui.List(rows, func(row filePickerEntry) string { return row.path }, func(row filePickerEntry, r ui.ListRow) {
		p.builtRows++
		a.filePickerRow(row, r)
	}).Select(selection).Style(style.MaxHeight(260), style.Width(style.Fill))
	if p.scrollTop {
		list.ScrollTo(0, style.Start)
		p.scrollTop = false
	}
	// A click chooses a row; only a file is the check button's target.
	// Directories are entered by Enter or a double click.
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

// filePickerRow is one entry of the chooser's List. The List chooses the
// row and reports the submit; the row only shows the entry.
func (a *App) filePickerRow(row filePickerEntry, listRow ui.ListRow) {
	ic := iconFile
	color := style.Palette.TextMuted
	if row.dir {
		ic = iconFolder
		color = style.Palette.Accent
	}
	b := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Start), style.Padding(3, 6), style.Gap(8)).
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
