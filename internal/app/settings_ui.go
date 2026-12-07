package app

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
	a.settingsFormRow("screen cast permissions", "投屏", func() {
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.Button("录屏权限").Label("screen cast recording permission").OnClick(func() {
				a.requestScreenRecording()
			})
			ui.Button("操控权限").Label("screen cast control permission").OnClick(func() {
				a.requestScreenControl()
			})
		})
		settingsFormHelp("只允许通过局域网或 Tailscale 直连投屏")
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

	ui.Column().Style(style.Width(style.Fill), style.Gap(24)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Label("mobile settings").Children(func() {
			a.settingsFormRow("mobile access row", "移动端", func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Switch(mobileOn, "").Label("mobile access").
						Tooltip("允许手机通过局域网或 Tailscale 连接").OnChange(func() {
						a.changeHostRole(mobileOn.Peek())
					})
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
						}).Style(style.FontSize(textSize(textInterface, 1)), style.TextColor(func() style.Color {
							tick.Get()
							_, color, _ := a.mobileStatusText(c.Theme())
							return color
						}), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).Label(func() string {
							tick.Get()
							label, _, _ := a.mobileStatusText(c.Theme())
							return "mobile status " + label
						})
					})
					iconButton(iconKey, "pair devices", "配对设备…", false, a.openMobilePairing).
						Tooltip(func() string {
							tick.Get()
							if !a.mobileListening() {
								return "移动端未监听：打开可查看设备，启用移动端后才能新建设备"
							}
							return "配对设备…"
						})
				})
				ui.Show(offConfirm, func() {
					title, button, consequence := "关闭本机 host？", "关闭 host", hostRoleOffWarning
					if a.guiClient {
						title, button, consequence = "关闭移动端连接？", "关闭连接", "已连接的手机会断开，本机会话继续由 host 执行。"
					}
					ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(10), style.Radius(8), style.Background(style.Palette.
						Surface), style.BorderWidth(0.5), style.BorderColor(style.Palette.
						Border)).Children(func() {
						ui.Text(title).Style(style.FontSize(textSize(textInterface, 1)), style.FontWeight(style.Bold), style.Width(style.Fill))
						ui.Text(consequence).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.Width(style.Fill))
						destructiveFooter("cancel disable host", button, "confirm disable host",
							title, "", false, a.cancelHostRoleOff, a.confirmHostRoleOff)
					})
				})
			})
			a.settingsFormRow("mobile port row", "端口", func() {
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
					in.Label("mobile port").Style(style.FontSize(textSize(textInterface, 1)), style.BorderWidth(0.5), style.MinWidth(0), style.Grow(1), style.Height(30))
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
					iconButton(iconCheck, "apply mobile port", "应用端口", false, func() {
						if len(a.mobile.Devices) > 0 {
							return
						}
						f.mobilePort = portSig.Peek()
						a.applyMobilePort()
						a.publishUI()
					})
				})
				ui.Show(func() bool { tick.Get(); return len(a.mobile.Devices) > 0 }, func() {
					settingsFormHelp("已配对设备时端口锁定；移除全部设备后可修改")
				})
				ui.Show(func() bool { tick.Get(); return f.mobileErr != "" }, func() {
					ui.Text(func() string { tick.Get(); return f.mobileErr }).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.
						Danger), style.Width(style.Fill))
				})
			})
			if a.guiClient {
				settingsFormHelp("手机用系统相机扫码。退出桌面后，本机 host 继续提供连接。")
			} else {
				a.screenCastSettings()
				settingsFormHelp("手机用系统相机扫码；需同一局域网或 Tailscale；jijm 退出后断开")
			}
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Label("relay settings").Children(func() {
			settingsGroupHeading("Cloudflare 中转")
			a.settingsFormRow("relay enabled row", "中转", func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Switch(relayOn, "").Label("relay enabled").
						Tooltip("Cloudflare 中转：手机离开局域网和 Tailscale 时仍可连接").OnChange(func() {
						f.mobileRelayErr = ""
						if err := a.setMobileRelayEnabled(relayOn.Peek()); err != nil {
							f.mobileRelayErr = err.Error()
						}
						f.mobileRelayURL = a.mobile.Relay.URL
						a.publishUI()
					})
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
						}).Style(style.FontSize(textSize(textInterface, 1)), style.TextColor(func() style.Color {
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
				})
			})
			a.settingsFormRow("relay url row", "中转地址", func() {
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
					in.Label("relay url").Style(style.FontSize(textSize(textInterface, 1)), style.BorderWidth(0.5), style.MinWidth(0), style.Grow(1), style.Height(30))
					iconButton(iconCheck, "apply relay url", "应用中转地址", false, func() {
						f.mobileRelayURL = relayURLSig.Peek()
						a.applyMobileRelayURL()
						a.publishUI()
					})
				})
			})
			ui.Show(func() bool { tick.Get(); return a.mobile.Relay.Room != "" }, func() {
				a.settingsFormRow("relay room row", "房间", func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.TextInputBase(roomSig).ReadOnly(true).Label("relay room").
							Style(style.FontSize(textSize(textCode, 0)), style.Font("monospace"), style.TextColor(style.Palette.TextMuted), style.BorderWidth(0.5), style.MinWidth(0), style.Grow(1), style.Height(30))
						iconButton(iconClipboard, "copy relay room", "复制房间号", false, func() {
							room := a.mobile.Relay.Room
							c.WriteClipboard(room)
							c.Toast("已复制房间号")
						})
						iconButton(iconRefresh, "regenerate relay room", "重新生成房间", false, func() {
							f.relayResetOpen = true
							a.publishUI()
						})
					})
				})
				ui.Show(relayResetOpen, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(10), style.Radius(8), style.Background(style.Palette.
						Surface), style.BorderWidth(0.5), style.BorderColor(style.Palette.
						Border)).Children(func() {
						ui.Text("重新生成房间？").Style(style.FontSize(textSize(textInterface, 1)), style.FontWeight(style.Bold), style.Width(style.Fill))
						destructiveFooter("cancel regenerate room", "重新生成", "confirm regenerate relay room",
							"旧配对链接与已配对手机将无法再通过中转连接",
							"房间与主机密钥都会轮换；直连配对不受影响", false,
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
				ui.Text(relayErr).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.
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
		return "未启用", t.TextMuted, iconDot
	}
	state := a.localMobile.state
	if state.RelayConnected {
		return "已连接", t.Success, iconDot
	}
	if state.RelayError != "" {
		return "连接失败", t.Danger, iconAlert
	}
	if state.Listening {
		return "连接中", t.Warning, iconDot
	}
	return "未启用", t.TextMuted, iconDot
}

// mobileStatusText is the settings row's one-line state: off, listening on
// the first LAN address, or how many phones are connected.
func (a *App) mobileStatusText(t *ui.Theme) (string, style.Color, *ui.SVG) {
	link := a.remoteChatLinkForHost(a.localExecutionHostID())
	if link == nil || link.State() != remoteChatOnline {
		return "本机 host 未连接", t.Warning, iconAlert
	}
	if a.localMobile.state.Port == 0 {
		return "正在读取设置", t.TextMuted, iconDot
	}
	if !a.mobileListening() {
		if a.mobile.Enabled {
			return "未监听", t.Warning, iconAlert
		}
		return "未启用", t.TextMuted, iconDot
	}
	if n := a.mobileConnectedCount(); n > 0 {
		return fmt.Sprintf("已连接 %d 台", n), t.Success, iconDot
	}
	host := "127.0.0.1"
	if len(a.mobile.Hosts) > 1 {
		host = a.mobile.Hosts[0]
	}
	return fmt.Sprintf("监听中 · %s:%d", host, a.mobile.Port), t.Success, iconDot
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
		dialogHeader(iconPhone, "配对设备", "", "close pairing", func() {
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
						ui.Text("新建设备后显示二维码").Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted))
					})
				})

				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.TextInputBase(uriSig).
						Placeholder("先启用移动端连接").ReadOnly(true).Label("pairing link").
						Style(style.FontSize(textSize(textCode, -1)), style.Font("monospace"), style.TextColor(style.Palette.TextMuted), style.MinWidth(0), style.Grow(1), style.Height(26))
					iconButton(iconClipboard, "copy pairing link", "复制配对链接", false, func() {
						if strings.TrimSpace(p.uri) == "" {
							return
						}
						c.WriteClipboard(p.uri)
						c.Toast("已复制配对链接")
					})
				})

				ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Icon(iconPhone).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.Width(18), style.NoShrink(true))
					in := ui.TextInput(deviceName).Placeholder("设备名称")
					in.OnChange(func() {
						p.deviceName = deviceName.Peek()
					})
					in.OnSubmit(func() {
						p.deviceName = deviceName.Peek()
						_ = a.newMobileDevice()
						a.publishUI()
					})
					in.Label("device name").Style(style.FontSize(textSize(textInterface, 0)), style.BorderWidth(0.5), style.MinWidth(0), style.Grow(1), style.Height(26))
					actionButton(actionPrimary, "新建设备", "new device",
						"创建配对链接与二维码", false, func() {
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
					ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(10), style.Radius(8), style.Background(style.Palette.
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
	ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Children(func() {
		a.settingsFormRow("model", "Model", func() {
			label := settingsModelLabel(f.modelChoice)
			modelSig := a.bindString(&label)
			modelEl := ui.Select(modelSig, settingsModelLabels).Label("model").Tooltip("Model used for new chats").
				Style(style.FontSize(textSize(textInterface, 1)), style.TextColor(func() style.Color {
					if modelSig.Get() == settingsModelLabels[0] {
						return style.Palette.TextMuted
					}
					return style.Palette.Text
				}), style.BorderWidth(0.5), style.Background(style.Palette.
					Background), style.MinWidth(0), style.Grow(1), style.Height(30))
			modelEl.OnChange(func() {
				f.modelChoice = settingsModelValue(modelSig.Peek())
				a.onModelChoiceChanged()
				a.publishUI()
			})
		})
		ui.Show(customShown, func() {
			a.settingsFormRow("model id row", "Model ID", func() {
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
					in.Label("model id").Style(style.FontSize(textSize(textInterface, 1)), style.BorderWidth(0.5), style.MinWidth(0), style.Grow(1), style.Height(30))
					iconButton(iconCheck, "apply model", "Apply model", false, func() {
						f.modelCustom = modelID.Peek()
						a.applySettingsModel()
						a.publishUI()
					})
				})
				settingsFormHelpMemo(modelErr)
			})
		})
		a.settingsFormRow("theme", "Theme", func() {
			label := settingsThemeLabel(f.theme)
			themeSig := a.bindString(&label)
			themeEl := ui.Select(themeSig, settingsThemeLabels).Label("theme").Tooltip("Follow the system or pin light/dark").
				Style(style.FontSize(textSize(textInterface, 1)), style.BorderWidth(0.5), style.Background(style.Palette.
					Background), style.MinWidth(0), style.Grow(1), style.Height(30))
			themeEl.OnChange(func() {
				f.theme = settingsThemeValue(themeSig.Peek())
				a.applySettingsTheme()
				a.publishUI()
			})
		})
	})
}

var (
	// The default option names what it defers to, so "Default" is not mistaken
	// for a jijm-chosen model.
	settingsModelLabels = []string{"Default (CLI default)", "Haiku", "Sonnet", "Opus", "Custom"}
	settingsThemeLabels = []string{"Follow system", "Light", "Dark"}
)

func settingsModelLabel(value string) string {
	switch value {
	case "default":
		return settingsModelLabels[0]
	case "custom":
		return settingsModelLabels[4]
	case "haiku":
		return settingsModelLabels[1]
	case "sonnet":
		return settingsModelLabels[2]
	case "opus":
		return settingsModelLabels[3]
	}
	return value
}

func settingsModelValue(label string) string {
	switch label {
	case settingsModelLabels[0]:
		return "default"
	case settingsModelLabels[4]:
		return "custom"
	case settingsModelLabels[1]:
		return "haiku"
	case settingsModelLabels[2]:
		return "sonnet"
	case settingsModelLabels[3]:
		return "opus"
	}
	return label
}

func settingsThemeLabel(value string) string {
	switch value {
	case "system":
		return settingsThemeLabels[0]
	case "light":
		return settingsThemeLabels[1]
	case "dark":
		return settingsThemeLabels[2]
	}
	return value
}

func settingsThemeValue(label string) string {
	switch label {
	case settingsThemeLabels[0]:
		return "system"
	case settingsThemeLabels[1]:
		return "light"
	case settingsThemeLabels[2]:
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

// settingsIconButton is the settings rows' high-contrast glyph action, so
// reset and detect stay legible without turning the row into a button bar.
func settingsIconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	hovered := ui.NewSignal(false)
	b := ui.ButtonBase().Style(style.Padding(5), style.Radius(6), style.Hover(style.Background(style.Palette.SurfaceHover))).Label(label).Tooltip(tip).Disabled(disabled)
	b.OnHover(func(in bool) {
		hovered.Set(in)
	})
	b.Children(func() {
		ui.Icon(ic).Style(style.FontSize(13), style.TextColor(func() style.Color {
			return settingsActionInk(ui.Current().Theme(), hovered.Get())
		}))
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

// Paths remain read-only and copyable, with the program and its actions
// above the value so long locations have the same room on every row.
func (a *App) settingsPathRow(ic *ui.SVG, name, target, fieldLabel, browseTip string, value *string, detect, reset func(), restart bool) {
	configured := sel(a, func() bool { return strings.TrimSpace(*value) != "" })
	a.settingsFormRow(name+" path row", pathName(name)+" 路径", func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Icon(ic).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted), style.Width(16), style.NoShrink(true)).Tooltip(fieldLabel)
			placeholder := "Auto-detect"
			if target == pathTargetGitHubRepos {
				placeholder = "Default ~/Develop"
			}
			field := ui.TextInputBase(a.bindString(value)).Placeholder(placeholder).ReadOnly(true).Label(fieldLabel).
				Style(style.FontSize(textSize(textInterface, 1)), style.Font("monospace"), style.TextColor(func() style.Color {
					if configured.Get() {
						return style.Palette.Text
					}
					return style.Palette.TextMuted
				}), style.BorderWidth(0.5), style.BorderColor(style.Palette.
					Border), style.Radius(6), style.Padding(0, 8), style.MinWidth(0), style.Grow(1), style.Height(30))
			field.Tooltip(func() string {
				if !configured.Get() {
					return ""
				}
				return strings.TrimSpace(*value)
			})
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
		if restart {
			settingsFormHelp("Applies after jijm restarts")
		} else {
			ui.Show(func() bool { return !configured.Get() }, func() {
				settingsFormHelp("Leave blank to auto-detect")
			})
		}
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
		settingsFormHelp("Paths save immediately; claude CLI changes apply after jijm restarts")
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
		settingsFormHelp("First-level folders in the repos folder are scanned; ~/Develop by default")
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
