package app

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const mobileWideBreakpoint float32 = 720

// MobileView is the unified adaptive entry view shared by iPhone and iPad.
// Wide viewports (>= 720 DIP) render the iPad sidebar + stage workspace;
// compact viewports render the iPhone navigation stack + bottom dock.
func (a *App) MobileView() {
	c := ui.Current()
	a.uiCtx = c
	a.applyTheme()
	c.SetMenuPresentation(ui.PopoverMenus)
	a.installMotionToasts(c)

	isWide := sel(a, func() bool {
		return c.Size().Get().Width >= mobileWideBreakpoint
	})
	ui.Column().Label("mobile root").Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.DynamicOn(isWide.Get, func(wide bool) {
			if wide {
				a.mobileIPadView()
			} else {
				a.mobilePhoneView()
			}
		})

		a.mobileNoticeBanner()
		a.mobileQRScannerView()
		a.mobileScreenCastView()
		a.mobileSketchView()

		a.diagramView()
		a.imagePreviewView()
		a.renameView()
		a.confirmDeleteView()
		a.botGoalsView()
		a.newBotDialogView()
		a.botProjectsDialogView()
		// The motion tuning panel, on the same terms as desktop: it shows
		// only while Developer mode is on (see settingsDeveloper/mobile
		// settings), and writes the same tokens every helper here reads.
		a.motionTunerView()
	})
}

func (a *App) mobileNoticeBanner() {
	top := sel(a, func() string {
		if len(a.notices) > 0 {
			return a.notices[len(a.notices)-1].text
		}
		return ""
	})
	isErr := sel(a, func() bool {
		if len(a.notices) > 0 {
			return a.notices[len(a.notices)-1].isErr
		}
		return false
	})
	ui.Show(sel(a, func() bool { return top.Get() != "" }), func() {
		ui.Row().Label("mobile notice banner").Style(
			jui.BannerMotion(),
			s.Position(s.Absolute), s.Top(8), s.Left(12), s.Right(12),
			s.Padding(jui.Space12, jui.Space16), s.Radius(jui.RadiusMD), s.Gap(jui.Space8), s.Align(s.Center),
			s.Background(func() s.Color {
				if isErr.Get() {
					return s.Palette.Danger
				}
				return s.Palette.Surface
			}),
			s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Text(top).Style(
				s.Grow(1), s.MinWidth(0), mobileFontSize(13),
				s.TextColor(func() s.Color {
					if isErr.Get() {
						return s.Palette.Background
					}
					return s.Palette.Text
				}),
			)
		})
	})
}

func (a *App) mobileOfflineBanner() {
	offline := sel(a, func() bool {
		return a.mobileHasPairedHosts() && a.mobileConnectedHostCount() == 0
	})
	ui.Show(offline, func() {
		ui.Row().Label("mobile offline banner").Style(
			jui.BannerMotion(),
			s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
			s.Background(s.Palette.SurfaceHover),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Icon(jui.IconPlugOff).Style(s.FontSize(13), s.TextColor(s.Palette.Danger), s.NoShrink(true))
			ui.Text(i18n.T("No paired Mac is currently connected", "当前未连接到已配对的 Mac")).Style(
				s.Grow(1), s.MinWidth(0), mobileFontSize(12.5), s.TextColor(s.Palette.Text), s.SingleLine(true),
			)
			b := ui.ButtonBase().Label("mobile reconnect").Style(
				s.Height(26), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
				s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			)
			b.Children(func() {
				ui.Text(i18n.T("Retry", "重连")).Style(mobileFontSize(12), s.FontWeight(500), s.TextColor(s.Palette.Text))
			})
			b.OnClick(a.mobileReconnectAll)
		})
	})
}

func (a *App) mobileTerminalTabBar(showBack bool) {
	tabs := selFunc(a, func() chatTerminalTabList {
		_, b := a.activeChatTerminalBucket()
		if b == nil {
			return chatTerminalTabList{}
		}
		return chatTerminalTabList{
			items:    append([]chatTerminalInfo(nil), b.items...),
			active:   b.active,
			creating: b.creating,
		}
	}, sameChatTerminalTabList)

	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(s.Palette.Surface)).Children(func() {
		ui.Row().Label("mobile.terminal.tabBar").Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		).Children(func() {
			if showBack {
				a.mobileIconButton(jui.IconChevronLeft, "term.back", i18n.T("Back", "返回"), nil, a.phonePop)
			}
			ui.ScrollView().Style(
				s.Grow(1), s.MinWidth(0), s.Height(36),
				s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
				s.Gap(jui.Space8), s.Align(s.Center),
			).Children(func() {
				ui.Dynamic(func() {
					state := tabs.Get()
					if len(state.items) == 0 {
						ui.Text(i18n.T("Terminal", "终端")).Style(
							s.Padding(0, jui.Space4), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true),
						)
						return
					}
					for _, item := range state.items {
						entry := item
						selected := entry.Address == state.active
						name := entry.Name
						if name == "" {
							name = entry.Address
						}
						dotColor := s.Palette.Success
						if entry.Status == "exited" {
							dotColor = s.Palette.TextMuted
						}
						pill := ui.Row().Label("terminal tab "+name).Style(
							s.Height(30), s.Padding(0, jui.Space4, 0, jui.Space12), s.Radius(jui.RadiusLG), s.Gap(jui.Space4),
							s.Align(s.Center), s.NoShrink(true),
							s.Background(func() s.Color {
								if selected {
									return s.Palette.Text
								}
								return jui.ControlSurface(ui.Current().Theme())
							}),
						)
						pill.Children(func() {
							selBtn := ui.ButtonBase().KeepFocus().Label("select terminal "+entry.Address).Tooltip(entry.Cwd).Style(
								s.Height(30), s.Gap(jui.Space4), s.Align(s.Center),
							)
							selBtn.Children(func() {
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.Background(dotColor), s.NoShrink(true))
								fg := s.Palette.TextMuted
								weight := 500
								if selected {
									fg = s.Palette.Background
									weight = 600
								}
								ui.Text(name).Style(mobileFontSize(12.5), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true))
							})
							selBtn.OnClick(func() { a.selectChatTerminal(entry.Address) })

							closeBtn := ui.ButtonBase().KeepFocus().Label("close terminal "+entry.Address).
								Tooltip(i18n.T("Close terminal", "关闭终端")).Style(
								s.Width(20), s.Height(20), s.Radius(jui.RadiusMD), s.NoShrink(true),
								s.Align(s.Center), s.Justify(s.Center),
								s.Hover(s.Background(s.Palette.SurfacePressed)),
							)
							closeBtn.Children(func() {
								fg := s.Palette.TextMuted
								if selected {
									fg = s.Palette.Background
								}
								ui.Icon(jui.IconClose).Style(s.FontSize(10), s.TextColor(fg))
							})
							closeBtn.OnClick(func() { a.closeChatTerminal(entry.Address) })
						})
					}
				})
			})
			ui.Dynamic(func() {
				state := tabs.Get()
				disabled := state.creating || len(state.items) >= maxChatTerminals
				b := ui.ButtonBase().KeepFocus().Label("new chat terminal").
					Tooltip(i18n.T("New terminal", "新建终端")).Disabled(disabled).Style(
					s.Width(32), s.Height(32), s.Radius(jui.RadiusLG), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
					s.Hover(s.Background(s.Palette.SurfacePressed)),
					s.Disabled(s.Opacity(0.35)),
				)
				b.Children(func() {
					ui.Icon(jui.IconPlus).Style(s.FontSize(15), s.TextColor(s.Palette.Text))
				})
				b.OnClick(func() {
					if !disabled {
						a.newChatTerminal()
					}
				})
			})
		})
		mobileHairline(0)
	})
}

func (a *App) mobileTerminalAccessoryBar() {
	clusters := [][]struct {
		label string
		key   string
	}{
		{
			{"Esc", "esc"},
			{"Tab", "tab"},
		},
		{
			{"Ctrl+C", "ctrl+c"},
			{"Ctrl+D", "ctrl+d"},
			{"Ctrl+Z", "ctrl+z"},
			{"Ctrl+L", "ctrl+l"},
		},
		{
			{"←", "left"},
			{"↓", "down"},
			{"↑", "up"},
			{"→", "right"},
			{"Enter", "enter"},
		},
	}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(s.Palette.Surface)).Children(func() {
		mobileHairline(0)
		ui.Row().Label("terminal accessory bar").Style(
			s.Width(s.Fill), s.Height(42), s.NoShrink(true),
			s.Padding(0, jui.Space12, 0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		).Children(func() {
			ui.ScrollView().Style(
				s.Grow(1), s.MinWidth(0), s.Height(40),
				s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
				s.Padding(jui.Space4, jui.SpaceTight), s.Gap(jui.Space12), s.Align(s.Center),
			).Children(func() {
				for _, group := range clusters {
					ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						for _, item := range group {
							entry := item
							mobileKeyChip(entry.label, "term key "+entry.key, true, func() {
								a.sendActiveTerminalActionKey(entry.key)
							})
						}
					})
				}
			})
			kbBtn := ui.ButtonBase().KeepFocus().Label("term key focus").Tooltip(i18n.T("Show or hide keyboard", "显示或隐藏键盘")).Style(
				s.Height(30), s.Padding(0, jui.Space12), s.Radius(jui.RadiusLG), s.NoShrink(true),
				s.Background(s.Palette.Text),
				s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Opacity(0.88)),
			)
			kbBtn.Children(func() {
				ui.Text(i18n.T("Keyboard", "键盘")).Style(mobileFontSize(12), s.FontWeight(600), s.TextColor(s.Palette.Background), s.SingleLine(true))
			})
			kbBtn.OnClick(a.toggleActiveTerminalKeyboard)
		})
	})
}

type mobileChoice struct {
	value string
	label string
}

// mobileHairline renders a 1px horizontal divider, optionally indented so
// list dividers begin at the row text rather than underneath a leading icon.
func mobileHairline(insetLeft float32) {
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 0, 0, insetLeft)).Children(func() {
		jui.Hairline(s.Palette.Border, false)
	})
}

// mobileSectionGroup wraps related rows in a borderless pale fill with an
// optional quiet heading above. Inside a column with 4px horizontal padding,
// its 12px inner padding keeps text aligned on the screen's 16px left edge.
// The gap inside a group (8) stays clearly smaller than the gap between
// groups (the parent column's 20), so grouping reads from space alone and
// the fill never needs a border.
func mobileSectionGroup(title string, build func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
		if title != "" {
			ui.Text(title).Style(
				s.Padding(0, jui.Space12),
				mobileFontSize(12.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted),
			)
		}
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(jui.Space12), s.Radius(jui.RadiusMD), s.Gap(jui.Space8),
			s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
		).Children(build)
	})
}

// mobileSegmentedTrack renders mutually exclusive options inside a single
// borderless track with concentric active pill corners (10px outer, 7px inner).
func mobileSegmentedTrack(labelPrefix string, choices []mobileChoice, current func() string, pick func(string)) {
	mobileSegmentedTrackStyled(labelPrefix, choices, current, pick, true)
}

func mobileSegmentedTrackStyled(labelPrefix string, choices []mobileChoice, current func() string, pick func(string), grow bool) {
	trackStyle := s.Of(
		s.Radius(jui.RadiusMD), s.Padding(jui.Space4), s.Gap(jui.SpaceTight), s.Align(s.Center),
		s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
	)
	if grow {
		trackStyle = s.Of(trackStyle, s.Width(s.Fill))
	} else {
		trackStyle = s.Of(trackStyle, s.NoShrink(true))
	}
	// Four-way tracks (text-size presets) need a smaller label than
	// three-way ones so long words fit their narrower segments.
	labelSize := float32(12.5)
	if len(choices) > 3 {
		labelSize = 11.5
	}
	ui.Row().Style(trackStyle).Children(func() {
		for _, ch := range choices {
			entry := ch
			btnStyle := s.Of(
				s.Height(30), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(func() s.Color {
					if current() == entry.value {
						return s.Palette.Text
					}
					return s.Transparent
				}),
			)
			if grow {
				btnStyle = s.Of(btnStyle, s.Grow(1), s.MinWidth(0))
			} else {
				btnStyle = s.Of(btnStyle, s.NoShrink(true))
			}
			b := ui.ButtonBase().Label(labelPrefix + "." + entry.value).Style(btnStyle)
			b.Children(func() {
				// Segment labels stay fixed: scaling them truncates long
				// labels ("Extra large") inside the equal-width segments.
				ui.Text(entry.label).Style(
					s.FontSize(labelSize),
					s.FontWeight(func() s.Weight {
						if current() == entry.value {
							return s.Weight(600)
						}
						return s.Weight(500)
					}),
					s.TextColor(func() s.Color {
						if current() == entry.value {
							return s.Palette.Background
						}
						return s.Palette.TextMuted
					}),
					s.SingleLine(true),
				)
			})
			b.OnClick(func() { pick(entry.value) })
		}
	})
}

func mobileChoiceChip(text, label string, selected bool, fn func()) {
	fg := s.Palette.Text
	if selected {
		fg = s.Palette.Background
	}
	b := ui.ButtonBase().KeepFocus().Label(label).Style(
		s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusLG), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color {
			if selected {
				return s.Palette.Text
			}
			return jui.GroupSurface(ui.Current().Theme())
		}),
		s.When(selected, s.Hover(s.Opacity(0.88))),
		s.When(!selected, s.Hover(s.Background(s.Palette.SurfacePressed))),
	)
	b.Children(func() {
		ui.Text(text).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(fg), s.SingleLine(true))
	})
	b.OnClick(fn)
}

func mobileKeyChip(text, label string, mono bool, fn func()) {
	b := ui.ButtonBase().Label(label).Style(
		s.Height(30), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
		s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
		s.Hover(s.Background(s.Palette.SurfacePressed)),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	)
	b.Children(func() {
		txt := ui.Text(text).Style(mobileFontSize(12), s.TextColor(s.Palette.Text), s.SingleLine(true))
		if mono {
			txt.Style(s.Font("monospace"))
		}
	})
	b.OnClick(fn)
}

// mobileNewChatButton renders a header "+" button that opens a popover menu
// listing General (per host when multiple hosts are paired) and every work
// project, including projects that currently have no active chats.
func (a *App) mobileNewChatButton(label string) {
	a.mobileNewChatButtonWith(label, 34, 8, false, ui.Placement{Align: s.End})
}

func (a *App) mobileNewChatButtonWith(label string, size, radius float32, primary bool, placement ui.Placement) {
	bg := s.Transparent
	fg := s.Palette.Text
	hover := s.Hover(s.Background(s.Palette.SurfaceHover))
	if primary {
		bg = s.Palette.Text
		fg = s.Palette.Background
		hover = s.Hover(s.Opacity(0.88))
	}
	b := ui.ButtonBase().Label(label).Tooltip(i18n.T("New chat", "新建对话")).Style(
		s.Width(size), s.Height(size), s.Radius(radius),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(bg), hover,
	)
	b.Children(func() {
		ui.Icon(jui.IconPlus).Style(s.FontSize(17), s.TextColor(fg))
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		m.Style(jui.MenuStyleForPlacement(placement))
		if opts := a.newChatHostOptions(); len(opts) > 1 {
			for _, opt := range opts {
				hostID := opt.HostID
				m.Item(generalChatName() + " · " + opt.Name).Icon(jui.MenuIcon(jui.IconChat)).OnClick(func() {
					a.mobileNewChatOnHost("", hostID)
				})
			}
		} else {
			m.Item(generalChatName()).Icon(jui.MenuIcon(jui.IconChat)).OnClick(func() {
				a.mobileNewChat("")
			})
		}
		if projects := a.workProjects(); len(projects) > 0 {
			m.Separator()
			for _, p := range projects {
				projID := p.ID
				m.Item(p.Name).Icon(jui.MenuIcon(jui.IconFolder)).OnClick(func() {
					a.mobileNewChat(projID)
				})
			}
		}
	}, ui.PopoverMenuButtonOptions{Placement: placement})
}

func (a *App) mobileIconButton(icon *ui.SVG, label, tip string, active func() bool, fn func()) ui.Element {
	b := ui.ButtonBase().Label(label).Tooltip(tip).Style(
		s.Width(34), s.Height(34), s.Radius(jui.RadiusSM),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(func() s.Color {
			if active != nil && active() {
				return s.Palette.SurfaceHover
			}
			return s.Transparent
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	b.Children(func() {
		ui.Icon(icon).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
	})
	b.OnClick(fn)
	return b
}

func (a *App) mobilePillButton(text, label string, primary bool, fn func()) ui.Element {
	return a.mobilePillButtonDyn(func() string { return text }, label, primary, fn)
}

func (a *App) mobilePillButtonDyn(text func() string, label string, primary bool, fn func()) ui.Element {
	fg := s.Palette.Text
	if primary {
		fg = s.Palette.Background
	}
	b := ui.ButtonBase().Label(label).Style(
		s.Height(36), s.Padding(0, jui.Space16), s.Radius(jui.RadiusSM),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(func() s.Color {
			if primary {
				return s.Palette.Text
			}
			return jui.GroupSurface(ui.Current().Theme())
		}),
		s.When(primary, s.Hover(s.Opacity(0.88))),
		s.When(!primary, s.Hover(s.Background(s.Palette.SurfacePressed))),
	)
	b.Children(func() {
		ui.Text(text).Style(mobileFontSize(13.5), s.FontWeight(500), s.TextColor(fg), s.SingleLine(true))
	})
	b.OnClick(fn)
	return b
}

// mobileStatusDot is the one status mark shared by the iPad sidebar and
// the settings host rows: a 7px disc whose colour carries the state, with
// the words beside it wherever the row has room for them.
func mobileStatusDot(color s.Color) {
	ui.Box().Style(s.Width(7), s.Height(7), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(color))
}

// mobileFact is one short fact in a fact block: a quiet label above its
// value. The label stays only where the value alone is ambiguous (an ID,
// a pairing date); a value that says what it is takes no fact wrapper.
type mobileFact struct {
	label string
	value string
	mono  bool
}

// mobileFactBlock lays short facts of one kind side by side in aligned
// columns, label above value, with no box around the block. It replaces
// the one-fact-per-row "Label: value" list: three facts read as one unit.
// Long text never goes through here; it takes a full row (see the settings
// host detail, where addresses and errors sit under their own label).
func mobileFactBlock(facts ...mobileFact) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space16), s.Align(s.Start)).Children(func() {
		for _, f := range facts {
			fact := f
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
				ui.Text(fact.label).Style(mobileFontSize(11.5), s.FontWeight(500), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				// No SingleLine: at phone widths a long ID wraps inside its column
				// instead of being cut.
				v := ui.Text(fact.value).Style(mobileFontSize(12.5), s.TextColor(s.Palette.Text))
				if fact.mono {
					v.Style(s.Font("monospace"), mobileMonoFontSize(11.5))
				}
			})
		}
	})
}

func mobileArchivedChats(chats []*chatState) []*chatState {
	out := make([]*chatState, 0)
	for _, ch := range chats {
		if ch != nil && chatArchived(ch) {
			out = append(out, ch)
		}
	}
	sortChatsByRecency(out)
	return out
}

func mobileChatTitle(c *chatState) string {
	if c == nil {
		return ""
	}
	if c.meta.Title != "" {
		return c.meta.Title
	}
	return i18n.T("New chat", "新对话")
}

func mobileSameStrings(x, y []string) bool {
	return slices.Equal(x, y)
}

func (a *App) mobileUIRev() *ui.Memo[uint64] {
	a.initUIRev()
	return a.uiRev.Select(func(v *uint64) uint64 { return *v })
}
