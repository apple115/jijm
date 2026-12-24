package app

import (
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	scrubEdgeWidth        float32 = 30
	scrubEdgeHeight       float32 = 132
	scrubEdgeBottom       float32 = 148
	scrubHairlineWidth    float32 = 3.5
	scrubHairlineHeight   float32 = 56
	scrubMenuWidth        float32 = 176
	scrubMenuRight        float32 = 10
	scrubMenuPad          float32 = 6
	scrubRowHeight        float32 = 42
	scrubSepHeight        float32 = 7
	scrubHorizCancelLeft  float32 = 90
	scrubHorizCancelRight float32 = 24
)

var scrubDwellDelay = 650 * time.Millisecond

type mobileScrubItem struct {
	id       string
	label    string
	icon     *ui.SVG
	dot      bool
	active   bool
	subItems func() []mobileScrubItem
	run      func()
}

type mobileVMenuRect struct {
	Top        float32
	Height     float32
	Left       float32
	Right      float32
	ItemCount  int
	CancelSlot int
	IsLevel2   bool
}

type mobileScrubState struct {
	expanded     bool
	dragging     bool
	level        int // 1 or 2
	subTitle     string
	activeIdx    int // -1 = cancel row
	menu         mobileVMenuRect
	curX         float32
	curY         float32
	viewW        float32
	viewH        float32
	items        []mobileScrubItem
	dwellIdx     int
	dwellElapsed time.Duration
	dwellLoop    *ui.FrameLoop
	dwellProg    *ui.Signal[float32]
	touchID      uint64
	hasTouch     bool
	lastTouchAt  time.Time
}

func (a *App) mobileResetScrubber() {
	st := &a.mobileUI.scrubber
	lastTouch := st.lastTouchAt
	dwellLoop := st.dwellLoop
	dwellProg := st.dwellProg
	if dwellLoop != nil {
		dwellLoop.Stop()
	}
	if dwellProg != nil {
		dwellProg.Set(0)
	}
	*st = mobileScrubState{
		level:       1,
		activeIdx:   -1,
		dwellIdx:    -1,
		dwellLoop:   dwellLoop,
		dwellProg:   dwellProg,
		lastTouchAt: lastTouch,
	}
}

func scrubClamp(v, lo, hi float32) float32 {
	if lo > hi {
		return (lo + hi) / 2
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func mobileVMenuMaxItems(viewH float32) int {
	if viewH <= 0 {
		viewH = 844
	}
	avail := viewH - 116 - scrubMenuPad*2 - scrubRowHeight - scrubSepHeight*2
	n := int(avail / scrubRowHeight)
	if n < 4 {
		return 4
	}
	return n
}

func mobileVMenuCancelBounds(m mobileVMenuRect) (cancelStart, cancelEnd, afterStart float32) {
	if m.CancelSlot <= 0 {
		cancelStart = 0
		cancelEnd = scrubRowHeight
		afterStart = scrubRowHeight + scrubSepHeight
		return
	}
	if m.CancelSlot >= m.ItemCount {
		cancelStart = float32(m.ItemCount)*scrubRowHeight + scrubSepHeight
		cancelEnd = cancelStart + scrubRowHeight
		afterStart = cancelEnd
		return
	}
	cancelStart = float32(m.CancelSlot)*scrubRowHeight + scrubSepHeight
	cancelEnd = cancelStart + scrubRowHeight
	afterStart = cancelEnd + scrubSepHeight
	return
}

// mobileVMenuLayout computes the right-edge vertical column geometry.
// Level 1 anchors the bottom × cancel row on the press point so items fan
// upward along the thumb's reach. Level 2 puts the neutral × cancel row at
// the top when short, or places it right under the finger between items
// above and below when tall so the full vertical screen can be used safely.
func mobileVMenuLayout(ay, viewW, viewH float32, itemCount int, isLevel2 bool) mobileVMenuRect {
	if viewW <= 0 {
		viewW = 390
	}
	if viewH <= 0 {
		viewH = 844
	}
	if itemCount <= 0 {
		return mobileVMenuRect{IsLevel2: isLevel2}
	}
	minTop := float32(58)
	maxBottom := viewH - 58
	right := viewW - scrubMenuRight
	left := right - scrubMenuWidth
	if !isLevel2 {
		menuH := scrubMenuPad*2 + float32(itemCount+1)*scrubRowHeight + scrubSepHeight
		top := scrubClamp(ay-menuH+scrubMenuPad+scrubRowHeight/2, minTop, maxBottom-menuH)
		return mobileVMenuRect{
			Top:        top,
			Height:     menuH,
			Left:       left,
			Right:      right,
			ItemCount:  itemCount,
			CancelSlot: itemCount,
			IsLevel2:   false,
		}
	}
	menuH1 := scrubMenuPad*2 + float32(itemCount+1)*scrubRowHeight + scrubSepHeight
	top1 := scrubClamp(ay-scrubMenuPad-scrubRowHeight/2, minTop, maxBottom-menuH1)
	if itemCount <= 1 || (ay >= top1+scrubMenuPad-4 && ay <= top1+scrubMenuPad+scrubRowHeight+4) {
		return mobileVMenuRect{
			Top:        top1,
			Height:     menuH1,
			Left:       left,
			Right:      right,
			ItemCount:  itemCount,
			CancelSlot: 0,
			IsLevel2:   true,
		}
	}
	menuH2 := scrubMenuPad*2 + float32(itemCount+1)*scrubRowHeight + scrubSepHeight*2
	top2 := scrubClamp(ay-menuH2/2, minTop, maxBottom-menuH2)
	cancelSlot := int((ay - (top2 + scrubMenuPad) - scrubSepHeight) / scrubRowHeight)
	if cancelSlot < 1 {
		cancelSlot = 1
	}
	if cancelSlot >= itemCount {
		cancelSlot = itemCount - 1
	}
	cancelMid := scrubMenuPad + float32(cancelSlot)*scrubRowHeight + scrubSepHeight + scrubRowHeight/2
	top2 = scrubClamp(ay-cancelMid, minTop, maxBottom-menuH2)
	return mobileVMenuRect{
		Top:        top2,
		Height:     menuH2,
		Left:       left,
		Right:      right,
		ItemCount:  itemCount,
		CancelSlot: cancelSlot,
		IsLevel2:   true,
	}
}

// mobileVMenuResolve returns the highlighted item index, or -1 when the
// finger rests on the cancel row, separators, or outside the column bounds.
func mobileVMenuResolve(x, y float32, m mobileVMenuRect) int {
	if m.ItemCount <= 0 {
		return -1
	}
	if x < m.Left-scrubHorizCancelLeft || x > m.Right+scrubHorizCancelRight {
		return -1
	}
	relY := y - (m.Top + scrubMenuPad)
	_, _, afterStart := mobileVMenuCancelBounds(m)
	if m.CancelSlot > 0 {
		beforeEnd := float32(m.CancelSlot) * scrubRowHeight
		if relY >= -14 && relY < beforeEnd {
			cy := relY
			if cy < 0 {
				cy = 0
			}
			idx := int(cy / scrubRowHeight)
			if idx < 0 {
				return 0
			}
			if idx >= m.CancelSlot {
				return m.CancelSlot - 1
			}
			return idx
		}
	}
	if m.CancelSlot < m.ItemCount {
		afterCount := m.ItemCount - m.CancelSlot
		if relY >= afterStart && relY < afterStart+float32(afterCount)*scrubRowHeight+14 {
			idx := m.CancelSlot + int((relY-afterStart)/scrubRowHeight)
			if idx < m.CancelSlot {
				return m.CancelSlot
			}
			if idx >= m.ItemCount {
				return m.ItemCount - 1
			}
			return idx
		}
	}
	return -1
}

func (a *App) mobileScrubTerminalTabs(limit int, onSelect func(addr string)) []mobileScrubItem {
	_, b := a.activeChatTerminalBucket()
	if b == nil || len(b.items) == 0 || limit <= 0 {
		return nil
	}
	indices := make([]int, 0, limit)
	if len(b.items) <= limit {
		for i := range b.items {
			indices = append(indices, i)
		}
	} else {
		activeIdx := -1
		for i, item := range b.items {
			if item.Address == b.active {
				activeIdx = i
				break
			}
		}
		indices = append(indices, 0)
		if activeIdx > 0 && len(indices) < limit {
			indices = append(indices, activeIdx)
		}
		for i := 1; i < len(b.items) && len(indices) < limit; i++ {
			if i == activeIdx {
				continue
			}
			indices = append(indices, i)
		}
	}
	out := make([]mobileScrubItem, 0, len(indices))
	for _, idx := range indices {
		entry := b.items[idx]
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
				onSelect(addr)
			},
		})
	}
	return out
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
				subItems: func() []mobileScrubItem {
					termLimit := maxChatTerminals
					if cap := mobileVMenuMaxItems(a.mobileUI.scrubber.viewH) - 2; cap < termLimit {
						termLimit = cap
					}
					subs := a.mobileScrubTerminalTabs(termLimit, func(addr string) {
						a.selectChatTerminal(addr)
						a.phonePush(phoneRoute{kind: phoneRouteTerminal, chatID: a.activeChatID})
						a.publishUI()
					})
					_, b := a.activeChatTerminalBucket()
					if b == nil || len(b.items) < maxChatTerminals {
						subs = append(subs, mobileScrubItem{
							id:    "newTerm",
							label: i18n.T("+ New", "+ 新建终端"),
							icon:  jui.IconPlus,
							run: func() {
								a.newChatTerminal()
								a.phonePush(phoneRoute{kind: phoneRouteTerminal, chatID: a.activeChatID})
								a.publishUI()
							},
						})
					}
					subs = append(subs, mobileScrubItem{
						id:    "stay",
						label: i18n.T("Stay", "留在对话"),
						icon:  jui.IconChat,
					})
					return subs
				},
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
		var projSub func() []mobileScrubItem
		if len(a.historyGroups()) > 0 {
			projSub = func() []mobileScrubItem {
				groups := a.historyGroups()
				if len(groups) == 0 {
					return nil
				}
				subs := []mobileScrubItem{
					{
						id:    "p:all",
						label: i18n.T("All projects", "全部项目"),
						icon:  jui.IconProjects,
						dot:   a.mobileUI.phoneProjectFilter == "",
						run: func() {
							a.mobileUI.phoneArchive = false
							a.mobileUI.phoneTab = phoneTabChat
							a.mobileSetPhoneProjectFilter("")
						},
					},
				}
				maxTotal := mobileVMenuMaxItems(a.mobileUI.scrubber.viewH)
				maxGroups := maxTotal - 1
				hasMore := len(groups) > maxGroups
				limit := len(groups)
				if hasMore {
					limit = maxGroups - 1
				}
				for i := 0; i < limit; i++ {
					g := groups[i]
					gk := g.projectID
					if gk == "" {
						gk = "general"
					}
					label := g.name
					if label == "" {
						label = i18n.T("General", "通用")
					}
					subs = append(subs, mobileScrubItem{
						id:    "p:" + gk,
						label: label,
						icon:  jui.IconFolder,
						dot:   a.mobileUI.phoneProjectFilter == gk,
						run: func() {
							a.mobileUI.phoneArchive = false
							a.mobileUI.phoneTab = phoneTabChat
							a.mobileSetPhoneProjectFilter(gk)
						},
					})
				}
				if hasMore {
					subs = append(subs, mobileScrubItem{
						id:    "p:more",
						label: i18n.T("More projects…", "更多项目…"),
						icon:  jui.IconMore,
						run: func() {
							a.mobileUI.phoneProjectSheet = true
							a.publishUI()
						},
					})
				}
				return subs
			}
		}
		return []mobileScrubItem{
			{
				id:       "proj",
				label:    i18n.T("Projects", "切换项目"),
				icon:     jui.IconFolder,
				dot:      a.mobileUI.phoneProjectFilter != "",
				subItems: projSub,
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
		termLimit := maxChatTerminals
		if cap := mobileVMenuMaxItems(a.mobileUI.scrubber.viewH) - 3; cap < termLimit {
			termLimit = cap
		}
		out := a.mobileScrubTerminalTabs(termLimit, a.selectChatTerminal)
		_, b := a.activeChatTerminalBucket()
		if b != nil {
			if len(b.items) < maxChatTerminals {
				out = append(out, mobileScrubItem{
					id:    "newTerm",
					label: i18n.T("+ New", "+ 新建终端"),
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
	case phoneRouteWorkbench:
		termCount := a.chatTerminalToggleSummary().count
		return []mobileScrubItem{
			{
				id:    "back",
				label: i18n.T("Back", "返回对话"),
				icon:  jui.IconChevronLeft,
				run:   a.phonePop,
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
				id:    "list",
				label: i18n.T("Chats", "首页列表"),
				icon:  jui.IconChat,
				run: func() {
					a.phonePush(phoneRoute{kind: phoneRouteList})
					a.publishUI()
				},
			},
		}
	default:
		return nil
	}
}

func (a *App) mobileScrubClearDwell() {
	st := &a.mobileUI.scrubber
	st.dwellIdx = -1
	st.dwellElapsed = 0
	if st.dwellLoop != nil {
		st.dwellLoop.Stop()
	}
	if st.dwellProg != nil {
		st.dwellProg.Set(0)
	}
}

func (a *App) mobileScrubStartDwell(idx int) {
	st := &a.mobileUI.scrubber
	if st.level != 1 || idx < 0 || idx >= len(st.items) || st.items[idx].subItems == nil {
		return
	}
	st.dwellIdx = idx
	st.dwellElapsed = 0
	if st.dwellProg != nil {
		st.dwellProg.Set(0)
	}
	if st.dwellLoop != nil {
		st.dwellLoop.Start()
	}
}

func (a *App) mobileScrubEnterLevel2(idx int) {
	st := &a.mobileUI.scrubber
	if !st.dragging || !st.expanded || st.level != 1 || idx < 0 || idx >= len(st.items) || st.items[idx].subItems == nil {
		a.mobileScrubClearDwell()
		return
	}
	parent := st.items[idx]
	subs := parent.subItems()
	if len(subs) == 0 {
		a.mobileScrubClearDwell()
		return
	}
	a.mobileScrubClearDwell()
	st.level = 2
	st.subTitle = parent.label
	st.items = subs
	st.menu = mobileVMenuLayout(st.curY, st.viewW, st.viewH, len(subs), true)
	st.activeIdx = -1
	mygo.Haptics.Light()
	a.publishUI()
}

func (a *App) mobileScrubBegin(x, y, viewW, viewH float32, items []mobileScrubItem) {
	if len(items) == 0 {
		return
	}
	a.mobileScrubClearDwell()
	st := &a.mobileUI.scrubber
	st.dragging = true
	st.expanded = true
	st.level = 1
	st.subTitle = ""
	st.items = items
	st.viewW = viewW
	st.viewH = viewH
	st.curX = x
	st.curY = y
	st.menu = mobileVMenuLayout(y, viewW, viewH, len(items), false)
	st.activeIdx = mobileVMenuResolve(x, y, st.menu)
	mygo.Haptics.Light()
	a.publishUI()
}

func (a *App) mobileScrubMove(x, y float32) {
	st := &a.mobileUI.scrubber
	if !st.dragging || !st.expanded || len(st.items) == 0 {
		return
	}
	st.curX, st.curY = x, y
	nextIdx := mobileVMenuResolve(x, y, st.menu)
	if nextIdx == st.activeIdx {
		return
	}
	st.activeIdx = nextIdx
	a.mobileScrubClearDwell()
	if nextIdx >= 0 && st.level == 1 && st.items[nextIdx].subItems != nil {
		a.mobileScrubStartDwell(nextIdx)
	}
	mygo.Haptics.Selection()
	a.publishUI()
}

func (a *App) mobileScrubEnd(canceled bool) {
	st := &a.mobileUI.scrubber
	if !st.dragging {
		return
	}
	var run func()
	if !canceled && st.expanded && st.activeIdx >= 0 && st.activeIdx < len(st.items) {
		run = st.items[st.activeIdx].run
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
	if a.mobileUI.castOpen || a.mobileUI.sketchOpen || a.mobileUI.qrOpen ||
		a.mobileUI.phoneProjectSheet || a.mobileUI.phoneChatActionID != "" {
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

	if prev := a.mobileUI.scrubber.dwellLoop; prev != nil {
		prev.Stop()
	}
	dwellProg := ui.NewSignal(float32(0))
	dwellLoop := ui.OnFrame(func(f ui.Frame) bool {
		st := &a.mobileUI.scrubber
		if !st.dragging || !st.expanded || st.level != 1 || st.dwellIdx < 0 || st.dwellIdx >= len(st.items) {
			st.dwellIdx = -1
			st.dwellElapsed = 0
			dwellProg.Set(0)
			return false
		}
		if st.items[st.dwellIdx].subItems == nil {
			st.dwellIdx = -1
			st.dwellElapsed = 0
			dwellProg.Set(0)
			return false
		}
		st.dwellElapsed += f.Delta
		if st.dwellElapsed >= scrubDwellDelay {
			idx := st.dwellIdx
			dwellProg.Set(0)
			a.mobileScrubEnterLevel2(idx)
			return false
		}
		p := float32(st.dwellElapsed) / float32(scrubDwellDelay)
		if p < 0 {
			p = 0
		} else if p > 1 {
			p = 1
		}
		dwellProg.Set(p)
		return true
	})
	if a.mobileUI.scrubber.dwellIdx < 0 {
		dwellLoop.Stop()
	}
	a.mobileUI.scrubber.dwellLoop = dwellLoop
	a.mobileUI.scrubber.dwellProg = dwellProg

	overlay := ui.Box().Style(
		s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(40),
	).PassThrough(func() bool {
		rev.Get()
		return !a.mobileUI.scrubber.expanded
	})

	overlay.Children(func() {
		ui.Dynamic(func() {
			rev.Get()
			st := a.mobileUI.scrubber
			if !st.expanded {
				return
			}
			if !a.mobileScrubberEdgeActive(c.FocusTakesText) {
				return
			}
			items := st.items
			if len(items) == 0 || st.menu.ItemCount != len(items) {
				return
			}
			activeIdx := st.activeIdx
			isCancel := activeIdx == -1

			// Soft backdrop scrim keeps surrounding context readable.
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Background(s.Palette.Background), s.Opacity(0.42),
			).OnClick(func() {
				a.mobileResetScrubber()
				a.publishUI()
			})

			renderCancelRow := func() {
				label := i18n.T("Cancel", "取消")
				if st.level == 2 && st.subTitle != "" {
					label = st.subTitle + " · " + label
				}
				bg := func() s.Color {
					if isCancel {
						return s.Palette.Danger
					}
					return s.Transparent
				}
				fg := s.Palette.TextMuted
				weight := s.Weight(500)
				if isCancel {
					fg = s.Palette.Background
					weight = s.Weight(600)
				}
				cancelBtn := ui.ButtonBase().Label("phone.scrubber.cancel").Style(
					s.Width(s.Fill), s.Height(scrubRowHeight), s.Radius(jui.RadiusLG),
					s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center), s.Justify(s.Start),
					s.Background(bg),
				)
				cancelBtn.Children(func() {
					ui.Icon(jui.IconClose).Style(s.FontSize(13.5), s.TextColor(fg), s.NoShrink(true))
					ui.Text(label).Style(
						s.Grow(1), s.MinWidth(0),
						mobileFontSize(13), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true),
					)
				})
				cancelBtn.OnClick(func() {
					a.mobileResetScrubber()
					a.publishUI()
				})
			}

			renderSep := func() {
				ui.Box().Style(
					s.Width(s.Fill), s.Height(scrubSepHeight), s.Padding(jui.Space4, jui.Space12), s.Justify(s.Center),
				).Children(func() {
					jui.Hairline(s.Palette.Border, false)
				})
			}

			renderItem := func(idx int, item mobileScrubItem) {
				entry := item
				selected := idx == activeIdx
				hasSub := st.level == 1 && entry.subItems != nil
				dwelling := hasSub && idx == st.dwellIdx

				bg := func() s.Color {
					if selected {
						return s.Palette.Text
					}
					return s.Transparent
				}
				fg := s.Palette.Text
				weight := s.Weight(500)
				if selected {
					fg = s.Palette.Background
					weight = s.Weight(600)
				}

				row := ui.ButtonBase().Label("phone.scrubber.item."+entry.id).Style(
					s.Position(s.Relative), s.Width(s.Fill), s.Height(scrubRowHeight),
					s.Radius(jui.RadiusLG), s.Overflow(s.Clip), s.Background(bg),
				)
				row.Children(func() {
					if dwelling {
						ui.Box().Style(
							s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0),
							s.Width(func() s.Length { return s.Px((scrubMenuWidth - scrubMenuPad*2) * dwellProg.Get()) }),
							s.Background(s.Palette.Success.Alpha(0.34)),
						).PassThrough(true)
					}
					ui.Row().Style(
						s.Position(s.Relative), s.Width(s.Fill), s.Height(s.Fill),
						s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
					).Children(func() {
						if entry.icon != nil {
							ui.Icon(entry.icon).Style(s.FontSize(14), s.TextColor(fg), s.NoShrink(true))
						}
						ui.Text(entry.label).Style(
							s.Grow(1), s.MinWidth(0),
							mobileFontSize(13), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true),
						)
						if entry.dot || entry.active {
							dotColor := s.Palette.Success
							if selected {
								dotColor = s.Palette.Background
							}
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.Background(dotColor), s.NoShrink(true))
						}
						if hasSub {
							cueColor := s.Palette.TextMuted
							if selected {
								cueColor = s.Palette.Background.Alpha(0.72)
							}
							ui.Text("◂").Style(mobileFontSize(10.5), s.TextColor(cueColor), s.NoShrink(true))
						}
					})
				})
				row.OnClick(func() {
					a.mobileResetScrubber()
					a.publishUI()
					if entry.run != nil {
						entry.run()
					}
				})
			}

			cancelSlot := st.menu.CancelSlot
			if cancelSlot < 0 {
				cancelSlot = 0
			}
			if cancelSlot > len(items) {
				cancelSlot = len(items)
			}
			ui.Column().Label("phone.scrubber.menu").Style(
				s.Position(s.Absolute),
				s.Left(st.menu.Left), s.Top(st.menu.Top),
				s.Width(scrubMenuWidth), s.Padding(scrubMenuPad), s.Radius(20),
				s.Background(func() s.Color { return jui.RaisedSurface(ui.Current().Theme()) }),
				s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.Palette.Text.Alpha(0.16)}),
			).Children(func() {
				for idx := 0; idx < cancelSlot; idx++ {
					renderItem(idx, items[idx])
				}
				if cancelSlot > 0 {
					renderSep()
				}
				renderCancelRow()
				if cancelSlot < len(items) {
					renderSep()
				}
				for idx := cancelSlot; idx < len(items); idx++ {
					renderItem(idx, items[idx])
				}
			})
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
					if a.mobileUI.scrubber.expanded {
						return
					}
					hasLiveTerm := a.phoneTopRoute().kind == phoneRouteChat && a.chatTerminalToggleSummary().count > 0
					ui.Column().Style(s.Gap(jui.Space4), s.Align(s.Center), s.MarginRight(3)).PassThrough(true).Children(func() {
						if hasLiveTerm {
							ui.Box().Style(s.Width(4.5), s.Height(4.5), s.Radius(jui.RadiusXS), s.Background(s.Palette.Success))
						}
						ui.Box().Style(
							s.Width(scrubHairlineWidth), s.Height(scrubHairlineHeight),
							s.Radius(scrubHairlineWidth/2),
							s.Background(s.Palette.Text), s.Opacity(0.34),
						)
					})
				})
			})
			scrubCoords := func(localX, localY float32) (px, py, vw, vh float32) {
				ob := overlay.Bounds()
				eb := edge.Bounds()
				if ob.W > 0 && ob.H > 0 {
					return (eb.X - ob.X) + localX, (eb.Y - ob.Y) + localY, ob.W, ob.H
				}
				sz := c.Size().Get()
				vw, vh = sz.Width, sz.Height
				if vw <= 0 {
					vw = 390
				}
				if vh <= 0 {
					vh = 844
				}
				return (vw - scrubEdgeWidth) + localX, (vh - scrubEdgeBottom - scrubEdgeHeight) + localY, vw, vh
			}
			edge.OnTouch(func(ev ui.Touch) {
				sc := &a.mobileUI.scrubber
				sc.lastTouchAt = time.Now()
				switch ev.Phase {
				case ui.TouchBegan:
					if !sc.hasTouch {
						sc.hasTouch = true
						sc.touchID = ev.ID
						px, py, vw, vh := scrubCoords(ev.X, ev.Y)
						a.mobileScrubBegin(px, py, vw, vh, a.mobileScrubItemsForRoute(a.phoneTopRoute()))
					}
				case ui.TouchMoved:
					if sc.hasTouch && sc.touchID == ev.ID {
						px, py, _, _ := scrubCoords(ev.X, ev.Y)
						a.mobileScrubMove(px, py)
					}
				case ui.TouchEnded:
					if sc.hasTouch && sc.touchID == ev.ID {
						sc.hasTouch = false
						a.mobileScrubEnd(false)
					}
				case ui.TouchCanceled:
					if sc.hasTouch && sc.touchID == ev.ID {
						sc.hasTouch = false
						a.mobileScrubEnd(true)
					}
				}
			})
			edge.OnPointer(func(ev ui.PointerEvent) {
				if time.Since(a.mobileUI.scrubber.lastTouchAt) < 500*time.Millisecond {
					return
				}
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button == 0 {
						px, py, vw, vh := scrubCoords(ev.X, ev.Y)
						a.mobileScrubBegin(px, py, vw, vh, a.mobileScrubItemsForRoute(a.phoneTopRoute()))
					}
				case ui.PointerMove:
					px, py, _, _ := scrubCoords(ev.X, ev.Y)
					a.mobileScrubMove(px, py)
				case ui.PointerRelease:
					a.mobileScrubEnd(false)
				case ui.PointerCancel:
					a.mobileScrubEnd(true)
				}
			})
		})
	})
}
