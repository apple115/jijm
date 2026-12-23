package app

import (
	"math"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	scrubEdgeWidth       float32 = 28
	scrubEdgeHeight      float32 = 112
	scrubEdgeBottom      float32 = 150
	scrubEdgeCenterY     float32 = scrubEdgeHeight / 2
	scrubHairlineWidth   float32 = 3.5
	scrubHairlineHeight  float32 = 56
	scrubStackWidth      float32 = 144
	scrubItemHeight      float32 = 40
	scrubItemGap         float32 = 8
	scrubCancelRightX    float32 = -6
	scrubCancelLeftX     float32 = -180
	scrubPullExpandDX    float32 = 14
	scrubScrollLockDY    float32 = 24
	scrubHoldExpandDelay         = 140 * time.Millisecond
)

type mobileScrubItem struct {
	id     string
	label  string
	icon   *ui.SVG
	dot    bool
	active bool
	run    func()
}

type mobileScrubState struct {
	expanded     bool
	activeIdx    int
	cancelReason string // "", "right", "outside"
	dragging     bool
	scrollLocked bool
	touchID      uint64
	hasTouch     bool
	lastTouchAt  time.Time
	startX       float32
	startY       float32
	curX         float32
	curY         float32
	holdSeq      int
}

func (a *App) mobileResetScrubber() {
	st := &a.mobileUI.scrubber
	lastTouch := st.lastTouchAt
	holdSeq := st.holdSeq + 1
	*st = mobileScrubState{
		activeIdx:   -1,
		lastTouchAt: lastTouch,
		holdSeq:     holdSeq,
	}
}

func mobileScrubResolve(curX, curY float32, itemCount int) (activeIdx int, cancelReason string) {
	if itemCount <= 0 {
		return -1, "outside"
	}
	stackH := float32(itemCount)*scrubItemHeight + float32(itemCount-1)*scrubItemGap
	topY := scrubEdgeCenterY - stackH/2
	bottomY := scrubEdgeCenterY + stackH/2

	if curX > scrubCancelRightX {
		return -1, "right"
	}
	if curX < scrubCancelLeftX || curY < topY-20 || curY > bottomY+20 {
		return -1, "outside"
	}
	slot := int((curY - topY) / (scrubItemHeight + scrubItemGap))
	if slot < 0 {
		slot = 0
	}
	if slot >= itemCount {
		slot = itemCount - 1
	}
	return slot, ""
}

func (a *App) mobileScrubItemsForRoute(route phoneRoute) []mobileScrubItem {
	switch route.kind {
	case phoneRouteChat:
		termCount := a.chatTerminalToggleSummary().count
		return []mobileScrubItem{
			{
				id:    "wb",
				label: i18n.T("Workbench", "工作区"),
				icon:  jui.IconFolder,
				run: func() {
					a.mobileUI.phoneWBTab = wbTabGit
					a.inspector.tab = inspectorGit
					a.git.open = true
					a.loadGit()
					a.phonePush(phoneRoute{kind: phoneRouteWorkbench, chatID: a.activeChatID})
					a.publishUI()
				},
			},
			{
				id:    "term",
				label: i18n.T("Terminal", "终端"),
				icon:  jui.IconTerminal,
				dot:   termCount > 0,
				run: func() {
					a.mobileTerminalEnsureOpen()
					a.phonePush(phoneRoute{kind: phoneRouteTerminal, chatID: a.activeChatID})
					a.publishUI()
				},
			},
			{
				id:    "cast",
				label: i18n.T("Remote", "远程控制"),
				icon:  jui.IconMonitor,
				run: func() {
					a.openScreenCast(a.mobilePrimaryHostID())
				},
			},
			{
				id:    "back",
				label: i18n.T("Back", "返回列表"),
				icon:  jui.IconChevronLeft,
				run:   a.phonePop,
			},
		}
	case phoneRouteList:
		if !a.mobileHasPairedHosts() && len(a.chats) <= 1 {
			return nil
		}
		return []mobileScrubItem{
			{
				id:    "proj",
				label: i18n.T("Projects", "切换项目"),
				icon:  jui.IconFolder,
				dot:   a.mobileUI.phoneProjectFilter != "",
				run: func() {
					a.mobileUI.phoneProjectSheet = true
					a.publishUI()
				},
			},
			{
				id:    "cast",
				label: i18n.T("Remote", "远程控制"),
				icon:  jui.IconMonitor,
				run: func() {
					a.openScreenCast(a.mobilePrimaryHostID())
				},
			},
			{
				id:     "bot",
				label:  "Bot",
				icon:   jui.IconBot,
				active: a.mobileUI.phoneTab == phoneTabBot,
				run: func() {
					a.mobileUI.phoneTab = phoneTabBot
					a.publishUI()
				},
			},
			{
				id:    "cron",
				label: i18n.T("Cron", "定时任务"),
				icon:  jui.IconClock,
				run: func() {
					a.ensureSchedulesPage()
					a.phonePush(phoneRoute{kind: phoneRouteCron})
					a.publishUI()
				},
			},
		}
	case phoneRouteTerminal:
		var out []mobileScrubItem
		_, b := a.activeChatTerminalBucket()
		if b != nil {
			limit := len(b.items)
			if limit > 3 {
				limit = 3
			}
			for i := 0; i < limit; i++ {
				entry := b.items[i]
				addr := entry.Address
				name := entry.Name
				if name == "" {
					name = addr
				}
				out = append(out, mobileScrubItem{
					id:     "tab." + addr,
					label:  name,
					icon:   jui.IconTerminal,
					dot:    entry.Status != "exited",
					active: addr == b.active,
					run: func() {
						a.selectChatTerminal(addr)
					},
				})
			}
			if len(b.items) < maxChatTerminals {
				out = append(out, mobileScrubItem{
					id:    "newTerm",
					label: i18n.T("+ Terminal", "新建终端"),
					icon:  jui.IconPlus,
					run:   a.newChatTerminal,
				})
			}
			if b.active != "" {
				activeAddr := b.active
				out = append(out, mobileScrubItem{
					id:    "closeTerm",
					label: i18n.T("Close", "关闭当前"),
					icon:  jui.IconClose,
					run: func() {
						a.closeChatTerminal(activeAddr)
					},
				})
			}
		}
		out = append(out, mobileScrubItem{
			id:    "back",
			label: i18n.T("Back", "返回对话"),
			icon:  jui.IconChevronLeft,
			run:   a.phonePop,
		})
		return out
	default:
		return nil
	}
}

func (a *App) mobileScrubBegin(x, y float32, items []mobileScrubItem) {
	if len(items) == 0 {
		return
	}
	st := &a.mobileUI.scrubber
	st.holdSeq++
	seq := st.holdSeq
	st.dragging = true
	st.expanded = false
	st.scrollLocked = false
	st.activeIdx = -1
	st.cancelReason = ""
	st.startX, st.startY = x, y
	st.curX, st.curY = x, y
	time.AfterFunc(scrubHoldExpandDelay, func() {
		a.submit(func() {
			cur := &a.mobileUI.scrubber
			if cur.holdSeq != seq || !cur.dragging || cur.scrollLocked || cur.expanded {
				return
			}
			cur.expanded = true
			cur.activeIdx, cur.cancelReason = mobileScrubResolve(cur.curX, cur.curY, len(items))
			mygo.Haptics.Light()
			a.publishUI()
		})
	})
}

func (a *App) mobileScrubMove(x, y float32, items []mobileScrubItem) {
	st := &a.mobileUI.scrubber
	if !st.dragging || len(items) == 0 {
		return
	}
	st.curX, st.curY = x, y
	if !st.expanded {
		dx := st.startX - x
		dy := float32(math.Abs(float64(y - st.startY)))
		if !st.scrollLocked && dx >= scrubPullExpandDX {
			st.expanded = true
			st.activeIdx, st.cancelReason = mobileScrubResolve(x, y, len(items))
			mygo.Haptics.Light()
			a.publishUI()
			return
		}
		if dy >= scrubScrollLockDY && dx < 10 {
			st.scrollLocked = true
		}
		return
	}
	nextIdx, nextCancel := mobileScrubResolve(x, y, len(items))
	if nextIdx != st.activeIdx || nextCancel != st.cancelReason {
		st.activeIdx = nextIdx
		st.cancelReason = nextCancel
		mygo.Haptics.Selection()
		a.publishUI()
	}
}

func (a *App) mobileScrubEnd(items []mobileScrubItem, canceled bool) {
	st := &a.mobileUI.scrubber
	if !st.dragging {
		return
	}
	var run func()
	if !canceled && st.expanded && st.cancelReason == "" && st.activeIdx >= 0 && st.activeIdx < len(items) {
		run = items[st.activeIdx].run
	}
	a.mobileResetScrubber()
	a.publishUI()
	if run != nil {
		mygo.Haptics.Medium()
		run()
	}
}

// mobileScrubberEdgeActive reports whether the right-edge scrubber shows
// on the current route: no other overlay is up, no text field is taking
// input, and the route has scrub actions.
func (a *App) mobileScrubberEdgeActive(focusTakesText func() bool) bool {
	if a.mobileUI.castOpen || a.mobileUI.sketchOpen || a.mobileUI.qrOpen || a.mobileUI.phoneProjectSheet {
		return false
	}
	if focusTakesText() {
		return false
	}
	return len(a.mobileScrubItemsForRoute(a.phoneTopRoute())) > 0
}

func (a *App) mobilePhoneScrubberOverlay() {
	c := ui.Current()
	rev := a.mobileUIRev()

	overlay := ui.Box().Style(
		s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(40),
	).PassThrough(func() bool {
		rev.Get()
		return !a.mobileUI.scrubber.expanded
	})

	overlay.Children(func() {
		ui.Dynamic(func() {
			rev.Get()
			if !a.mobileScrubberEdgeActive(c.FocusTakesText) {
				return
			}
			route := a.phoneTopRoute()
			items := a.mobileScrubItemsForRoute(route)
			st := a.mobileUI.scrubber
			expanded := st.expanded
			activeIdx := st.activeIdx
			cancelReason := st.cancelReason

			if expanded {
				isCancel := cancelReason != ""

				// Soft backdrop scrim keeps surrounding context visible.
				ui.Box().Style(
					s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
					s.Background(s.Palette.Background), s.Opacity(0.42),
				).OnClick(func() {
					a.mobileResetScrubber()
					a.publishUI()
				})

				// Right-edge safety rail: sliding back here cancels without firing.
				railBg := func() s.Color {
					if isCancel {
						return s.Palette.Danger.Mix(s.Palette.Background, 0.84)
					}
					return jui.GroupSurface(ui.Current().Theme())
				}
				railBorder := s.Palette.Border
				if isCancel {
					railBorder = s.Palette.Danger
				}
				ui.Box().Label("phone.scrubber.cancelRail").Style(
					s.Position(s.Absolute), s.Right(2), s.Bottom(106),
					s.Width(34), s.Height(200), s.Radius(14),
					s.Background(railBg), s.BorderWidth(1), s.BorderColor(railBorder),
					s.Align(s.Center), s.Justify(s.Center),
				).PassThrough(true)

				// Status badge directly above the compact floating stack.
				badgeText := i18n.T("Slide up/down", "上下搓动切换")
				badgeBg := s.Palette.Surface
				badgeFg := s.Palette.TextMuted
				switch {
				case cancelReason == "right":
					badgeText = i18n.T("× Release to cancel", "× 推回边缘 · 松手取消")
					badgeBg = s.Palette.Danger
					badgeFg = s.Palette.Background
				case cancelReason == "outside":
					badgeText = i18n.T("× Release to cancel", "× 滑离列表 · 松手取消")
					badgeBg = s.Palette.Danger
					badgeFg = s.Palette.Background
				case activeIdx >= 0 && activeIdx < len(items):
					badgeText = i18n.T("Release: ", "松手打开：") + items[activeIdx].label
					badgeBg = s.Palette.Success
					badgeFg = s.Palette.Background
				}
				ui.Row().Label("phone.scrubber.status").Style(
					s.Position(s.Absolute), s.Right(40), s.Bottom(314),
					s.Height(28), s.Padding(0, 12), s.Radius(14),
					s.Background(badgeBg), s.Align(s.Center), s.Justify(s.Center),
				).PassThrough(true).Children(func() {
					ui.Text(badgeText).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(badgeFg), s.SingleLine(true))
				})

				// Compact floating action stack centered vertically beside the hairline.
				ui.Column().Label("phone.scrubber.stack").Style(
					s.Position(s.Absolute), s.Right(40), s.Bottom(106),
					s.Height(200), s.Gap(scrubItemGap),
					s.Justify(s.Center), s.Align(s.End),
				).Children(func() {
					for idx, item := range items {
						entry := item
						selected := idx == activeIdx
						bg := func() s.Color {
							if selected {
								return s.Palette.Text
							}
							return jui.RaisedSurface(ui.Current().Theme())
						}
						fg := s.Palette.Text
						weight := s.Weight(500)
						marginRight := float32(0)
						opacity := float32(1)
						if selected {
							fg = s.Palette.Background
							weight = s.Weight(600)
							marginRight = 7
						} else if isCancel {
							fg = s.Palette.TextMuted
							opacity = 0.72
						}
						pill := ui.ButtonBase().Label("phone.scrubber.item."+entry.id).Style(
							s.Width(scrubStackWidth), s.Height(scrubItemHeight), s.Radius(scrubItemHeight/2),
							s.Padding(0, 14), s.Gap(8), s.Align(s.Center),
							s.MarginRight(marginRight), s.Opacity(opacity),
							s.Background(bg),
							s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						)
						pill.Children(func() {
							ui.Icon(entry.icon).Style(s.FontSize(14), s.TextColor(fg), s.NoShrink(true))
							ui.Text(entry.label).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true))
							if entry.dot || entry.active {
								dotColor := s.Palette.Success
								if selected {
									dotColor = s.Palette.Background
								}
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotColor), s.NoShrink(true))
							}
						})
						pill.OnClick(func() {
							a.mobileResetScrubber()
							a.publishUI()
							if entry.run != nil {
								entry.run()
							}
						})
					}
				})
			}

		})

		// The edge capture element lives outside the Dynamic above on
		// purpose: expanding the scrubber republishes, the Dynamic
		// rebuilds its subtree, and a rebuild destroys the node a finger
		// is currently captured by. The release would then never reach
		// mobileScrubEnd and the scrubber would stay expanded over the
		// page, eating every tap. The Show below only rebuilds the edge
		// when the scrubber's route appears or vanishes, never while a
		// finger is on it; the hairline inside re-renders on its own.
		edgeOn := sel(a, func() bool { return a.mobileScrubberEdgeActive(c.FocusTakesText) })
		ui.Show(edgeOn, func() {
			edge := ui.Box().Label("phone.scrubber.edge").Style(
				s.Position(s.Absolute), s.Right(0), s.Bottom(scrubEdgeBottom),
				s.Width(scrubEdgeWidth), s.Height(scrubEdgeHeight),
				s.Align(s.Center), s.Justify(s.End),
			)
			edge.Children(func() {
				ui.Dynamic(func() {
					rev.Get()
					if !a.mobileScrubberEdgeActive(c.FocusTakesText) {
						return
					}
					st := a.mobileUI.scrubber
					hasLiveTerm := a.phoneTopRoute().kind == phoneRouteChat && a.chatTerminalToggleSummary().count > 0
					ui.Column().Style(s.Gap(4), s.Align(s.Center), s.MarginRight(3)).PassThrough(true).Children(func() {
						if hasLiveTerm && !st.expanded {
							ui.Box().Style(s.Width(4.5), s.Height(4.5), s.Radius(2.25), s.Background(s.Palette.Success))
						}
						barColor := s.Palette.Text
						barOpacity := float32(0.34)
						if st.expanded {
							barOpacity = 0.8
							if st.cancelReason != "" {
								barColor = s.Palette.Danger
								barOpacity = 0.95
							}
						}
						ui.Box().Style(
							s.Width(scrubHairlineWidth), s.Height(scrubHairlineHeight),
							s.Radius(scrubHairlineWidth/2),
							s.Background(barColor), s.Opacity(barOpacity),
						)
					})
				})
			})
			edge.OnTouch(func(ev ui.Touch) {
				sc := &a.mobileUI.scrubber
				sc.lastTouchAt = time.Now()
				curItems := a.mobileScrubItemsForRoute(a.phoneTopRoute())
				switch ev.Phase {
				case ui.TouchBegan:
					if !sc.hasTouch {
						sc.hasTouch = true
						sc.touchID = ev.ID
						a.mobileScrubBegin(ev.X, ev.Y, curItems)
					}
				case ui.TouchMoved:
					if sc.hasTouch && sc.touchID == ev.ID {
						a.mobileScrubMove(ev.X, ev.Y, curItems)
					}
				case ui.TouchEnded:
					if sc.hasTouch && sc.touchID == ev.ID {
						sc.hasTouch = false
						a.mobileScrubEnd(curItems, false)
					}
				case ui.TouchCanceled:
					if sc.hasTouch && sc.touchID == ev.ID {
						sc.hasTouch = false
						a.mobileScrubEnd(curItems, true)
					}
				}
			})
			edge.OnPointer(func(ev ui.PointerEvent) {
				if time.Since(a.mobileUI.scrubber.lastTouchAt) < 500*time.Millisecond {
					return
				}
				curItems := a.mobileScrubItemsForRoute(a.phoneTopRoute())
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button == 0 {
						a.mobileScrubBegin(ev.X, ev.Y, curItems)
					}
				case ui.PointerMove:
					a.mobileScrubMove(ev.X, ev.Y, curItems)
				case ui.PointerRelease:
					a.mobileScrubEnd(curItems, false)
				case ui.PointerCancel:
					a.mobileScrubEnd(curItems, true)
				}
			})
		})
	})
}
