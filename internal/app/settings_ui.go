package app

import (
	"fmt"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type filePickerViewState struct {
	list ui.ListState
}

func (s *filePickerViewState) initList(selected *int) {
	if s.list.Selected == nil {
		s.list.Selected = selected
	}
}

func (a *App) applyTheme(c *ui.Context) {
	setTextSizePreferences(a.cfg.Sizes)
	dark := c.Theme().Dark
	switch a.cfg.Theme {
	case "light":
		dark = false
	case "dark":
		dark = true
	}
	theme := *jui.LightAppearance
	if dark {
		theme = *jui.DarkAppearance
	}
	theme.Font = a.fontFamily(fontInterface)
	theme.FontSize = textSize(textBody, 0)
	c.SetTheme(&theme)
	a.applyTerminalFontSizes()
}

func (a *App) settingsView(c *ui.Context) {
	f := &a.settingsForm
	a.syncSettingsPickerMirror()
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
	a.pathPickerInSettings(c)
}

func (a *App) mobilePairingView(c *ui.Context, width, height float32) {
	p := &a.mobilePairing
	jui.ManagementDialog(c, &p.open, "mobile pairing dialog", func(panelWidth, panelHeight float32, panel ui.Element) {
		dialogHeader(c, jui.IconPhone, "配对设备", "", "close pairing", func() { p.open = false })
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
						ui.Icon(c, jui.IconPhone).FontSize(36).TextColor(c.Theme().TextMuted)
						ui.Text(c, "新建设备后显示二维码").FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted)
					})
				}

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c, &p.uri).Label("pairing link").ReadOnly(true).
						FontSize(textSize(textCode, -1)).Font("monospace").TextColor(c.Theme().TextMuted).
						MinWidth(0).Grow(1).Height(26).Placeholder("先启用移动端连接")
					jui.IconButton(c, jui.IconClipboard, "copy pairing link", "复制配对链接", p.uri == "", func() {
						c.WriteClipboard(p.uri)
						c.Toast("已复制配对链接")
					})
				})

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, jui.IconPhone).FontSize(13).TextColor(c.Theme().TextMuted).Width(18).Shrink(0)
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
						ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(c.Theme().Danger).Width(18).Shrink(0)
						ui.Text(c, p.err).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().Danger).
							SingleLine().MinWidth(0).Grow(1).Tooltip(p.err)
					})
				}

				if len(a.mobile.Devices) > 0 {
					jui.DialogRule(c)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for _, device := range a.mobile.Devices {
							d := device
							ui.Row(c).Key("mobile device " + d.ID).FillWidth().Gap(8).
								AlignItems(ui.Center).Children(func() {
								ui.Icon(c, jui.IconPhone).FontSize(12).
									TextColor(c.Theme().TextMuted).Width(18).Shrink(0)
								ui.Text(c, d.Name).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1)
								ui.Text(c, mobileLastSeenLabel(d.LastSeen)).FontSize(textSize(textInterface, 0)).
									TextColor(c.Theme().TextMuted).Shrink(0)
								jui.IconButton(c, jui.IconTrash, "remove device "+d.Name,
									"移除 "+d.Name, false, func() { _ = a.removeMobileDevice(d.ID) })
							})
						}
					})
				}

				ui.Text(c, "手机用系统相机扫码。直连需要同一局域网或 Tailscale。").
					FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).SingleLine().
					MinWidth(0).Grow(1).Tooltip("配对链接包含密钥，不要发送给他人")
				if p.resetOpen && len(a.mobile.Devices) > 0 {
					ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
						Background(c.Theme().Surface).BorderWidth(0.5).
						BorderColor(c.Theme().Border).Children(func() {
						ui.Text(c, fmt.Sprintf("移除全部 %d 台设备？", len(a.mobile.Devices))).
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
							Label("reset pairing").Disabled(len(a.mobile.Devices) == 0).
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

func (a *App) filePickerView(c *ui.Context) {
	p := &a.settingsForm.picker
	if p.linked {
		return
	}
	name := a.pickerName()
	ui.Modal(c, &p.open, func() {
		dialogBody(c, dialogWidthContent, func() {
			t := c.Theme()

			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconFile).FontSize(18).TextColor(t.Accent).Label(name + " file picker")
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
					ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger).Tooltip(p.err)
					ui.Text(c, p.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().Grow(1)
					jui.IconButton(c, jui.IconRefresh, "retry "+name+" listing", "重试", false,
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
				jui.IconButton(c, jui.IconUp, "up "+name+" directory", "上一级",
					filepath.Dir(p.dir) == p.dir || p.loading, a.filePickerUp)
				jui.IconButton(c, jui.IconRefresh, "refresh "+name+" directory", "刷新",
					p.loading, a.requestFilePickerListing)
				jui.IconButton(c, jui.IconCheck, "choose "+name+" file", "选择",
					p.loading || p.selected == "" || p.err != "", a.confirmFilePicker)
				jui.IconButton(c, jui.IconEsc, "close "+name+" file picker", "关闭", false,
					func() { p.open = false })
			})
		})
	})
}

func (a *App) filePickerRow(c *ui.Context, name string, dir, selected, enabled bool) {
	t := c.Theme()
	ic := jui.IconFile
	color := t.TextMuted
	if dir {
		ic = jui.IconFolder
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
