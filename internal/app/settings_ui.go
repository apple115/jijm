package app

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
)

// filePickerViewState holds the list state for the settings file chooser.
type filePickerViewState struct {
	list ui.ListState
}

func (s *filePickerViewState) initList(selected *int) {
	if s.list.Selected == nil {
		s.list.Selected = selected
	}
}

// applyTheme installs the saved light or dark theme. With no choice the
// frame keeps mygo's system theme.
func (a *App) applyTheme(c *ui.Context) {
	setTextSizePreferences(a.cfg.Sizes)
	dark := c.Theme().Dark
	switch a.cfg.Theme {
	case "light":
		dark = false
	case "dark":
		dark = true
	}
	theme := *lightAppearance
	if dark {
		theme = *darkAppearance
	}
	theme.Font = a.fontFamily(fontInterface)
	// Body text is the window's baseline: Markdown headings and inherited
	// text derive from it, while explicit interface tiers resolve on their
	// own category.
	theme.FontSize = textSize(textBody, 0)
	c.SetTheme(&theme)
	a.applyTerminalFontSizes()
}

// settingsView keeps the settings drafts and draws the overlays that sit
// above the content frame. The frame itself is drawn by View in the chat
// area, so the sidebar stays live while Settings is open.
func (a *App) settingsView(c *ui.Context) {
	f := &a.settingsForm
	a.syncSettingsPickerMirror()
	// A close the header did not see (Escape or a sidebar shortcut) still
	// commits the port: the draft is a setting like every other field,
	// never silently discarded.
	if f.openLastFrame && !a.settingsOpen && !(a.commitMobilePortDraft() && a.commitMobileRelayURLDraft()) {
		err := f.mobileErr
		if err == "" {
			err = f.mobileRelayErr
		}
		a.notify(err, true)
	}
	f.openLastFrame = a.settingsOpen
	a.addRemoteHostView(c)
	a.filePickerView(c)
	// The settings file chooser is drawn after the frame, so it stays above
	// the content it belongs to.
	a.pathPickerInSettings(c)
}

func (a *App) screenCastSettings(c *ui.Context) {
	if runtime.GOOS != "darwin" {
		return
	}
	a.settingsFormRow(c, "screen cast permissions", "投屏", func() {
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, "录屏权限").Label("screen cast recording permission").Clicked() {
				a.requestScreenRecording()
			}
			if ui.Button(c, "操控权限").Label("screen cast control permission").Clicked() {
				a.requestScreenControl()
			}
		})
		settingsFormHelp(c, "只允许通过局域网或 Tailscale 直连投屏")
	})
}

// settingsMobile draws the mobile listener switch, status, port and the
// entry to the pairing modal (spec 8.4).
func (a *App) settingsMobile(c *ui.Context) {
	t, f := c.Theme(), &a.settingsForm
	locked := len(a.mobileHost.Config.Devices) > 0
	ui.Column(c).FillWidth().Gap(24).Children(func() {
		ui.Column(c).FillWidth().Gap(16).Label("mobile settings").Children(func() {
			a.settingsFormRow(c, "mobile access row", "移动端", func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					enabled := a.mobileHost.Config.Enabled
					if ui.Switch(c, &enabled).Label("mobile access").
						Tooltip("允许手机通过局域网或 Tailscale 连接").Changed() {
						a.changeHostRole(enabled)
					}
					label, color, glyph := a.mobileStatusText(t)
					ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0)
						ui.Text(c, label).FontSize(textSize(textInterface, 1)).TextColor(color).SingleLine().
							MinWidth(0).Grow(1).Label("mobile status " + label)
					})
					pairTip := "配对设备…"
					if !a.mobileListening() {
						pairTip = "移动端未监听：打开可查看设备，启用移动端后才能新建设备"
					}
					iconButton(c, iconKey, "pair devices", pairTip, false, a.openMobilePairing)
				})
				if f.mobileOffConfirm {
					title, button, consequence := "关闭本机 host？", "关闭 host", hostRoleOffWarning
					if a.guiClient {
						title, button, consequence = "关闭移动端连接？", "关闭连接", "已连接的手机会断开，本机会话继续由 host 执行。"
					}
					ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
						Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
						ui.Text(c, title).FontSize(textSize(textInterface, 1)).Bold().FillWidth()
						ui.Text(c, consequence).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
						destructiveFooter(c, "cancel disable host", button, "confirm disable host",
							title, "", false, a.cancelHostRoleOff, a.confirmHostRoleOff)
					})
				}
			})
			a.settingsFormRow(c, "mobile port row", "端口", func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					in := ui.TextInput(c, &f.mobilePort).Label("mobile port").
						FontSize(textSize(textInterface, 1)).BorderWidth(0.5).
						MinWidth(0).Grow(1).Height(30)
					if locked {
						in.Disabled(true).Tooltip("先移除全部配对设备，再修改端口")
					}
					switch {
					case in.Submitted():
						a.applyMobilePort()
					case f.mobilePortFocused && !in.Focused():
						a.commitMobilePortDraft()
					}
					f.mobilePortFocused = in.Focused() && !locked
					iconButton(c, iconCheck, "apply mobile port", "应用端口", locked, a.applyMobilePort)
				})
				if locked {
					settingsFormHelp(c, "已配对设备时端口锁定；移除全部设备后可修改")
				}
				if f.mobileErr != "" {
					ui.Text(c, f.mobileErr).FontSize(textSize(textInterface, -1)).
						TextColor(t.Danger).FillWidth()
				}
			})
			if a.guiClient {
				settingsFormHelp(c, "手机用系统相机扫码。退出桌面后，本机 host 继续提供连接。")
			} else {
				a.screenCastSettings(c)
				settingsFormHelp(c, "手机用系统相机扫码；需同一局域网或 Tailscale；jijm 退出后断开")
			}
		})

		ui.Column(c).FillWidth().Gap(16).Label("relay settings").Children(func() {
			settingsGroupHeading(c, "Cloudflare 中转")
			a.settingsFormRow(c, "relay enabled row", "中转", func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					enabled := a.mobileHost.Config.Relay.Enabled
					if ui.Switch(c, &enabled).Label("relay enabled").
						Tooltip("Cloudflare 中转：手机离开局域网和 Tailscale 时仍可连接").Changed() {
						f.mobileRelayErr = ""
						if err := a.setMobileRelayEnabled(enabled); err != nil {
							f.mobileRelayErr = err.Error()
						}
						f.mobileRelayURL = a.mobileHost.Config.Relay.URL
					}
					label, color, glyph := a.mobileRelayStatusText(t)
					ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0)
						status := ui.Text(c, label).FontSize(textSize(textInterface, 1)).TextColor(color).SingleLine().
							MinWidth(0).Grow(1).Label("relay status " + label)
						if msg := a.mobileRelayError(); msg != "" {
							status.Tooltip(msg)
						}
					})
				})
			})
			a.settingsFormRow(c, "relay url row", "中转地址", func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					in := ui.TextInput(c, &f.mobileRelayURL).Label("relay url").
						FontSize(textSize(textInterface, 1)).
						Placeholder("https://<name>.workers.dev").BorderWidth(0.5).
						MinWidth(0).Grow(1).Height(30)
					if in.Changed() {
						f.mobileRelayErr = ""
					}
					switch {
					case in.Submitted():
						a.applyMobileRelayURL()
					case f.mobileRelayFocused && !in.Focused():
						a.commitMobileRelayURLDraft()
					}
					f.mobileRelayFocused = in.Focused()
					iconButton(c, iconCheck, "apply relay url", "应用中转地址", false, a.applyMobileRelayURL)
				})
			})
			if room := a.mobileHost.Config.Relay.Room; room != "" {
				a.settingsFormRow(c, "relay room row", "房间", func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInputBase(c, &room).Label("relay room").ReadOnly(true).
							FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted).
							BorderWidth(0.5).MinWidth(0).Grow(1).Height(30)
						iconButton(c, iconClipboard, "copy relay room", "复制房间号", false, func() {
							c.WriteClipboard(room)
							c.Toast("已复制房间号")
						})
						iconButton(c, iconRefresh, "regenerate relay room", "重新生成房间", false, func() {
							f.relayResetOpen = true
						})
					})
				})
				if f.relayResetOpen {
					ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
						Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
						ui.Text(c, "重新生成房间？").FontSize(textSize(textInterface, 1)).Bold().FillWidth()
						destructiveFooter(c, "cancel regenerate room", "重新生成", "confirm regenerate relay room",
							"旧配对链接与已配对手机将无法再通过中转连接",
							"房间与主机密钥都会轮换；直连配对不受影响", false,
							func() { f.relayResetOpen = false },
							func() {
								f.relayResetOpen = false
								if err := a.regenerateMobileRelayRoom(); err != nil {
									f.mobileRelayErr = err.Error()
								}
							})
					})
				}
			}
			if f.mobileRelayErr != "" {
				ui.Text(c, f.mobileRelayErr).FontSize(textSize(textInterface, -1)).
					TextColor(t.Danger).FillWidth()
			}
		})
	})
}

// mobileRelayStatusText is the relay row's one-line state. A relay that was
// enabled but has no live client (the mobile listener is off) reads 未启用,
// which is what the person can act on.
func (a *App) mobileRelayStatusText(t *ui.Theme) (string, ui.Color, *ui.SVG) {
	if !a.mobileHost.Config.Relay.Enabled {
		return "未启用", t.TextMuted, iconDot
	}
	if a.guiClient {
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
	if a.mobileHost.Relay == nil {
		if a.mobileHost.RelayErr != "" {
			return "连接失败", t.Danger, iconAlert
		}
		return "未启用", t.TextMuted, iconDot
	}
	if a.mobileHost.Relay.Connected() {
		return "已连接", t.Success, iconDot
	}
	if a.mobileHost.Relay.LastError() != "" || a.mobileHost.RelayErr != "" {
		return "连接失败", t.Danger, iconAlert
	}
	return "连接中", t.Warning, iconDot
}

// mobileStatusText is the settings row's one-line state: off, listening on
// the first LAN address, or how many phones are connected.
func (a *App) mobileStatusText(t *ui.Theme) (string, ui.Color, *ui.SVG) {
	if a.guiClient {
		link := a.remoteChatLinkForHost(a.localExecutionHostID())
		if link == nil || link.State() != remoteChatOnline {
			return "本机 host 未连接", t.Warning, iconAlert
		}
		if a.localMobile.state.Port == 0 {
			return "正在读取设置", t.TextMuted, iconDot
		}
	}
	if !a.mobileListening() {
		if a.mobileHost.Config.Enabled {
			return "未监听", t.Warning, iconAlert
		}
		return "未启用", t.TextMuted, iconDot
	}
	if n := a.mobileConnectedCount(); n > 0 {
		return fmt.Sprintf("已连接 %d 台", n), t.Success, iconDot
	}
	host := "127.0.0.1"
	if len(a.mobileHost.HostAddrs) > 1 {
		host = a.mobileHost.HostAddrs[0]
	}
	return fmt.Sprintf("监听中 · %s:%d", host, a.mobileHost.Config.Port), t.Success, iconDot
}

// mobilePairingView is the pairing modal: QR, URI with copy, device name,
// paired device list and reset with a second confirmation (spec 8.4).
func (a *App) mobilePairingView(c *ui.Context, width, height float32) {
	p := &a.mobilePairing
	managementDialog(c, &p.open, "mobile pairing dialog", func(panelWidth, panelHeight float32, panel ui.Element) {
		dialogHeader(c, iconPhone, "配对设备", "", "close pairing", func() { p.open = false })
		ui.Scroll(c).FillWidth().MaxHeight(panelHeight - 48).MinHeight(0).Label("pairing content").Children(func() {
			ui.Column(c).FillWidth().Gap(12).Children(func() {
				size := min(float32(220), max(float32(160), min(width, panelWidth)-90))
				if p.qr != nil {
					ui.Row(c).FillWidth().Children(func() {
						ui.Spacer(c)
						ui.Image(c, p.qr).Width(size).Height(size).Fit(ui.Contain).Radius(4).
							Label("pairing QR code")
						ui.Spacer(c)
					})
				} else {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconPhone).FontSize(36).TextColor(c.Theme().TextMuted)
						ui.Text(c, "新建设备后显示二维码").FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted)
					})
				}

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c, &p.uri).Label("pairing link").ReadOnly(true).
						FontSize(textSize(textCode, -1)).Font("monospace").TextColor(c.Theme().TextMuted).
						MinWidth(0).Grow(1).Height(26).Placeholder("先启用移动端连接")
					iconButton(c, iconClipboard, "copy pairing link", "复制配对链接", p.uri == "", func() {
						c.WriteClipboard(p.uri)
						c.Toast("已复制配对链接")
					})
				})

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconPhone).FontSize(13).TextColor(c.Theme().TextMuted).Width(18).Shrink(0)
					in := ui.TextInput(c, &p.deviceName).Label("device name").FontSize(textSize(textInterface, 0)).
						Placeholder("设备名称").BorderWidth(0.5).MinWidth(0).Grow(1).Height(26)
					if in.Submitted() {
						_ = a.newMobileDevice()
					}
					actionButton(c, actionPrimary, "新建设备", "new device",
						"创建配对链接与二维码", !a.mobileListening(), func() {
							_ = a.newMobileDevice()
						})
				})

				if p.err != "" {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconAlert).FontSize(12).TextColor(c.Theme().Danger).Width(18).Shrink(0)
						ui.Text(c, p.err).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().Danger).
							SingleLine().MinWidth(0).Grow(1).Tooltip(p.err)
					})
				}

				if len(a.mobileHost.Config.Devices) > 0 {
					dialogRule(c)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for _, device := range a.mobileHost.Config.Devices {
							d := device
							ui.Row(c).Key("mobile device " + d.ID).FillWidth().Gap(8).
								AlignItems(ui.Center).Children(func() {
								ui.Icon(c, iconPhone).FontSize(12).
									TextColor(c.Theme().TextMuted).Width(18).Shrink(0)
								ui.Text(c, d.Name).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1)
								ui.Text(c, mobileLastSeenLabel(d.LastSeen)).FontSize(textSize(textInterface, 0)).
									TextColor(c.Theme().TextMuted).Shrink(0)
								iconButton(c, iconTrash, "remove device "+d.Name,
									"移除 "+d.Name, false, func() { _ = a.removeMobileDevice(d.ID) })
							})
						}
					})
				}

				ui.Text(c, "手机用系统相机扫码。直连需要同一局域网或 Tailscale。").
					FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).SingleLine().
					MinWidth(0).Grow(1).Tooltip("配对链接包含密钥，不要发送给他人")
				if p.resetOpen && len(a.mobileHost.Config.Devices) > 0 {
					ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
						Background(c.Theme().Surface).BorderWidth(0.5).
						BorderColor(c.Theme().Border).Children(func() {
						ui.Text(c, fmt.Sprintf("移除全部 %d 台设备？", len(a.mobileHost.Config.Devices))).
							FontSize(textSize(textInterface, 1)).Bold().FillWidth()
						destructiveFooter(c, "cancel reset pairing", "重置", "confirm reset pairing",
							"移除全部配对设备，旧连接立即断开",
							"旧连接会立即断开，需要重新扫码配对", false,
							func() { p.resetOpen = false }, a.resetMobilePairing)
					})
				} else {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Spacer(c)
						b := ui.Button(c, "重置配对").FontSize(textSize(textInterface, 0)).Padding(4, 9).Radius(6).
							Label("reset pairing").Disabled(len(a.mobileHost.Config.Devices) == 0).
							Tooltip("移除全部配对设备，旧连接立即断开")
						if b.Clicked() {
							p.resetOpen = true
						}
					})
				}
			})
		})
	})
}

func (a *App) settingsChoices(c *ui.Context) {
	f := &a.settingsForm
	ui.Column(c).FillWidth().Gap(16).Children(func() {
		a.settingsFormRow(c, "model", "Model", func() {
			label := settingsModelLabel(f.modelChoice)
			color := c.Theme().Text
			if f.modelChoice == "default" {
				color = c.Theme().TextMuted
			}
			if ui.Select(c, &label, settingsModelLabels).Label("model").Tooltip("Model used for new chats").
				FontSize(textSize(textInterface, 1)).TextColor(color).
				BorderWidth(0.5).Background(c.Theme().Background).
				MinWidth(0).Grow(1).Height(30).Changed() {
				f.modelChoice = settingsModelValue(label)
				a.onModelChoiceChanged()
			}
		})
		if f.modelChoice == "custom" {
			a.settingsFormRow(c, "model id row", "Model ID", func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					in := ui.TextInput(c, &f.modelCustom).Label("model id").
						FontSize(textSize(textInterface, 1)).BorderWidth(0.5).
						MinWidth(0).Grow(1).Height(30)
					// Typing only edits the draft. Enter, blur and the check commit it.
					if in.Changed() {
						f.modelErr = ""
					}
					switch {
					case in.Submitted():
						a.applySettingsModel()
					case f.modelFocused && !in.Focused():
						a.applySettingsModel()
					}
					f.modelFocused = in.Focused()
					iconButton(c, iconCheck, "apply model", "Apply model", a.modelChoiceApplied(),
						func() { a.applySettingsModel() })
				})
				if f.modelErr != "" {
					settingsFormHelp(c, f.modelErr)
				}
			})
		}
		a.settingsFormRow(c, "theme", "Theme", func() {
			label := settingsThemeLabel(f.theme)
			if ui.Select(c, &label, settingsThemeLabels).Label("theme").Tooltip("Follow the system or pin light/dark").
				FontSize(textSize(textInterface, 1)).BorderWidth(0.5).
				Background(c.Theme().Background).
				MinWidth(0).Grow(1).Height(30).Changed() {
				f.theme = settingsThemeValue(label)
				a.applySettingsTheme()
			}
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
func settingsActionInk(t *ui.Theme, hovered bool) ui.Color {
	if hovered {
		return t.Text
	}
	return t.TextMuted.Mix(t.Text, 0.55)
}

// settingsIconButton is the settings rows' high-contrast glyph action, so
// reset and detect stay legible without turning the row into a button bar.
func settingsIconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).Disabled(disabled)
	ink := settingsActionInk(t, b.Hovered())
	b.Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(ink)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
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
	m.list = ui.ListState{}
	m.scrollTop = true
}

// Paths remain read-only and copyable, with the program and its actions
// above the value so long locations have the same room on every row.
func (a *App) settingsPathRow(c *ui.Context, ic *ui.SVG, name, target, fieldLabel, browseTip string, value *string, detect, reset func(), restart bool) {
	t := c.Theme()
	configured := strings.TrimSpace(*value) != ""
	a.settingsFormRow(c, name+" path row", pathName(name)+" 路径", func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip(fieldLabel)
			placeholder := "Auto-detect"
			if target == pathTargetGitHubRepos {
				placeholder = "Default ~/Develop"
			}
			color := t.TextMuted
			if configured {
				color = t.Text
			}
			field := ui.TextInputBase(c, value).Label(fieldLabel).ReadOnly(true).Placeholder(placeholder).
				FontSize(textSize(textInterface, 1)).Font("monospace").TextColor(color).
				BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).
				MinWidth(0).Grow(1).Height(30)
			if path := strings.TrimSpace(*value); path != "" {
				field.Tooltip(path)
			}
			settingsIconButton(c, iconFolder, "browse "+name, browseTip, false, func() {
				a.openSettingsFilePicker(target)
			})
			settingsIconButton(c, iconRefresh, "detect "+name, "Auto-detect "+pathName(name), false, detect)
			settingsIconButton(c, iconTrash, "reset "+name, "Reset "+pathName(name)+" to auto-detect", !configured, reset)
		})
		if restart {
			settingsFormHelp(c, "Applies after jijm restarts")
		} else if !configured {
			settingsFormHelp(c, "Leave blank to auto-detect")
		}
	})
}

// settingsProgramPaths is the 程序位置 page.
func (a *App) settingsProgramPaths(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(16).Label("program paths").Children(func() {
		a.settingsPathRow(c, iconServer, "hc", pathTargetHC, "hc path", "Choose the hc executable",
			&a.cfg.HCPath, a.detectHCPath, a.resetHCPath, a.runCtx == nil)
		a.settingsPathRow(c, iconTerminal, "claude", pathTargetClaude, "claude path", "Choose the claude executable",
			&a.cfg.ClaudePath,
			func() { a.detectPath(pathTargetClaude) },
			func() { a.resetPath(pathTargetClaude) }, true)
		settingsFormHelp(c, "Paths save immediately; claude CLI changes apply after jijm restarts")
		a.settingsTerminalPresetsSection(c)
	})
}

// settingsGitHubPaths is the GitHub page.
func (a *App) settingsGitHubPaths(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(16).Label("github paths").Children(func() {
		a.settingsPathRow(c, iconGithub, "gh", pathTargetGitHub, "gh path", "Choose the gh executable",
			&a.cfg.GitHubPath,
			func() { a.detectPath(pathTargetGitHub) },
			func() { a.resetPath(pathTargetGitHub) }, false)
		a.settingsPathRow(c, iconRepo, "repos", pathTargetGitHubRepos, "github repos path", "Choose the repos folder",
			&a.cfg.GitHubReposDir,
			func() { a.detectPath(pathTargetGitHubRepos) },
			func() { a.resetPath(pathTargetGitHubRepos) }, false)
		settingsFormHelp(c, "First-level folders in the repos folder are scanned; ~/Develop by default")
	})
}

// filePickerView is the local file chooser: directories open, a file is
// selected with one click, and the check writes it to the target's path.
func (a *App) filePickerView(c *ui.Context) {
	p := &a.settingsForm.picker
	// The shared picker draws every settings browse now; this local chooser
	// remains the fallback the direct openFilePicker calls and tests drive.
	if p.linked {
		return
	}
	name := a.pickerName()
	ui.Modal(c, &p.open, func() {
		dialogBody(c, dialogWidthContent, func() {
			t := c.Theme()

			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconFile).FontSize(18).TextColor(t.Accent).Label(name + " file picker")
				ui.Text(c, p.dir).FontSize(textSize(textCode, 0)).Font("monospace").SingleLine().Grow(1)
			})
			if p.selected != "" {
				ui.Text(c, p.selected).FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
					Font("monospace").SingleLine()
			}

			switch {
			case p.loading:
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					a.spinner(c, "file-picker", t.TextMuted)
				})
			case p.err != "":
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Tooltip(p.err)
					ui.Text(c, p.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().Grow(1)
					iconButton(c, iconRefresh, "retry "+name+" listing", "重试", false,
						a.requestFilePickerListing)
				})
			default:
				rows := a.filePickerRows()
				p.list.Key = func(i int) any { return rows[i].path }
				if p.list.Selected == nil {
					p.selectedRow = -1
					p.list.Selected = &p.selectedRow
				}
				if p.scrollTop {
					p.list.ScrollTo(0, ui.Start)
					p.scrollTop = false
				}
				p.builtRows = 0
				list := ui.List(c, &p.list, len(rows), func(i int) {
					p.builtRows++
					row := rows[i]
					a.filePickerRow(c, row.name, row.dir,
						!row.up && !row.dir && p.selected == row.path, row.enabled)
				}).MaxHeight(260).FillWidth()
				// A click chooses a row; only a file is the check button's
				// target. Directories are entered by Enter or a double click.
				if i := p.selectedRow; i >= 0 && i < len(rows) {
					if row := rows[i]; row.dir {
						p.selected = ""
					} else {
						p.selected = row.path
					}
				}
				if list.Submitted() {
					if i := p.selectedRow; i >= 0 && i < len(rows) {
						switch row := rows[i]; {
						case row.up:
							a.filePickerUp()
						case row.dir:
							a.filePickerEnter(row.name)
						default:
							a.filePickerSelect(row.name)
						}
					}
				}
			}

			ui.Row(c).Gap(4).Justify(ui.End).Children(func() {
				iconButton(c, iconUp, "up "+name+" directory", "上一级",
					filepath.Dir(p.dir) == p.dir || p.loading, a.filePickerUp)
				iconButton(c, iconRefresh, "refresh "+name+" directory", "刷新",
					p.loading, a.requestFilePickerListing)
				iconButton(c, iconCheck, "choose "+name+" file", "选择",
					p.loading || p.selected == "" || p.err != "", a.confirmFilePicker)
				iconButton(c, iconEsc, "close "+name+" file picker", "关闭", false,
					func() { p.open = false })
			})
		})
	})
}

// filePickerRow is one entry of the chooser's List. The List chooses the
// row and reports the submit; the row only shows the entry.
func (a *App) filePickerRow(c *ui.Context, name string, dir, selected, enabled bool) {
	t := c.Theme()
	ic := iconFile
	color := t.TextMuted
	if dir {
		ic = iconFolder
		color = t.Accent
	}
	b := ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.Start).
		Padding(3, 6).Gap(8).
		Label(a.pickerName() + " entry " + name).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		text := ui.Text(c, name).FontSize(textSize(textInterface, 0)).SingleLine()
		if selected {
			text.TextColor(t.Accent)
		}
	})
	if !enabled {
		b.Opacity(0.45)
	}
}
