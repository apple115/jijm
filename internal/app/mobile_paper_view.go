package app

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/board"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobilePaperView(isIPad bool) {
	a.paper.ensureDefaults()
	a.ensurePaperLoaded()

	if isIPad {
		a.mobileIPadPaperWorkspace()
		return
	}
	a.mobilePhonePaperReader()
}

// mobilePaperChatWidth is the chat pane width inside the iPad paper split:
// ~36% of the paper host (full window for the sketch cover, window minus
// sidebar for the stage-body host), clamped to a readable 320...440pt so the
// chat column never squeezes into overflow or stretches across the window.
func (a *App) mobilePaperChatWidth(windowWidth float32) float32 {
	host := windowWidth
	if !a.mobileUI.sketchOpen && a.mobileUI.ipadSidebarOpen {
		host -= mobileIPadSidebarWidth
	}
	return min(440, max(320, host*0.36))
}

func (a *App) mobileIPadPaperWorkspace() {
	c := ui.Current()
	wide := sel(a, func() bool { return c.Size().Get().Width >= 980 })
	focus := sel(a, func() bool { return a.paper.ipadFocus })
	drawer := sel(a, func() bool { return a.paper.ipadChatDrawer })

	ui.Box().Label("ipad.paper.workspace").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(paperBgColor)).Children(func() {
		// Landscape >=980pt: fixed-width chat pane + Paper (or 100% Paper in Focus mode).
		// Portrait <980pt: 100% Paper with slide-over 400pt chat drawer.
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(func() bool { return wide.Get() && !focus.Get() }, func() {
				ui.Column().Label("ipad.paper.chatSplit").Style(
					s.Width(func() float32 { return a.mobilePaperChatWidth(c.Size().Get().Width) }), s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip),
					s.Background(s.Palette.Background),
					s.BorderWidth(0, 0.5, 0, 0), s.BorderColor(s.Palette.Border),
				).Children(func() {
					a.chatColumnContent()
				})
			})
			ui.Column().Label("ipad.paper.stage").Style(
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(paperBgColor),
			).Children(func() {
				a.mobilePaperTopBar(true)
				a.mobilePaperBody(true)
			})
		})

		// Portrait slide-over chat drawer (400pt + scrim).
		ui.Show(func() bool { return !wide.Get() && drawer.Get() }, func() {
			ui.Box().Label("ipad.paper.drawerScrim").Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				s.Background(s.RGBA(0, 0, 0, 0.25)),
			).OnClick(func() {
				a.paper.ipadChatDrawer = false
				a.publishUI()
			})
			ui.Column().Label("ipad.paper.chatDrawer").Style(
				jui.DrawerMotion(),
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Width(func() float32 { return min(float32(400), max(260, c.Size().Get().Width-24)) }),
				s.Background(s.Palette.Background),
				s.BorderWidth(0, 0, 0, 0.5), s.BorderColor(s.Palette.Border),
			).Children(func() {
				a.chatColumnContent()
			})
		})
	})
}

func (a *App) mobilePhonePaperReader() {
	ui.Column().Label("phone.paper.reader").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(paperBgColor)).Children(func() {
		a.mobilePaperTopBar(false)
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			a.mobilePaperBody(false)
			a.mobilePhoneRedPenCapsule()
		})
	})
}

func (a *App) mobilePaperTopBar(isIPad bool) {
	rev := sel(a, func() uint64 { return a.paper.rev })
	ui.DynamicOn(rev.Get, func(uint64) {
		ui.Row().Label("mobile.paper.topbar").Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space12), s.Gap(jui.Space4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			// Page tabs
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
				activeID := a.paper.deck.ActivePageID
				for i, p := range a.paper.deck.Pages {
					pg := p
					isActive := pg.ID == activeID || (activeID == "" && i == 0)
					prefix := "◇ "
					if pg.Kind == board.PageDoc {
						prefix = "¶ "
					}
					ui.ButtonBase().Label("mobile.paper.tab."+pg.ID).Style(
						s.Height(28), s.Padding(0, 10), s.Radius(jui.RadiusSM), s.Align(s.Center), s.NoShrink(true),
						s.When(isActive, s.Background(paperBgColor), s.BorderWidth(0.5), s.BorderColor(paperBorderColor)),
						s.When(!isActive, s.Background(s.Transparent)),
					).Children(func() {
						col := s.Palette.TextMuted
						if isActive {
							col = s.Palette.Text
						}
						ui.Text(prefix+pg.Title).Style(mobileFontSize(12), s.FontWeight(500), s.TextColor(col), s.SingleLine(true))
					}).OnClick(func() { a.paperSelectPage(pg.ID) })
				}
			})

			paperMiniBtn("+ 文档", "mobile.paper.newDoc", func() { a.paperCreatePage(board.PageDoc) })
			paperMiniBtn("+ 画板", "mobile.paper.newBoard", func() { a.paperCreatePage(board.PageBoard) })

			if a.paper.status != "" {
				dotCol := paperGreenColor
				if a.paper.pendingOutbox > 0 || a.paper.offline {
					dotCol = paperAmberColor
				}
				ui.Row().Style(s.Gap(3), s.Align(s.Center), s.Padding(0, 4), s.NoShrink(true)).Children(func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol))
					if isIPad {
						ui.Text(a.paper.status).Style(mobileFontSize(10.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					}
				})
			}

			if isIPad {
				size := ui.Current().Size()
				ui.Show(func() bool { return size.Get().Width >= 980 }, func() {
					label := i18n.T("Focus", "专注")
					if a.paper.ipadFocus {
						label = i18n.T("Split", "分栏")
					}
					paperMiniBtn(label, "ipad.paper.focus", func() {
						a.paper.ipadFocus = !a.paper.ipadFocus
						a.publishUI()
					})
				}, func() {
					paperMiniBtn(i18n.T("Chat", "对话"), "ipad.paper.drawer", func() {
						a.paper.ipadChatDrawer = !a.paper.ipadChatDrawer
						a.publishUI()
					})
				})
			}

			a.mobileIconButton(jui.IconRefresh, "mobile.paper.refresh", i18n.T("Sync", "同步"), nil, a.refreshPaper)
			a.mobileIconButton(jui.IconClose, "mobile.paper.close", i18n.T("Close", "关闭"), nil, func() {
				a.mobileSketch.confirmClear = false
				a.paper.phoneRedPen = false
				a.paper.ipadChatDrawer = false
				a.mobileUI.sketchOpen = false
				a.publishUI()
			})
		})
	})
}

func (a *App) mobilePaperBody(isIPad bool) {
	bodyKey := sel(a, func() string {
		p := a.paper.activePage()
		if p == nil {
			return "board:default"
		}
		return string(p.Kind) + ":" + p.ID
	})

	ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(paperBgColor)).Children(func() {
		ui.DynamicOn(bodyKey.Get, func(key string) {
			if page := a.paper.activePage(); page != nil && page.Kind == board.PageDoc {
				a.mobilePaperDocOverlay(page, isIPad)
				return
			}
			a.mobilePaperPencilSurface(isIPad)
		})
	})
}

func (a *App) mobilePaperDocOverlay(page *board.Page, isIPad bool) {
	redPen := sel(a, func() bool { return a.paper.phoneRedPen })
	canvas := a.ensureSketchCanvas()
	if canvas != nil {
		// On iPhone default to read-only so single-finger scroll never drops stray ink.
		if !isIPad {
			canvas.SetReadOnly(!a.paper.phoneRedPen)
			canvas.SetPencilOnly(false)
		} else {
			canvas.SetReadOnly(false)
			canvas.SetPencilOnly(a.mobileSketch.pencilOnly)
		}
	}

	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		// Native doc view (headings, markdown, interactive <ask> decision cards, comments)
		a.paperDocView(page)

		// PencilKit ink layer on top: pass-through while scrolling on iPhone.
		if canvas != nil {
			ui.Show(func() bool { return isIPad || redPen.Get() }, func() {
				ui.NativeView(canvas).Style(
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
				)
			})
		}

		if isIPad {
			a.mobileIPadPencilCapsule()
		}
	})
}

func (a *App) mobilePaperPencilSurface(isIPad bool) {
	st := &a.mobileSketch
	canvas := a.ensureSketchCanvas()
	if canvas != nil {
		if isIPad {
			canvas.SetReadOnly(false)
			canvas.SetPencilOnly(st.pencilOnly)
			canvas.SetToolStyle(st.tool, st.color, st.width)
		} else {
			canvas.SetReadOnly(!a.paper.phoneRedPen)
			canvas.SetPencilOnly(false)
			if a.paper.phoneRedPen {
				canvas.SetToolStyle("pen", "#C4342F", 3.0)
			}
		}
	}

	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(paperBgColor)).Children(func() {
		if canvas != nil {
			ui.NativeView(canvas).Style(s.Width(s.Fill), s.Height(s.Fill))
		} else {
			// Fallback: still renders existing Mac nodes + vector strokes cleanly!
			a.paperBoardView()
		}
		if isIPad {
			a.mobileIPadPencilCapsule()
		}
	})
}

func (a *App) mobileIPadPencilCapsule() {
	st := &a.mobileSketch
	rev := sel(a, func() uint64 { return a.paper.rev })
	canvas := st.canvas

	applyStyle := func() {
		if canvas != nil {
			canvas.SetToolStyle(st.tool, st.color, st.width)
			canvas.SetPencilOnly(st.pencilOnly)
		}
		a.paper.rev++
		a.publishUI()
	}

	ui.DynamicOn(rev.Get, func(uint64) {
		ui.Row().Label("ipad.pencil.capsule").Style(
			s.Position(s.Absolute), s.Bottom(20), s.Left(24), s.Right(24),
			s.Justify(s.Center), s.Align(s.Center),
		).Children(func() {
			ui.Row().Style(
				s.Padding(6, 10), s.Gap(6), s.Align(s.Center),
				s.Radius(jui.RadiusXL),
				s.Background(paperCardColor.Alpha(0.95)),
				s.BorderWidth(0.5), s.BorderColor(paperBorderColor),
				s.Shadow(s.BoxShadow{Y: 6, Blur: 22, Color: s.RGBA(27, 27, 24, 0.12)}),
			).Children(func() {
				paperToolBtn(i18n.T("Pen", "画笔"), st.tool == "pen", "", func() { st.tool = "pen"; applyStyle() })
				paperToolBtn(i18n.T("Pencil", "铅笔"), st.tool == "pencil", "", func() { st.tool = "pencil"; applyStyle() })
				paperToolBtn(i18n.T("Marker", "荧光"), st.tool == "highlighter", "", func() { st.tool = "highlighter"; applyStyle() })
				paperToolBtn(i18n.T("Eraser", "橡皮"), st.tool == "eraser", "", func() { st.tool = "eraser"; applyStyle() })

				ui.Box().Style(s.Width(1), s.Height(18), s.Background(paperBorderColor), s.Margin(0, 2))

				limit := 3
				if a.paper.colorExpanded {
					limit = len(paperPalette)
				}
				for _, sw := range paperPalette[:limit] {
					hex := sw.hex
					selColor := st.color == hex
					ui.ButtonBase().Label("ipad.color."+sw.name).Tooltip(sw.name).Style(
						s.Width(24), s.Height(24), s.Radius(12), s.Align(s.Center), s.Justify(s.Center),
						s.When(selColor, s.BorderWidth(1.5), s.BorderColor(paperTextColor)),
					).Children(func() {
						ui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.Background(s.Hex(hex)))
					}).OnClick(func() { st.color = hex; applyStyle() })
				}
				moreCol := "+"
				if a.paper.colorExpanded {
					moreCol = "−"
				}
				paperMiniBtn(moreCol, "ipad.color.expand", func() {
					a.paper.colorExpanded = !a.paper.colorExpanded
					a.paper.rev++
					a.publishUI()
				})

				ui.Box().Style(s.Width(1), s.Height(18), s.Background(paperBorderColor), s.Margin(0, 2))

				for _, w := range paperWidths {
					ww := w
					label := "1.5"
					if ww == 3 {
						label = "3"
					} else if ww == 6 {
						label = "6"
					}
					paperToolBtn(label, st.width == ww, "", func() { st.width = ww; applyStyle() })
				}

				ui.Box().Style(s.Width(1), s.Height(18), s.Background(paperBorderColor), s.Margin(0, 2))

				pencilLabel := i18n.T("Pencil only", "仅 Pencil")
				paperToolBtn(pencilLabel, st.pencilOnly, "", func() {
					st.pencilOnly = !st.pencilOnly
					applyStyle()
				})

				a.mobileIconButton(jui.IconUndo, "ipad.paper.undo", i18n.T("Undo", "撤销"), nil, func() {
					if canvas != nil {
						canvas.Undo()
					}
				})
				a.mobileIconButton(jui.IconRedo, "ipad.paper.redo", i18n.T("Redo", "重做"), nil, func() {
					if canvas != nil {
						canvas.Redo()
					}
				})
			})
		})
	})
}

func (a *App) mobilePhoneRedPenCapsule() {
	active := sel(a, func() bool { return a.paper.phoneRedPen })
	canvas := a.mobileSketch.canvas

	ui.Row().Label("phone.redpen.capsule").Style(
		s.Position(s.Absolute), s.Bottom(24), s.Right(18), s.Gap(8), s.Align(s.Center),
	).Children(func() {
		ui.Show(active, func() {
			a.mobileIconButton(jui.IconUndo, "phone.redpen.undo", i18n.T("Undo", "撤销"), nil, func() {
				if canvas != nil {
					canvas.Undo()
				}
			})
		})
		btn := ui.ButtonBase().Label("phone.redpen.toggle").Style(
			s.Height(42), s.Padding(0, 16), s.Radius(jui.RadiusXL),
			s.Align(s.Center), s.Justify(s.Center), s.Gap(6),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 16, Color: s.RGBA(27, 27, 24, 0.16)}),
			s.When(active.Get, s.Background(paperTextColor)),
			s.When(func() bool { return !active.Get() }, s.Background(paperRedColor)),
		)
		btn.Children(func() {
			ui.Text(func() string {
				if active.Get() {
					return i18n.T("Done", "完成")
				}
				return i18n.T("Pen", "画笔")
			}).Style(mobileFontSize(13.5), s.FontWeight(600), s.TextColor(paperCardColor), s.SingleLine(true))
		})
		btn.OnClick(func() {
			a.paper.phoneRedPen = !a.paper.phoneRedPen
			if cv := a.mobileSketch.canvas; cv != nil {
				cv.SetReadOnly(!a.paper.phoneRedPen)
				cv.SetPencilOnly(false)
				if a.paper.phoneRedPen {
					cv.SetToolStyle("pen", "#C4342F", 3.0)
				}
			}
			a.paper.rev++
			a.publishUI()
		})
	})
}

func (a *App) mobilePaperStatusText() string {
	if a.paper.pendingOutbox > 0 {
		return fmt.Sprintf("本地已保存 · 待同步 (%d)", a.paper.pendingOutbox)
	}
	return a.paper.status
}
