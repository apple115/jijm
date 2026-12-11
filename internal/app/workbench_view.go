package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hostcore"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// workbenchRepaint is a memo of the app's revision: the page subtrees
// rebuild their content when app state changed, as the immediate view
// rebuilt them every frame.
func (a *App) workbenchRepaint() *ui.Memo[uint64] {
	return sel(a, func() uint64 {
		a.initUIRev()
		return a.uiRev.Peek()
	})
}

// railSignature names what the rail and the band show, so they rebuild when
// something they draw changed, not on every frame: an open menu anchored in
// the rail must survive unrelated updates.
func (a *App) railSignature() string {
	var b strings.Builder
	schedule := false
	if p, ok := a.selectedProject(); ok && (p.Machine == "" || p.Machine == "local") {
		if l := a.remoteChatLinkForHost(p.HostID); l != nil && l.Caps().HasSchedules() {
			schedule = true
		}
	}
	fmt.Fprintf(&b, "%s|%s|%d|%t|%d|%s|%d|%d|%d|%t", i18n.Current(), a.selectedProjectID, a.workbenchPage,
		a.sidebarCollapsed, len(a.archivedChats()), a.runningVersion(), len(a.projects),
		len(a.workbenchChats()), len(a.terminals.items), schedule)
	for _, e := range a.sidebarBotEntriesForProject(a.selectedProjectID) {
		b.WriteByte(0)
		b.WriteString(e.bot.Key())
		b.WriteByte(0)
		b.WriteString(e.name)
	}
	for _, path := range a.gitRailRepositories() {
		b.WriteByte(0)
		b.WriteString(path)
	}
	for _, wt := range a.gitRailWorktrees() {
		b.WriteByte(0)
		b.WriteString(wt.Path)
	}
	b.WriteByte(0)
	if wt, ok := a.currentWorktree(); ok {
		b.WriteString(wt.Path)
	}
	b.WriteByte(0)
	b.WriteString(a.git.worktreePath)
	b.WriteByte(0)
	fmt.Fprint(&b, a.gitRailFolded())
	b.WriteByte(0)
	fmt.Fprint(&b, a.gitWorktreesFolded())
	return b.String()
}

func (a *App) railRepaint() *ui.Memo[string] {
	return sel(a, func() string { return a.railSignature() })
}

// workbenchRebuild runs body again whenever app state changed.
func workbenchRebuild(rev *ui.Memo[uint64], body func()) {
	ui.DynamicOn(rev.Get, func(uint64) { body() })
}

// workbenchView is the shell's root: one continuous title band above the
// rail and one page. Settings and the archive replace the page area; the
// band and the rail stay.
func (a *App) workbenchView() {
	c := ui.Current()
	a.sidebarWidth = workbenchRailWidth
	if a.sidebarCollapsed {
		a.sidebarWidth = 0
	}
	if a.holdChatList && a.chatList != nil {
		a.chatList.HoldPlace()
		a.holdChatList = false
	}
	if chat := a.active(); chat != nil {
		chat.composer.questionComposing = false
	}
	// The page follows the conversation's kind, so a bot opened from a
	// notification lands on the Bot page and a normal chat on Chat.
	switch {
	case a.workbenchPage == pageChat && a.activeBotChat() != nil:
		a.workbenchPage = pageBot
	case a.workbenchPage == pageBot && a.active() != nil && a.activeBotChat() == nil:
		a.workbenchPage = pageChat
	}
	a.initWorkbenchTabs()
	a.pruneWorkbenchTabs()
	a.reconcileWorkbenchTab()
	a.registerWorkbenchShortcuts()
	t := c.Theme()
	ui.Column().Label("workbench base").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex(workbenchCanvas))).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.workbenchBand()
			a.workbenchBody(t)
		})
	})
}

// workbenchBody is the rail and the page beneath the band. Collapsed, the
// page fills the window and the rail becomes a hover drawer above it.
func (a *App) workbenchBody(base *ui.Theme) {
	collapsed := sel(a, func() bool { return a.sidebarCollapsed })
	settings := sel(a, func() bool { return a.settingsOpen })
	ui.DynamicOn(collapsed.Get, func(collapsed bool) {
		ui.Box().Key("workbench body "+strconv.FormatBool(collapsed)).Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Enter(s.Opacity(0), s.X(6)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, Pose: true}),
		).Children(func() {
			if !collapsed {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Show(settings, func() {
						a.settingsRail(base)
					}, func() {
						a.workbenchRail(base)
					})
					a.workbenchPageSurface(base)
				})
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				a.workbenchPageSurface(base)
				a.workbenchPeekDrawer(base)
			})
		})
	})
}

type workbenchSurfaceMode uint8

const (
	workbenchSurfacePage workbenchSurfaceMode = iota
	workbenchSurfaceSettings
	workbenchSurfaceArchive
	workbenchSurfaceEmpty
)

// workbenchPageSurface is the one paper page below the band: a rounded card
// with canvas only on its right and bottom edges: 8 DIP, and flush with the
// rail on the left.
func (a *App) workbenchPageSurface(base *ui.Theme) {
	c := ui.Current()
	size := c.Size()
	mode := sel(a, func() workbenchSurfaceMode {
		switch {
		case a.settingsOpen:
			return workbenchSurfaceSettings
		case a.archive.open:
			return workbenchSurfaceArchive
		}
		if _, ok := a.activeWorkbenchTab(); !ok && a.workbenchTabsEmpty {
			return workbenchSurfaceEmpty
		}
		return workbenchSurfacePage
	})
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(func() float32 { return size.Get().Height - workbenchBandHeight }), s.Padding(0, workbenchPageInset, workbenchPageInset, 0)).Children(func() {
		ui.Themed(workbenchPageAppearance(base)).Label("workbench surface").Style(s.Grow(1), s.Height(s.Fill), s.Background(base.Background), s.Radius(12), s.BorderWidth(0.5), s.BorderColor(base.Border), s.Overflow(s.Clip)).
			Children(func() {
				ui.DynamicOn(mode.Get, func(mode workbenchSurfaceMode) {
					switch mode {
					case workbenchSurfaceSettings:
						a.settingsFrame()
					case workbenchSurfaceArchive:
						a.archiveFrame()
					case workbenchSurfaceEmpty:
						a.workbenchEmptyPage()
					default:
						a.workbenchPageView()
					}
				})
			})
	})
}

// workbenchEmptyPage is what remains after every tab closed: an invitation
// to start a conversation or jump to an intent, not an error.
func (a *App) workbenchEmptyPage() {
	c := ui.Current()
	t := c.Theme()
	archived := len(a.archivedChats())
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12), s.Padding(24)).Label("workbench empty page").Children(func() {
		ui.Icon(iconChat).Style(s.FontSize(26), s.TextColor(s.Palette.TextMuted))
		ui.Text(i18n.T("No open pages", "没有打开的页面")).Style(s.FontSize(textSize(textInterface, 2)), s.FontWeight(600), s.TextColor(s.Palette.Text))
		ui.Text(i18n.T("Start a new conversation, open a terminal, or jump anywhere with the command palette.", "开始一段新对话、打开终端，或使用命令面板快速跳转。")).
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0), s.Align(s.Center)).Children(func() {
			emptyIntentButton(true, iconPlus, i18n.T("New chat", "新建对话"), "⌘N", "empty new chat", func() {
				a.newChat()
				a.publishUI()
			})
			emptyIntentButton(false, jui.IconPrompt, i18n.T("Terminal", "打开终端"), "⌘T", "empty new terminal", func() {
				a.newTerminalKey()
				a.publishUI()
			})
			emptyIntentButton(false, jui.IconSearch, i18n.T("Commands", "命令面板"), "⌘⇧P", "empty command palette", func() {
				a.openCommandPalette()
			})
			if archived > 0 {
				emptyIntentButton(false, jui.IconArchive, i18n.Tf("Archive (%d)", "归档 (%d)", archived), "", "empty open archive", func() {
					a.openArchive()
				})
			}
		})
		if len(a.closedWorkbenchTabs) > 0 {
			reopen := ui.ButtonBase().Style(s.Padding(4, 10), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("reopen closed tab").Children(func() {
				ui.Text(i18n.T("Reopen last closed tab (⌘⇧T)", "恢复最近关闭的标签页 (⌘⇧T)")).
					Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(inkTertiaryColor(t)))
			})
			reopen.OnClick(a.reopenClosedWorkbenchTab)
		}
	})
}

func emptyIntentButton(primary bool, icon *ui.SVG, text, shortcut, label string, onClick func()) {
	c := ui.Current()
	t := c.Theme()
	bg := jui.RaisedSurface(t)
	fg := s.Palette.Text
	hoverBg := s.Palette.SurfaceHover
	if primary {
		bg = s.Palette.Text
		fg = s.Palette.Background
		hoverBg = s.Palette.AccentHover
	}
	b := ui.ButtonBase().Style(
		s.Height(30), s.Padding(0, 12), s.Radius(7), s.Gap(6), s.Align(s.Center),
		s.Background(bg), s.Hover(s.Background(hoverBg)),
		s.When(!primary, s.Of(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))),
	).Label(label)
	b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(12), s.TextColor(fg), s.NoShrink(true))
		}
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(fg), s.SingleLine(true))
		if shortcut != "" {
			scColor := inkTertiaryColor(t)
			if primary {
				scColor = fg.Alpha(0.72)
			}
			ui.Text(shortcut).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(scColor), s.SingleLine(true))
		}
	})
	b.OnClick(onClick)
}

func (a *App) workbenchRail(base *ui.Theme) {
	ui.Themed(workbenchRailAppearance(base)).Label("workbench rail").
		Style(s.Width(workbenchRailWidth), s.NoShrink(true), s.Height(s.Fill)).
		Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10)).Children(func() {
				a.workbenchRailBody()
			})
		})
}

// workbenchRailBody is the rail's content without its frame: the open rail
// and the collapsed peek drawer share it.
func (a *App) workbenchRailBody() {
	a.workbenchProjectCard()
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(14, 0, 0, 0)).
		Label("workbench rail nav").Children(func() {
		a.workbenchRailNav()
	})
	a.workbenchRailFooter()
	ui.Box().Style(s.Width(s.Fill), s.Height(10), s.NoShrink(true))
}

// workbenchBand is the one 38 DIP title band above the rail and the page. It
// carries the window controls' room, the sidebar toggle, the collapsed rail's
// project switcher, and the tab strip. The strip's left edge is the page
// surface's — 224 rail + 4 inset — while the rail is out; collapsed, it
// follows the project switcher.
func (a *App) workbenchBand() {
	c := ui.Current()
	t := c.Theme()
	headless := workbenchHeadless()
	bar := c.TitleBar().Peek()
	collapsed := sel(a, func() bool { return a.sidebarCollapsed })
	tabEntries := selFunc(a, func() []workbenchTabEntry {
		entries := make([]workbenchTabEntry, len(a.workbenchTabs))
		for i, tab := range a.workbenchTabs {
			entries[i] = workbenchTabEntry{index: i, tab: tab}
		}
		return entries
	}, sameWorkbenchTabEntries)
	band := ui.Row().Label("workbench band").Style(s.Height(workbenchBandHeight), s.NoShrink(true), s.Width(s.Fill), s.Padding(0, 12, 0, 16), s.Align(s.Center), s.Background(s.Hex(workbenchCanvas))).DragWindow()
	band.Children(func() {
		// Reserve the native window controls; headless renders the same
		// rhythm so screenshots match the artboard.
		reserve := float32(52)
		if !headless {
			reserve = max(reserve, bar.Left+6-16)
			ui.Box().Style(s.Width(reserve), s.NoShrink(true))
		} else {
			ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
				for _, def := range []struct {
					label string
					color s.Color
				}{
					{"window close", s.Hex("#FF5F57")},
					{"window minimize", s.Hex("#FEBC2E")},
					{"window zoom", s.Hex("#28C840")},
				} {
					ui.Box().Style(s.Width(12), s.Height(12), s.Radius(6), s.Background(def.color), s.BorderWidth(0.5), s.BorderColor(s.RGBA(27, 27, 24, 0.12))).Label(def.label)
				}
			})
		}
		ui.Box().Style(s.Width(20), s.NoShrink(true))
		toggle := ui.ButtonBase().Style(s.Width(28), s.Height(28), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
			s.Hover(s.Background(s.RGBA(27, 27, 24, 0.07)))).
			Label("workbench sidebar toggle").
			Tooltip(func() string {
				if collapsed.Get() {
					return "Pin sidebar"
				}
				return "Collapse sidebar"
			})
		toggle.Children(func() {
			ui.DynamicOn(collapsed.Get, func(collapsed bool) {
				icon := iconPanelLeftClose
				if collapsed {
					icon = iconPanelLeftOpen
				}
				ui.Icon(icon).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
			})
		})
		toggle.OnHover(a.peekToggleHover)
		toggle.OnClick(func() {
			if a.sidebarCollapsed {
				a.toggleSidebar()
				a.peek.reset()
			} else {
				a.toggleSidebar()
				a.peek.reset()
				a.peek.suppress = true
			}
			a.publishUI()
		})
		ui.Show(collapsed, func() {
			a.workbenchBandProjectSwitcher()
		})
		ui.Box().Style(s.Width(func() float32 {
			if collapsed.Get() {
				return 8
			}
			return max(8, workbenchTabStart-(16+reserve+20+28))
		}), s.NoShrink(true))
		ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Shrink(1), s.MinWidth(0), s.Height(workbenchBandHeight)).Key("workbench tab strip").
			Children(func() {
				activeIndex := sel(a, func() int { return a.workbenchActiveTab })
				hasTabs := sel(a, func() bool { return len(a.workbenchTabs) > 0 })
				ui.Box().Style(s.Position(s.Relative), s.Height(workbenchBandHeight), s.Justify(s.Center)).Children(func() {
					ui.Show(hasTabs, func() {
						ui.Box().Label("workbench tab selection").PassThrough(true).Style(
							s.Position(s.Absolute), s.Left(0), s.Top((workbenchBandHeight-workbenchTabHeight)/2),
							s.Width(workbenchTabWidth), s.Height(workbenchTabHeight), s.Radius(8),
							s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
							s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: s.RGBA(27, 27, 24, 0.07)}),
							s.X(func() float32 {
								return float32(activeIndex.Get()) * (workbenchTabWidth + workbenchTabGap)
							}),
							ui.Animate(&ui.Transition{
								Animation: ui.Animation{Duration: 280 * time.Millisecond, Ease: ui.CubicBezier(.32, .72, 0, 1)},
								Pose:      true,
							}),
						)
					})
					ui.Row().Style(s.Gap(workbenchTabGap), s.Align(s.Center)).Children(func() {
						ui.For(tabEntries, func(entry workbenchTabEntry) string { return entry.key() }, func(entry workbenchTabEntry) {
							a.workbenchTabView(entry.index)
						})
					})
				})
			})
		search := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Margin(4, 0, 0, 0),
			s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("sidebar search").Tooltip(i18n.T("Search (⌘K)", "搜索（⌘K）")).Children(func() {
			ui.Icon(jui.IconSearch).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		})
		search.OnClick(func() {
			a.openSidebarSearch()
			a.publishUI()
		})
		add := ui.ButtonBase().Style(s.Width(28), s.Height(28), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.Margin(2, 0, 0, 0),
			s.Hover(s.Background(s.RGBA(27, 27, 24, 0.055)))).
			Label("new tab").Tooltip(i18n.T("New chat", "新建对话"))
		add.Children(func() {
			ui.Icon(iconPlus).Style(s.FontSize(14), s.TextColor(inkTertiaryColor(t)))
		})
		add.OnClick(func() {
			a.newWorkbenchTab()
			a.publishUI()
		})
	})
}

// workbenchBandProjectSwitcher is the collapsed band's project select: the
// rail's project card is out of reach, so the name, its picker and the one
// blue dot for another project's running or waiting work stay here.
func (a *App) workbenchBandProjectSwitcher() {
	c := ui.Current()
	t := c.Theme()
	state := a.sidebarView()
	open := sel(a, func() bool { return a.sidebarState.projectPicker })
	b := ui.ButtonBase().Label("workbench project switcher").Style(
		s.Height(26), s.Padding(0, 8), s.Radius(6), s.Gap(6), s.Align(s.Center), s.NoShrink(true), s.Margin(0, 0, 0, 8),
		s.When(open, s.Background(s.Palette.SurfaceHover)),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Colors: true})).
		Tooltip(i18n.T("Switch project", "切换项目"))
	b.Children(func() {
		ui.DynamicOn(a.workbenchRepaint().Get, func(uint64) {
			name := "Ungrouped"
			if project, ok := a.selectedProject(); ok {
				name = project.Name
			}
			ui.Text(name).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(120))
			if a.otherProjectActivity() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(jui.UnreadDotColor(t)), s.NoShrink(true)).
					Label("project switcher activity").
					Tooltip(i18n.T("Another project is running or waiting for you", "其他项目正在运行或有待你处理的消息"))
			}
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
		})
	})
	b.OnClick(func() {
		state.projectPicker = !state.projectPicker
		a.publishUI()
	})
	workbenchPopover(b, a.bindBool(&state.projectPicker), func(ui.Element) { a.sidebarProjectPickerPanel() })
}

// workbenchTabEntry is one strip row: its position and the tab it shows.
type workbenchTabEntry struct {
	index int
	tab   workbenchTab
}

func (e workbenchTabEntry) key() string {
	return strconv.Itoa(e.index) + "\x1f" + strconv.Itoa(int(e.tab.kind)) +
		"\x1f" + strconv.Itoa(int(e.tab.page)) + "\x1f" + e.tab.chatID +
		"\x1f" + strconv.FormatBool(e.tab.settings)
}

func sameWorkbenchTabEntries(a, b []workbenchTabEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// workbenchTabView is one equal 170×26 tab: paper while active, quiet sand
// at rest, its close × on hover, and a crimson dot only when a person's
// answer is waiting.
func (a *App) workbenchTabView(index int) {
	c := ui.Current()
	t := c.Theme()
	tab := a.workbenchTabs[index]
	active := sel(a, func() bool { return index == a.workbenchActiveTab })
	tabLabel := sel(a, func() string { return a.workbenchTabLabel(tab) })
	attention := sel(a, func() bool {
		attention, _ := a.workbenchTabAttention(tab)
		return attention
	})
	attentionTip := sel(a, func() string {
		_, tip := a.workbenchTabAttention(tab)
		return tip
	})
	label := tabLabel.Peek()
	row := ui.Row().Style(s.Width(workbenchTabWidth), s.Height(workbenchTabHeight), s.NoShrink(true), s.Radius(8), s.Padding(0, 10), s.Gap(7), s.Align(s.Center), s.Position(s.Relative),
		s.Dynamic(func() s.Attr {
			if active.Get() {
				return s.Of(s.Background(s.Transparent))
			}
			return s.Of(s.Background(s.Hex("#F4F4F1")))
		}),
		s.When(func() bool { return !active.Get() }, s.Hover(s.Background(s.RGBA(27, 27, 24, 0.06)))),
	).Group().Label("workbench tab " + label).Tooltip(tabLabel)
	row.Children(func() {
		ui.DynamicOn(active.Get, func(active bool) {
			labelColor, iconColor := s.Palette.TextMuted, inkTertiaryColor(t)
			if active {
				labelColor, iconColor = s.Palette.Text, s.Palette.TextMuted
			}
			ui.Icon(a.workbenchTabIcon(tab)).Style(s.FontSize(13), s.TextColor(iconColor), s.NoShrink(true))
			ui.Text(tabLabel).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(labelColor), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(workbenchTabWidth-72))
			ui.Show(attention, func() {
				ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(s.Palette.Danger), s.NoShrink(true)).
					Label("tab attention " + label).Tooltip(attentionTip)
			})
			slot := ui.Box().Style(s.Position(s.Absolute), s.Right(8), s.Top((workbenchTabHeight-16)/2),
				s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center),
				s.Opacity(0),
				s.GroupHover(s.Opacity(1)),
				s.GroupFocusWithin(s.Opacity(1)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
			slot.Children(func() {
				close := ui.ButtonBase().Style(s.Width(16), s.Height(16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
					s.Hover(s.Background(s.RGBA(27, 27, 24, 0.08)))).
					Label("close tab " + label).Tooltip(i18n.T("Close tab", "关闭标签页"))
				close.Children(func() {
					ui.Icon(iconClose).Style(s.FontSize(10), s.TextColor(inkTertiaryColor(t)))
				})
				close.OnClick(func() {
					a.closeWorkbenchTab(index)
					a.publishUI()
				})
			})
		})
	})
	row.OnClick(func() {
		a.activateWorkbenchTab(index)
		a.publishUI()
	})
}

func (a *App) workbenchProjectCard() {
	c := ui.Current()
	t := c.Theme()
	state := a.sidebarView()
	picker := sel(a, func() bool { return a.sidebarState.projectPicker })
	// The switcher is not a card: it floats on the rail, and only its hover
	// or its open menu gives it a quiet fill.
	b := ui.ButtonBase().Label("workbench project card").Style(
		s.Width(s.Fill), s.Height(34), s.Radius(sidebarRowRadius), s.Padding(0, 6), s.Gap(8), s.Align(s.Center),
		s.Background(s.Transparent),
		s.When(picker, s.Background(sidebarHoverFill(t))),
		s.Hover(s.Background(sidebarHoverFill(t))),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Colors: true}))
	hovered := ui.NewSignal(false)
	b.OnHover(hovered.Set)
	b.Children(func() {
		ui.DynamicOn(a.workbenchRepaint().Get, func(uint64) {
			project, ok := a.selectedProject()
			name := "Ungrouped"
			sub := ""
			if ok {
				name = project.Name
				host := strings.TrimSpace(project.Machine)
				if host == "" {
					host = "Local"
				}
				base := filepath.Base(strings.TrimSpace(project.Path))
				if base == "." || base == "/" {
					base = ""
				}
				sub = host
				if base != "" {
					sub += " · " + base
				}
			}
			ui.Box().Style(s.Width(22), s.Height(22), s.Radius(6), s.Background(s.Palette.Text), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Children(func() {
					ui.Icon(jui.IconCode).Style(s.FontSize(12), s.TextColor(s.Palette.Background))
				})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(0)).Children(func() {
				ui.Text(name).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				if sub != "" {
					ui.Text(sub).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.MinWidth(0)).Tooltip(project.Path)
				}
			})
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
				s.Opacity(1),
				s.When(func() bool { return !hovered.Get() && !picker.Get() && !b.FocusWithin() }, s.Opacity(0)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
		})
	})
	b.OnClick(func() {
		state.projectPicker = !state.projectPicker
		a.publishUI()
	})
	workbenchPopover(b, a.bindBool(&state.projectPicker), func(ui.Element) { a.sidebarProjectPickerPanel() })
}

func (a *App) workbenchRailFooter() {
	c := ui.Current()
	t := c.Theme()
	ui.Column().Label("workbench rail footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(1), s.Padding(8, 0, 0, 0)).Children(func() {
		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(s.RGBA(27, 27, 24, 0.05)), s.Margin(0, 8, 8, 8))
		// One 16 DIP icon cage in every footer row keeps the status dot
		// exactly under the Settings mark.
		footRow := func(label, text string, icon *ui.SVG, trailing string, fn func()) {
			b := ui.ButtonBase().Label(label).Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Padding(0, 8), s.Gap(8), s.Align(s.Center),
				s.Hover(s.Background(sidebarHoverFill(t))))
			b.Children(func() {
				ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					if icon != nil {
						ui.Icon(icon).Style(s.FontSize(15), s.TextColor(sidebarRowInk(t, false)), s.NoShrink(true))
					}
				})
				ui.Text(text).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(sidebarRowInk(t, false)), s.SingleLine(true), s.Grow(1))
				if trailing != "" {
					ui.Text(trailing).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(inkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
				}
			})
			b.OnClick(func() {
				fn()
				a.publishUI()
			})
		}
		ui.DynamicOn(a.railRepaint().Get, func(string) {
			footRow("sidebar settings", "Settings", iconGear, "⌘,", a.openSettings)
			state := "Disconnected"
			dot := s.Palette.Warning
			if a.conn.Connected() {
				state, dot = "Connected", s.Palette.Success
			} else if a.conn.Err != nil {
				dot = s.Palette.Danger
			}
			_, hint := a.connHint()
			row := ui.Row().Label("hc status").Style(s.Height(sidebarRowHeight), s.Width(s.Fill), s.Padding(0, 8), s.Gap(8), s.Align(s.Center)).Tooltip(hint)
			row.Children(func() {
				ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dot), s.NoShrink(true))
				})
				ui.Text(state).Style(s.FontSize(13), s.TextColor(sidebarRowInk(t, false)), s.SingleLine(true), s.Grow(1))
				ui.Text(a.runningVersion()).Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true)).
					Tooltip("jijm " + a.runningVersion())
				ui.Show(sel(a, a.updateAvailable), func() {
					a.sidebarUpdateHint()
				})
			})
		})
	})
}

func (a *App) workbenchRailNav() {
	ui.DynamicOn(a.railRepaint().Get, func(string) {
		c := ui.Current()
		t := c.Theme()
		project, hasProject := a.selectedProject()
		// The rail reads in four chunks. The caption is the only all-caps
		// text in the shell: 11 DIP, one calm gray, wide tracking. A caption
		// may carry one quiet action, revealed on hover or focus.
		section := func(title string, action func(), rows func()) {
			hovered := ui.NewSignal(false)
			ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				header := ui.Row().Label("section "+title).
					Style(s.Width(s.Fill), s.Padding(0, 8, 4, 8), s.Align(s.Center))
				header.OnHover(hovered.Set)
				header.Children(func() {
					ui.Text(title).Style(
						s.FontSize(11), s.FontWeight(600), s.LetterSpacing(0.6),
						s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.Grow(1),
					)
					if action == nil {
						return
					}
					ui.Box().Style(
						s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center),
						s.Opacity(1),
						s.When(func() bool { return !hovered.Get() && !header.FocusWithin() }, s.Opacity(0)),
						ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}),
					).Children(action)
				})
				rows()
			})
		}
		var newBot func()
		if hasProject {
			newBot = func() {
				sidebarAction("rail new bot", jui.IconPlus, i18n.T("New Bot", "新建 Bot"), func() {
					if a.projectSaving {
						return
					}
					a.openNewBotDialog(project.ID)
					a.publishUI()
				})
			}
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
			section("INBOX", nil, func() {
				a.workbenchRailRow("rail chat", jui.IconChat, "Chat", len(a.workbenchChats()),
					a.workbenchPage == pageChat, func() { a.setWorkbenchPage(pageChat) })
				if hasProject {
					a.scheduleEntry(project)
				}
			})
			section("BOTS", newBot, func() {
				a.workbenchBotRailSection(project, hasProject)
			})
			section("DEVELOPMENT", nil, func() {
				a.workbenchGitRail()
				a.workbenchRailRow("rail github", jui.IconGitHubLine, "GitHub", 0,
					a.workbenchPage == pageGitHub, func() { a.setWorkbenchPage(pageGitHub) })
				a.workbenchTerminalRailRow()
				if terms := a.workbenchTerminals(); len(terms) > 0 {
					keys := make([]string, len(terms))
					for i, item := range terms {
						keys[i] = "sidebar-term:" + terminalRowKey(item)
					}
					tr := a.listExitTransition("rail-terminals:"+a.selectedProjectID, keys, jui.ListRowExitTransition)
					ui.Column().Style(s.Padding(2, 0, 2, 8), s.Gap(1)).Label("rail terminals").Children(func() {
						for _, item := range terms {
							a.sidebarTerminalRow(item, a.hc != nil || item.jijmHost != "", tr)
						}
					})
				}
			})
			section("RESOURCES", nil, func() {
				a.workbenchRailRow("rail files", iconFolder, "Files", 0,
					a.workbenchPage == pageFiles, func() { a.setWorkbenchPage(pageFiles) })
			})
		})
	})
}

// workbenchBotRailSection lists the selected project's bots flat under the
// BOTS caption: each row is the bot itself, with no group row above it. The
// caption carries the one New Bot action, so the list is the bots alone.
func (a *App) workbenchBotRailSection(project Project, hasProject bool) {
	if !hasProject {
		return
	}
	entries := a.sidebarBotEntriesForProject(project.ID)
	if len(entries) == 0 {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Label("rail bots").Children(func() {
		for _, entry := range entries {
			a.workbenchBotRow(project.ID, entry)
		}
	})
}

func (a *App) workbenchBotRow(projectID string, entry sidebarBotEntry) {
	c := ui.Current()
	t := c.Theme()
	bot := entry.bot
	chat := entry.chat
	name := entry.name
	active := a.workbenchPage == pageBot && chat != nil && chat.meta.ID == a.activeChatID
	status, statusInk := a.sidebarBotCardState(t, entry.project, chat)
	if chat != nil && status == "空闲" && a.chatUnread(chat.meta.ID) {
		statusInk = jui.UnreadDotColor(t)
	}
	tip := name
	if status != "" {
		tip += " · " + status
	}
	if instr := strings.TrimSpace(strings.Join(strings.Fields(bot.Instructions), " ")); instr != "" {
		tip += "\n" + botCapRunes(instr, 36)
	}
	b := ui.ButtonBase().Key("wb-bot:"+bot.Key()).Label("bot row "+name).
		Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Padding(0, 8), s.Gap(9), s.Align(s.Center),
			s.When(active, sidebarActiveRow(t)),
			s.When(!active, s.Hover(s.Background(sidebarHoverFill(t))))).Tooltip(tip)
	b.Children(func() {
		ink := sidebarRowInk(t, active)
		// The avatar sits in the same 16 DIP cage as every other rail icon,
		// so bot names line up with Chat, Git and Files.
		ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).
			Label("bot row avatar " + bot.Key()).Children(func() {
			src, custom := a.botAvatarSource(t, projectID, bot.Key())
			if custom && src != nil {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Cover).Style(s.Width(16), s.Height(16), s.Radius(4))
				return
			}
			ui.Icon(jui.IconBot).Style(s.FontSize(15), s.TextColor(ink))
		})
		ui.Text(name).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		if status != "" {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(statusInk), s.NoShrink(true))
		}
	})
	b.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("Open", "打开")).Icon(jui.IconBotMenu).OnClick(func() {
			a.openBot(projectID, bot.Key())
			a.setWorkbenchPage(pageBot)
			a.publishUI()
		})
		m.Item(i18n.T("New Bot…", "新建 Bot…")).Icon(jui.IconPlusMenu).Disabled(a.projectSaving).OnClick(func() {
			a.openNewBotDialog(projectID)
			a.publishUI()
		})
		m.Separator()
		m.Item(botAvatarPickLabel).Icon(jui.IconImageMenu).OnClick(func() {
			a.pickBotAvatar(projectID, bot.Key())
			a.publishUI()
		})
		if a.botAvatarFileExists(projectID, bot.Key()) {
			m.Item(botAvatarResetLabel).Icon(jui.IconRefreshMenu).OnClick(func() {
				a.resetBotAvatar(projectID, bot.Key())
				a.publishUI()
			})
		}
		m.Separator()
		m.Item(i18n.T("Rename Bot…", "重命名 Bot…")).Icon(jui.IconPencilMenu).Disabled(a.projectSaving).OnClick(func() {
			a.openBotRename(projectID, bot.Key(), name)
			a.publishUI()
		})
		m.Separator()
		delBot := m.Item(i18n.T("Delete Bot", "删除 Bot")).Icon(jui.IconTrashMenu).Danger().Disabled(a.projectSaving || bot.Key() == normalizeChatRef(projectID))
		if bot.Key() == normalizeChatRef(projectID) {
			delBot.Tooltip(i18n.T("The project default Bot cannot be deleted", "项目默认 Bot 不可删除"))
		}
		delBot.OnClick(func() {
			a.requestDeleteBot(projectID, bot.Key())
			a.publishUI()
		})
	})
	b.OnClick(func() {
		a.openBot(projectID, bot.Key())
		a.setWorkbenchPage(pageBot)
		a.publishUI()
	})
}

func (a *App) workbenchRailRow(label string, ic *ui.SVG, text string, count int, active bool, fn func()) {
	c := ui.Current()
	t := c.Theme()
	ink := sidebarRowInk(t, active)
	b := ui.ButtonBase().Label(label).Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Padding(0, 8), s.Gap(9), s.Align(s.Center),
		s.When(active, sidebarActiveRow(t)),
		s.When(!active, s.Hover(s.Background(sidebarHoverFill(t)))),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true}))
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(16), s.TextColor(ink), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		if count > 0 {
			ui.Text(strconv.Itoa(count)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(inkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
		}
	})
	b.OnClick(func() {
		if active {
			return
		}
		fn()
		a.publishUI()
	})
}

// sidebarTrailing is a row's one trailing slot: a quiet count at rest, and
// the row's controls on hover or keyboard focus. The slot overlays the
// row's right padding, so the count sits on the rail's edge and the
// controls replace it in the same place instead of shifting the row.
func sidebarTrailing(t *ui.Theme, visible func() bool, count int, width float32, actions func()) {
	hidden := func() bool { return !visible() }
	slot := ui.Box().Style(
		s.Position(s.Absolute), s.Right(6), s.Top((sidebarRowHeight-20)/2),
		s.Width(width), s.Height(20), s.Align(s.Center), s.Justify(s.Center),
	)
	slot.Children(func() {
		if count > 0 {
			ui.Text(strconv.Itoa(count)).Style(
				s.Font("monospace"), s.FontSize(11), s.TextColor(inkTertiaryColor(t)), s.SingleLine(true),
				s.Opacity(1),
				s.When(visible, s.Opacity(0)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}),
			)
		}
		if actions == nil {
			return
		}
		ui.Row().Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
			s.Align(s.Center), s.Justify(s.Center), s.Gap(2),
			s.Opacity(1),
			s.When(hidden, s.Opacity(0)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}),
		).Children(actions)
	})
}

// sidebarAction is one 20 DIP control revealed by its row's hover.
func sidebarAction(label string, ic *ui.SVG, tip string, fn func()) {
	b := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.RGBA(27, 27, 24, 0.08)))).Label(label).Tooltip(tip)
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(fn)
}

func (a *App) workbenchGitRail() {
	a.ensureRailGitRepositories()
	repos := a.gitRailRepositories()
	worktrees := workbenchWorktrees(a.gitRailWorktrees())
	hasWorktrees := len(worktrees) > 1
	multiple := len(repos) > 1 || hasWorktrees
	folded := multiple && a.gitRailFolded()
	a.workbenchGitRailRow(multiple, folded)
	if !multiple || folded {
		return
	}
	if len(repos) > 1 {
		activeRepo := a.git.repositories.selected
		if activeRepo == "" {
			activeRepo = a.git.repositories.base.cwd
		}
		for _, path := range repos {
			showWorktrees := hasWorktrees && samePath(path, activeRepo)
			a.workbenchGitRepoRailRow(path, showWorktrees)
			if showWorktrees {
				a.workbenchGitWorktreeTree(worktrees)
			}
		}
		return
	}
	if hasWorktrees {
		mainPath := a.git.repositories.base.cwd
		if mainPath == "" {
			if base, ok := a.gitBaseTarget(); ok {
				mainPath = base.cwd
			}
		}
		a.workbenchGitRepoRailRow(mainPath, true)
		a.workbenchGitWorktreeTree(worktrees)
	}
}

func (a *App) workbenchGitRailRow(multiple, folded bool) {
	c := ui.Current()
	t := c.Theme()
	active := a.workbenchPage == pageGit
	ink := sidebarRowInk(t, active)
	row := ui.Row().Label("rail git row").Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Align(s.Center), s.Position(s.Relative),
		s.When(active, sidebarActiveRow(t)),
		s.When(!active, s.Hover(s.Background(sidebarHoverFill(t)))),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true})).Group()
	hovered := ui.NewSignal(false)
	row.OnHover(hovered.Set)
	visible := func() bool { return hovered.Get() || row.FocusWithin() }
	row.Children(func() {
		b := ui.ButtonBase().Label("rail git").Style(s.Grow(1), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Padding(0, 48, 0, 8), s.Gap(9), s.Align(s.Center))
		b.Children(func() {
			ui.Icon(iconGit).Style(s.FontSize(16), s.TextColor(ink), s.NoShrink(true))
			ui.Text("Git").Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})
		b.OnClick(func() {
			if a.workbenchPage == pageGit {
				return
			}
			a.setWorkbenchPage(pageGit)
			a.publishUI()
		})
		count := len(a.git.data.Status.Entries)
		width := float32(20)
		if multiple {
			width = 44
		}
		sidebarTrailing(t, visible, count, width, func() {
			sidebarAction("rail git refresh", jui.IconRefresh, i18n.T("Refresh Git", "刷新 Git"), func() {
				a.refreshGitPanel()
				a.publishUI()
			})
			if !multiple {
				return
			}
			fold := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(s.RGBA(27, 27, 24, 0.08)))).Label("rail git fold").
				Tooltip(i18n.T("Toggle repositories", "展开或收起仓库列表"))
			fold.Children(func() {
				icon := jui.IconChevronRight
				if !folded {
					icon = jui.IconChevronDown
				}
				ui.Icon(icon).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			fold.OnClick(func() {
				a.toggleGitRailFold()
				a.publishUI()
			})
		})
	})
}

func (a *App) workbenchGitRepoRailRow(path string, hasWorktrees bool) {
	c := ui.Current()
	t := c.Theme()
	curWt, hasCurWt := a.currentWorktree()
	inLinkedWt := hasCurWt && !samePath(curWt.Path, path)
	active := a.workbenchPage == pageGit && !hasWorktrees && !inLinkedWt &&
		(a.git.repositories.selected == "" || samePath(a.git.repositories.selected, path))
	ink := sidebarRowInk(t, active)
	row := ui.Row().Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Align(s.Center), s.Position(s.Relative),
		s.When(active, sidebarActiveRow(t)),
		s.When(!active, s.Hover(s.Background(sidebarHoverFill(t))))).Group()
	hovered := ui.NewSignal(false)
	row.OnHover(hovered.Set)
	visible := func() bool { return hovered.Get() || row.FocusWithin() }
	row.Children(func() {
		b := ui.ButtonBase().Label("rail repo "+path).Style(s.Grow(1), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Padding(0, 28, 0, 22), s.Gap(7), s.Align(s.Center)).Tooltip(path)
		b.Children(func() {
			ui.Icon(jui.IconGitRepo).Style(s.FontSize(15), s.TextColor(ink), s.NoShrink(true))
			ui.Text(gitRailRepoLabel(a.git.repositories.base.cwd, path)).
				Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})
		b.OnClick(func() {
			a.selectGitRepository(path)
			a.setWorkbenchPage(pageGit)
			a.publishUI()
		})
		if !hasWorktrees {
			return
		}
		wtFolded := a.gitWorktreesFolded()
		sidebarTrailing(t, visible, 0, 20, func() {
			fold := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(s.RGBA(27, 27, 24, 0.08)))).Label("rail worktrees fold").
				Tooltip(i18n.T("Toggle worktrees", "展开或收起 worktree"))
			fold.Children(func() {
				ic := jui.IconChevronDown
				if wtFolded {
					ic = jui.IconChevronRight
				}
				ui.Icon(ic).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			fold.OnClick(func() {
				a.toggleGitWorktreesFold()
				a.publishUI()
			})
		})
	})
}

func (a *App) workbenchGitWorktreeTree(worktrees []workbenchWorktree) {
	c := ui.Current()
	if a.gitWorktreesFolded() {
		return
	}
	t := c.Theme()
	curWt, hasCurWt := a.currentWorktree()
	ui.Row().Label("rail worktree tree").Style(s.Width(s.Fill), s.Padding(2, 0, 2, 28), s.Gap(6)).Children(func() {
		ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(s.Palette.Border), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			for _, w := range worktrees {
				w := w
				active := a.workbenchPage == pageGit && hasCurWt && samePath(curWt.Path, w.Path)
				ink := sidebarRowInk(t, active)
				label := strings.TrimSpace(w.Branch)
				if label == "" {
					label = filepath.Base(filepath.Clean(w.Path))
				}
				b := ui.ButtonBase().Label("rail worktree "+w.Path).Style(s.Width(s.Fill), s.Height(26), s.Radius(sidebarRowRadius), s.Padding(0, 8), s.Gap(7), s.Align(s.Center),
					s.When(active, sidebarActiveRow(t)),
					s.When(!active, s.Hover(s.Background(sidebarHoverFill(t))))).Tooltip(w.Path)
				b.Children(func() {
					ui.Icon(jui.IconBranch).Style(s.FontSize(15), s.TextColor(ink), s.NoShrink(true))
					ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
				b.OnClick(func() {
					a.selectGitWorktree(w.Path)
					a.setWorkbenchPage(pageGit)
					a.publishUI()
				})
			}
		})
	})
}

func (a *App) gitWorktreesFolded() bool {
	return a.git.worktreesFolded[gitRailFoldKey(a)]
}

func (a *App) toggleGitWorktreesFold() {
	key := gitRailFoldKey(a)
	if key == "" {
		return
	}
	if a.git.worktreesFolded == nil {
		a.git.worktreesFolded = map[string]bool{}
	}
	a.git.worktreesFolded[key] = !a.git.worktreesFolded[key]
}

func gitRailRepoLabel(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return filepath.Base(path)
}

func (a *App) gitRailFolded() bool {
	return a.git.railFolded[gitRailFoldKey(a)]
}

func (a *App) toggleGitRailFold() {
	key := gitRailFoldKey(a)
	if key == "" {
		return
	}
	if a.git.railFolded == nil {
		a.git.railFolded = map[string]bool{}
	}
	a.git.railFolded[key] = !a.git.railFolded[key]
}

func gitRailFoldKey(a *App) string {
	if a.selectedProjectID != "" {
		return a.selectedProjectID
	}
	return a.git.repositories.base.runID
}

func (a *App) workbenchTerminalRailRow() {
	c := ui.Current()
	t := c.Theme()
	active := a.workbenchPage == pageTerminal
	ink := sidebarRowInk(t, active)
	row := ui.Row().Label("rail terminal row").Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Align(s.Center), s.Position(s.Relative),
		s.When(active, sidebarActiveRow(t)),
		s.When(!active, s.Hover(s.Background(sidebarHoverFill(t)))),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true})).Group()
	hovered := ui.NewSignal(false)
	row.OnHover(hovered.Set)
	visible := func() bool { return hovered.Get() || row.FocusWithin() }
	row.Children(func() {
		b := ui.ButtonBase().Label("rail terminal").Style(s.Grow(1), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Padding(0, 28, 0, 8), s.Gap(9), s.Align(s.Center))
		b.Children(func() {
			ui.Icon(iconTerminal).Style(s.FontSize(16), s.TextColor(ink), s.NoShrink(true))
			ui.Text(i18n.T("Terminal", "终端")).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})
		b.OnClick(func() {
			if a.workbenchPage == pageTerminal {
				return
			}
			a.setWorkbenchPage(pageTerminal)
			a.publishUI()
		})
		sidebarTrailing(t, visible, len(a.workbenchTerminals()), 20, func() {
			plus := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(s.RGBA(27, 27, 24, 0.08)))).
				Label("rail new terminal").Tooltip(i18n.T("New terminal (⌘T)", "新建终端 (⌘T)"))
			plus.Children(func() {
				ui.Icon(jui.IconPlus).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			plus.OnClick(func() {
				a.newTerminalFromSidebar()
				a.publishUI()
			})
			workbenchPopover(plus, a.bindBool(&a.terminalsView().picker), func(ui.Element) { a.terminalHostPickerPanel() })
		})
	})
}

func (a *App) workbenchPageView() {
	page := sel(a, func() workbenchPage {
		page := a.workbenchPage
		switch {
		case page == pageChat && a.activeBotChat() != nil:
			page = pageBot
		case page == pageBot && a.active() != nil && a.activeBotChat() == nil:
			page = pageChat
		}
		return page
	})
	ui.DynamicOn(page.Get, func(page workbenchPage) {
		ui.Box().Key("workbench page "+strconv.Itoa(int(page))).Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Enter(s.Opacity(0), s.X(6)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, Pose: true}),
		).Children(func() {
			switch page {
			case pageBot:
				a.workbenchBotPage()
			case pageGit:
				a.workbenchGitPage()
			case pageGitHub:
				a.workbenchGitHubPage()
			case pageTerminal:
				a.workbenchTerminalPage()
			case pageFiles:
				a.workbenchFilesPage()
			case pageSchedules:
				a.workbenchSchedulesPage()
			default:
				a.workbenchChatPage()
			}
		})
	})
}

type workbenchChatRowKey struct {
	deleting bool
	// hibernated marks the resting row of a chat whose engine the host
	// reclaimed: only a row with nothing else to say ever shows it.
	hibernated bool
	dot        s.Color
	title      string
	botTag     string
	age        string
	preview    string
}

func (a *App) workbenchChatRow(chat *chatState, tr s.Attr) {
	c := ui.Current()
	t := c.Theme()
	deleting := sel(a, func() bool { return a.chatDeleting(chat.meta.ID) })
	active := sel(a, func() bool { return !a.chatDeleting(chat.meta.ID) && a.active() == chat })
	label := sel(a, func() string {
		if a.chatDeleting(chat.meta.ID) {
			return "chat deleting " + chat.meta.ID
		}
		return "chat row " + chat.meta.ID
	})
	row := sel(a, func() workbenchChatRowKey {
		key := workbenchChatRowKey{
			deleting: a.chatDeleting(chat.meta.ID),
			dot:      jui.InkTertiaryColor(t),
		}
		activity, _ := a.chatActivityFor(chat)
		attention := false
		switch activity {
		case chatRowWorking:
			key.dot = s.Palette.Success
		case chatRowBlocked, chatRowApproval:
			key.dot = s.Palette.Warning
			attention = true
		case chatRowQuestion:
			key.dot = s.Palette.Danger
			attention = true
		}
		if _, lost := chatOrchAlert(chat); lost {
			key.dot = s.Palette.Danger
			attention = true
		}
		if activity == chatRowIdle && !attention {
			switch {
			case a.remoteChatWorking(chat):
				key.dot = s.Palette.Success
			case a.chatUnread(chat.meta.ID):
				key.dot = jui.UnreadDotColor(t)
			default:
				key.hibernated = a.remoteChatHibernated(chat)
			}
		}
		key.title = sidebarChatTitle(chat.meta.Title)
		key.botTag = a.sidebarChatBotLabel(chat)
		key.age = sidebarChatAge(chat, time.Now())
		key.preview = workbenchChatPreview(chat)
		return key
	})
	b := ui.ButtonBase().Key("wb-chat:"+chat.meta.ID).Style(tr,
		s.Width(s.Fill), s.Height(46), s.Radius(7), s.Padding(5, 8), s.Gap(7), s.Align(s.Center),
		s.When(func() bool { return active.Get() }, s.Background(jui.SidebarSelectedFill(t))),
		s.When(func() bool { return !active.Get() && !deleting.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover))),
		s.Enter(s.Opacity(0)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}),
		ui.LiveOpacity(func() float32 {
			if deleting.Get() {
				return 0.55
			}
			return 1
		})).Label(label)
	b.Children(func() {
		ui.DynamicOn(row.Get, func(row workbenchChatRowKey) {
			// A hibernated row keeps its state colour but loses its fill: the
			// ring says "asleep" without relying on colour alone, and the
			// colour still says which state it fell asleep in.
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
				s.When(row.hibernated, s.BorderWidth(1.3), s.BorderColor(row.dot.Alpha(0.75))),
				s.When(!row.hibernated, s.Background(row.dot))).
				Label("chat status " + chat.meta.ID)
			titleColor := s.Palette.Text
			switch {
			case row.deleting:
				titleColor = s.Palette.TextMuted
			case row.hibernated:
				titleColor = jui.HibernatedInkColor(t)
			}
			previewColor := s.Palette.TextMuted
			if row.hibernated {
				previewColor = jui.HibernatedMutedColor(t)
			}
			titleTooltip := row.title
			if row.hibernated {
				titleTooltip = row.title + "\n" + i18n.T("Engine hibernated; the next message starts it again", "引擎已休眠，发送后会自动恢复")
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(row.title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(400), s.TextColor(titleColor), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Tooltip(titleTooltip)
					if row.botTag != "" && !row.deleting {
						a.workbenchChatBotTag(chat, row.botTag)
					}
					ui.Box().Style(s.Grow(1))
					if row.deleting {
						ui.Text("Deleting").Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.
							TextMuted), s.SingleLine(true), s.NoShrink(true))
					} else if row.age != "" {
						ui.Text(row.age).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
					}
				})
				if row.deleting {
					ui.Text("Deleting…").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true))
				} else {
					ui.Text(row.preview).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(previewColor), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				}
			})
		})
	})
	b.ContextMenu(func(m *ui.Menu) { a.sidebarChatMenuItems(m, chat) })
	a.hostRebindPopover(b, hostRebindChat, chat.meta.ID)
	b.OnClick(func() {
		if a.chatDeleting(chat.meta.ID) {
			return
		}
		a.selectChat(chat.meta.ID)
		a.publishUI()
	})
}

// workbenchChatPreview is the row's second line: the newest message. A chat
// with no text yet keeps the line with a placeholder, so the two-line rhythm
// never collapses.
func workbenchChatPreview(chat *chatState) string {
	if chat != nil {
		if text := strings.TrimSpace(hostcore.ChatPreview(chat.items)); text != "" {
			return text
		}
	}
	return "No messages yet"
}

// workbenchChatBotTag draws the source of a work chat the bot opened: the
// owning bot's face and name, on the title line after the title.
func (a *App) workbenchChatBotTag(chat *chatState, name string) {
	c := ui.Current()
	t := c.Theme()
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	botID := normalizeChatRef(chat.meta.BotID)
	src, custom := a.botAvatarSource(t, projectID, botID)
	ui.Row().Style(s.Gap(4), s.Padding(1, 5), s.Radius(4), s.Background(s.Palette.SurfaceHover), s.NoShrink(true), s.Align(s.Center)).Label("chat bot tag " + name).Children(func() {
		face := ui.Row().Style(s.Width(12), s.Height(12), s.NoShrink(true))
		face.Children(func() {
			switch {
			case src == nil:
				ui.Icon(jui.IconBot).Style(s.FontSize(8), s.TextColor(s.Palette.TextMuted))
			case custom:
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Cover).Style(s.Width(11), s.Height(11), s.Radius(1.5))
			default:
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(10), s.Height(10), s.Radius(1))
			}
		})
		ui.Text(botCapRunes(name, 8)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.
			TextMuted), s.SingleLine(true))
	})
}

func (a *App) workbenchChatPage() {
	c := ui.Current()
	t := c.Theme()
	visible := selFunc(a, func() []*chatState { return a.workbenchVisibleChats(a.workbenchChats()) }, workbenchSameChatStates)
	filterOpen := sel(a, func() bool { return a.workbenchChatFilterOpen })
	unreadOnly := sel(a, func() bool { return a.workbenchUnreadOnly })
	filterSig := a.bindString(&a.workbenchChatFilter)
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Label("workbench chat list").Style(s.Width(workbenchChatListWidth), s.NoShrink(true), s.Height(s.Fill), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0.5, 0, 0)).Children(func() {
			ui.Row().Label("workbench chat list header").Style(s.Height(44), s.NoShrink(true), s.Width(s.Fill), s.Padding(0, 14), s.Gap(8), s.Align(s.Center), s.BorderColor(s.Palette.
				Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
				ui.Text(i18n.T("Recent", "最近对话")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.
					Text), s.SingleLine(true))
				ui.Textf("%d", sel(a, func() int { return len(a.workbenchChats()) })).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(inkTertiaryColor(t)), s.SingleLine(true))
				ui.Spacer()
				filter := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
					s.Hover(s.Background(s.Palette.SurfaceHover))).
					Label("workbench chat filter button").Tooltip(i18n.T("Filter chats", "筛选对话"))
				filter.Children(func() {
					ui.DynamicOn(filterOpen.Get, func(open bool) {
						filterIcon := iconFilter
						if open {
							filterIcon = iconClose
						}
						ui.Icon(filterIcon).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
					})
				})
				filter.OnClick(func() {
					a.workbenchChatFilterOpen = !a.workbenchChatFilterOpen
					if !a.workbenchChatFilterOpen {
						a.workbenchChatFilter = ""
						filterSig.Set("")
					}
					a.publishUI()
				})
				chip := ui.ButtonBase().Style(s.Height(22), s.Radius(6), s.Padding(0, 7), s.Gap(5), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
					s.When(unreadOnly, s.Background(s.Palette.Surface)),
					s.When(func() bool { return !unreadOnly.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
					Label("unread filter").Tooltip(i18n.T("Show only unread chats", "仅显示未读对话"))
				chip.Children(func() {
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(s.Palette.Danger), s.NoShrink(true))
					ui.Text(i18n.T("Unread", "未读")).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
				chip.OnClick(func() {
					a.workbenchUnreadOnly = !a.workbenchUnreadOnly
					a.publishUI()
				})
			})
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(func() float32 {
					if filterOpen.Get() {
						return 36
					}
					return 0
				}),
				s.Overflow(s.Clip),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut}, Height: true}),
			).Children(func() {
				ui.Show(filterOpen, func() {
					bar := ui.Row().Style(s.Width(s.Fill), s.Height(36), s.NoShrink(true), s.Padding(4, 10), s.BorderColor(s.Palette.
						Border), s.BorderWidth(0, 0, 0.5, 0),
						s.Enter(s.Opacity(0)),
						ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
					bar.Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Radius(6), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.Background(s.Palette.
							SurfaceHover)).Children(func() {
							ui.Icon(iconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.TextInputBase(filterSig).
								Placeholder("Filter chats").OnChange(func() {
								a.workbenchChatFilter = filterSig.Peek()
								a.publishUI()
							}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(s.Palette.
								Text)).
								Label("workbench chat filter").AutoFocus()
						})
					})
				})
			})
			ui.Show(func() bool { return len(visible.Get()) == 0 }, func() {
				ui.Text(i18n.T("No chats", "暂无对话")).Style(s.FontSize(13), s.TextColor(s.Palette.
					TextMuted), s.Padding(8, 8))
			}, func() {
				tr := a.listExitTransition("wb-chat-list:"+a.selectedProjectID, nil, jui.ListRowExitTransition)
				ui.List(visible, func(chat *chatState) string { return chat.meta.ID }, func(chat *chatState, _ ui.ListRow) {
					a.workbenchChatRow(chat, tr)
				}).Label("workbench chat list scroll").
					Style(s.Grow(1), s.MinHeight(0), s.Padding(6, 8, 0, 8), s.Margin(0, 0, 6, 0)).
					RowHeight(46).
					MoveAnimation(ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseInOut})
			})
		})
		ui.Column().Label("chat pane").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).
			ObserveInput(a.observeActiveChatInput).Children(func() {
			a.chatHeader()
			a.chatColumnContent()
		})
	})
}

func workbenchSameChatStates(a, b []*chatState) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// workbenchVisibleChats applies the chat list header's own filter and unread
// toggle without touching the rail's project filter.
func (a *App) workbenchVisibleChats(chats []*chatState) []*chatState {
	if a.workbenchChatFilter == "" && !a.workbenchUnreadOnly {
		return chats
	}
	out := make([]*chatState, 0, len(chats))
	for _, chat := range chats {
		if a.workbenchUnreadOnly && !a.chatUnread(chat.meta.ID) {
			continue
		}
		if !workbenchTabMatch(a.workbenchChatFilter, chat) {
			continue
		}
		out = append(out, chat)
	}
	return out
}

func (a *App) workbenchBotBoard(chat *chatState) {
	c := ui.Current()
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	if projectID == "" {
		return
	}
	botID := botChatScopeID(chat)
	project, _ := a.projectByID(projectID)
	projectName := botHeaderProjectName(project, projectID)
	board := a.botProjectBoard(projectID, botID)
	now := time.Now()
	t := c.Theme()
	rows := board.Rows()
	latest := int64(0)
	for _, row := range rows {
		if row.LastActivity > latest {
			latest = row.LastActivity
		}
	}
	ui.Column().Label("bot board card").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		ui.Row().Label("bot board head").Style(s.Width(s.Fill), s.Height(52), s.Padding(0, 14), s.Gap(7), s.Align(s.Center), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0, 0.5, 0)).
			Children(func() {
				ui.Text(i18n.T("Board", "看板")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text))
				ui.Text(projectName).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				jui.IconButton(jui.IconRefresh, "refresh board", "Refresh board", false, a.refresh)
				jui.IconButton(jui.IconGear, "settings", "Settings", false, a.openSettings)
			})
		ui.Row().Label("bot board sub").Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 14), s.Align(s.Center)).Children(func() {
			ui.Text(strconv.Itoa(len(rows))+" items").Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.
				TextMuted), s.SingleLine(true))
			ui.Spacer()
			if latest > 0 {
				ui.Text("Updated "+time.UnixMilli(latest).Local().Format("15:04")).
					Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
		})
		ui.ScrollView().Label("bot board scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 10, 8, 10)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				for _, group := range board.Groups {
					ui.Column().Style(s.Width(s.Fill)).Children(func() {
						ui.Row().Style(s.Height(24), s.Padding(0, 4), s.Gap(6), s.Align(s.Center)).
							Label("board group " + group.Key).Children(func() {
							ui.Text(group.Title).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.
								TextMuted), s.SingleLine(true))
							ui.Text(strconv.Itoa(len(group.Rows))).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
						})
						if len(group.Rows) == 0 {
							ui.Row().Style(s.Height(24), s.Padding(0, 9)).Label("board group empty " + group.Key).
								Children(func() {
									ui.Text("—").Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
								})
							return
						}
						for _, row := range group.Rows {
							state := row.Status
							if age := botBoardActivityLabel(row.LastActivity, now); age != "" {
								state += " · " + age
							}
							prominentBg := s.Color{}
							if t.Dark {
								prominentBg = t.Warning.Mix(t.Background, 0.90)
							} else {
								prominentBg = s.Hex("#FEFBE9")
							}
							b := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(38), s.Radius(7), s.Padding(0, 9), s.Gap(7),
								s.When(botBoardGroupProminent(group.Key), s.Background(prominentBg)),
								s.Hover(s.Background(s.Palette.SurfaceHover))).Label("board row " + row.ChatID).
								Tooltip(botBoardRowTip(row, now)).Children(func() {
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(botBoardDotColor(t, group.Key))).Label("board dot " + row.ChatID)
								ui.Text(row.Title).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(row.Title)
								ui.Text(state).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(botBoardStatusColor(t, group.Key)), s.SingleLine(true), s.NoShrink(true))
							})
							b.OnClick(func() {
								a.selectChat(row.ChatID)
								a.publishUI()
							})
						}
					})
				}
			})
		})
		ui.Row().Label("bot board foot").Style(s.Width(s.Fill), s.Height(42), s.NoShrink(true), s.Padding(0, 14), s.Gap(7), s.Align(s.Center), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
			ui.Icon(iconTarget).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("Goals", "目标")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Spacer()
			ui.Icon(jui.IconChevronRight).Style(s.FontSize(9), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
		})
	})
}

type workbenchBotPageKey struct {
	chatID string
	memory bool
}

func (a *App) workbenchBotPage() {
	c := ui.Current()
	key := sel(a, func() workbenchBotPageKey {
		chat := a.activeBotChat()
		if chat == nil {
			return workbenchBotPageKey{}
		}
		return workbenchBotPageKey{chatID: chat.meta.ID, memory: a.botMemoryVisible(chat)}
	})
	ui.DynamicOn(key.Get, func(key workbenchBotPageKey) {
		chat := a.activeBotChat()
		if chat == nil {
			chatEmptyState("没有 Bot")
			return
		}
		if key.memory {
			ui.Column().Label("bot page").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
				a.chatHeader()
				ui.Column().Label("bot memory body").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					a.botMemorySubview()
				})
			})
			return
		}
		t := c.Theme()
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Label("bot conversation").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).
				ObserveInput(a.observeActiveChatInput).Children(func() {
				a.chatHeader()
				a.chatColumnContent()
			})
			ui.Column().Label("bot board column").Style(s.Width(workbenchBotBoardWidth), s.NoShrink(true), s.Height(s.Fill), s.Background(jui.InspectorSurface(t)), s.BorderColor(s.Palette.
				Border), s.BorderWidth(0, 0, 0, 0.5)).
				Children(func() {
					workbenchRebuild(a.workbenchRepaint(), func() {
						a.workbenchBotBoard(chat)
					})
				})
		})
	})
}

func (a *App) workbenchGitHeader() {
	st := a.git.data.Status
	branch := strings.TrimSpace(st.Branch)
	if branch == "" {
		branch = "main"
	}
	hasBranches := sel(a, func() bool { return len(a.git.data.Branches) > 0 })
	hasWorktrees := sel(a, func() bool { return len(a.git.data.Worktrees) > 1 })
	hasAheadBehind := sel(a, func() bool {
		st := a.git.data.Status
		return st.Ahead > 0 || st.Behind > 0
	})
	moreOpen := sel(a, func() bool { return a.git.moreOpen })
	branchName := sel(a, func() string {
		branch := strings.TrimSpace(a.git.data.Status.Branch)
		if branch == "" {
			branch = "main"
		}
		return branch
	})
	aheadBehind := sel(a, func() string {
		st := a.git.data.Status
		return "↑" + strconv.Itoa(st.Ahead) + " ↓" + strconv.Itoa(st.Behind)
	})
	ui.Row().Label("git panel header").Style(s.Height(44), s.Width(s.Fill), s.Padding(0, 16), s.Gap(8), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			ui.Show(hasBranches, func() {
				a.gitBranchSelector()
			}, func() {
				ui.Icon(jui.IconBranch).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(branchName).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.
					Text), s.SingleLine(true)).Tooltip(i18n.T("Current branch", "当前分支"))
			})
			ui.Show(hasWorktrees, func() {
				a.gitWorktreeSelector()
			})
			ui.Show(hasAheadBehind, func() {
				ui.Text(aheadBehind).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
			})
			ui.Spacer()
			a.workbenchGitViewControls()
			a.gitSyncControl()
			jui.IconButton(jui.IconRefresh, "refresh git", "刷新 (⌘R)", false, a.refreshGitPanel)
			more := ui.ButtonBase().Style(s.Width(26), s.Height(26), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
				s.When(moreOpen, s.Background(s.Palette.SurfaceHover)),
				s.Hover(s.Background(s.Palette.SurfaceHover))).Label("git more").
				Tooltip(i18n.T("More Git actions", "更多 Git 操作"))
			more.Children(func() { ui.Icon(jui.IconMore).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)) })
			more.OnClick(func() {
				a.git.moreOpen = !a.git.moreOpen
				a.publishUI()
			})
			ui.Popover(more, a.bindBool(&a.git.moreOpen), func(panel ui.Element) { panel.Style(popoverIn); a.gitMorePanel() })
		})
}

func (a *App) workbenchGitHistory() {
	c := ui.Current()
	t := c.Theme()
	filterOpen := sel(a, func() bool { return a.git.historyFilterOpen || a.git.historyFilter != "" })
	filterSig := a.bindString(&a.git.historyFilter)
	ui.Show(filterOpen, func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Padding(4, 10), s.Gap(6), s.Align(s.Center), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 7), s.Gap(5), s.Align(s.Center), s.Radius(5), s.Background(s.Palette.
				SurfaceHover)).Children(func() {
				ui.Icon(jui.IconSearch).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
				ui.TextInputBase(filterSig).
					Placeholder("搜索提交 (⌘P)").OnChange(func() {
					a.git.historyFilter = filterSig.Peek()
					a.publishUI()
				}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.
					Text)).
					Label("git history filter").AutoFocus()
			})
			gitRowAction(jui.IconEsc, "close history filter", "关闭搜索", false, func() {
				a.git.historyFilter = ""
				filterSig.Set("")
				a.git.historyFilterOpen = false
				a.publishUI()
			})
		})
	})
	workbenchRebuild(a.workbenchRepaint(), func() {
		allCommits := a.git.data.Log.Commits
		if len(allCommits) == 0 {
			ui.Text(i18n.T("No history", "没有历史")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(10, 12))
			return
		}
		commits := a.filteredGitCommits(allCommits)
		if len(commits) == 0 {
			ui.Text(i18n.T("No matching commits", "没有匹配的提交")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
				TextMuted), s.Padding(12, 12))
			return
		}
		now := time.Now()
		ui.ScrollView().Label("workbench git log").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(6, 8)).Children(func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				for i, commit := range commits {
					if day := commitDayLabel(commit.Time, now); day != "" &&
						(i == 0 || day != commitDayLabel(commits[i-1].Time, now)) {
						gitDayCaption(day)
					}
					selected := commit.Hash == a.git.selectedCommit.Hash
					row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(44), s.Radius(7), s.Padding(6, 9), s.Gap(8), s.Align(s.Center),
						s.When(selected, s.Background(jui.SidebarSelectedFill(t))),
						s.When(!selected, s.Hover(s.Background(s.Palette.SurfaceHover)))).Label("commit " + commit.Hash).
						Tooltip(commit.Hash + "\n" + commitTimeTip(commit)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(commit.Subject).Key("git commit subject "+commit.Hash).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.
								Text), s.SingleLine(true), s.MinWidth(0), s.Enter(s.Opacity(0), s.X(4)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, Pose: true})).Tooltip(commit.Subject)
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
								ui.Text(commit.Short).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
								if author := strings.TrimSpace(gitAuthor(commit)); author != "" {
									ui.Text(author).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
								}
								ui.Text(relativeTime(commit.Time, now)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
								if refs := strings.TrimSpace(commit.Refs); refs != "" {
									ui.Box().Style(s.Padding(1, 5), s.Radius(4), s.Background(s.Palette.SurfaceHover), s.MaxWidth(110), s.MinWidth(0)).Tooltip(refs).Children(func() {
										ui.Text(refs).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.Accent), s.SingleLine(true), s.MinWidth(0))
									})
								}
							})
						})
					})
					row.OnClick(func() {
						a.selectGitCommit(commit)
						a.publishUI()
					})
				}
				if a.git.logErr != "" {
					ui.Text(a.git.logErr).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Danger), s.Padding(6, 9))
				}
				if a.git.data.Log.Truncated && a.currentLogLimit() < gitLogMax {
					more := ui.ButtonBase().Label("load more git log").Style(s.Width(s.Fill), s.Height(30), s.Radius(6), s.Margin(4, 0, 0, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(6),
						s.When(!a.git.logLoading, s.Hover(s.Background(s.Palette.SurfaceHover)))).
						Disabled(a.git.logLoading)
					more.Children(func() {
						if a.git.logLoading {
							a.spinner("git-log-more", s.Palette.TextMuted)
							ui.Text("正在加载更多…").Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
						} else {
							ui.Text("加载更多历史").Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
						}
					})
					more.OnClick(func() {
						a.loadMoreGitLog()
						a.publishUI()
					})
				}
			})
		})
	})
}

func (a *App) workbenchGitHubPage() {
	a.ensureGitHubLoaded()
	ui.Column().Label("workbench github page").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		a.githubPanelView()
	})
}

type workbenchGitPaneKey struct {
	history      bool
	allChanges   bool
	selectedPath string
	entries      int
	firstPath    string
	commit       string
}

func (a *App) workbenchGitPage() {
	c := ui.Current()
	a.git.open = true
	a.workbenchGitShortcuts()
	t := c.Theme()
	opsWidth := float32(336)
	historyTab := sel(a, func() bool { return a.git.historyTab })
	pane := sel(a, func() workbenchGitPaneKey {
		commit := ""
		if a.git.selectedCommit.Hash == "" {
			if commits := a.git.data.Log.Commits; len(commits) > 0 {
				commit = commits[0].Hash
			}
		} else {
			commit = a.git.selectedCommit.Hash
		}
		firstPath := ""
		if entries := a.git.data.Status.Entries; len(entries) > 0 {
			firstPath = entries[0].Path
		}
		return workbenchGitPaneKey{
			history:      a.git.historyTab,
			allChanges:   a.git.allChanges,
			selectedPath: a.git.selectedPath,
			entries:      len(a.git.data.Status.Entries),
			firstPath:    firstPath,
			commit:       commit,
		}
	})
	ui.Row().Label("workbench git page").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Label("git ops").Style(s.Width(opsWidth), s.NoShrink(true), s.Height(s.Fill), s.BorderColor(s.Palette.
			Border), s.Background(jui.InspectorSurface(t)), s.BorderWidth(0, 0.5, 0, 0)).Children(func() {
			a.workbenchGitTabs()
			a.git.split = true
			ui.Show(historyTab, func() {
				a.workbenchGitHistory()
			}, func() {
				a.workbenchGitChangesPane()
			})
			a.git.split = false
		})
		ui.Column().Label("git main").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			a.workbenchGitHeader()
			a.gitActionNotice()
			a.workbenchGitFindBar()
			ui.ScrollView().Label("git main scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(12, 16)).Children(func() {
				ui.DynamicOn(pane.Get, func(pane workbenchGitPaneKey) {
					if pane.history {
						commits := a.git.data.Log.Commits
						if len(commits) == 0 {
							ui.Text(i18n.T("No history", "没有历史")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
							return
						}
						commit := a.git.selectedCommit
						if commit.Hash == "" {
							commit = commits[0]
						}
						ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							ui.Text(commit.Subject).Key("git header "+commit.Hash).Style(s.FontSize(textSize(textInterface, 3)), s.FontWeight(600), s.TextColor(s.Palette.
								Text), s.Width(s.Fill), s.Enter(s.Opacity(0), s.X(4)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, Pose: true})).Tooltip(commit.Subject)
							ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
								copyHash := ui.ButtonBase().Label("copy commit hash").Tooltip("复制完整 Hash: "+commit.Hash).
									Style(s.Padding(2, 5), s.Radius(4), s.Gap(4), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
								copyHash.Children(func() {
									ui.Text(commit.Short).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
									ui.Icon(iconClipboard).Style(s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
								})
								copyHash.OnClick(func() {
									c.WriteClipboard(commit.Hash)
									a.notify("已复制 "+commit.Short, false)
								})
								ui.Text(gitAuthor(commit)).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
									TextMuted), s.SingleLine(true))
								if commit.Time > 0 {
									ui.Text(time.Unix(commit.Time, 0).Format("2006-01-02 15:04")).
										Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
								}
								if commit.Refs != "" {
									ui.Text(commit.Refs).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
										TextMuted), s.SingleLine(true))
								}
							})
							commitSummary := selFunc(a, func() []string {
								paths := make([]string, 0, len(a.git.sections))
								for _, sec := range a.git.sections {
									name := strings.TrimSpace(sec.path)
									if name == "" {
										name = strings.TrimSpace(sec.label)
									}
									if name != "" {
										paths = append(paths, name)
									}
								}
								return paths
							}, slices.Equal)
							diffCounts := sel(a, func() [2]int {
								added, deleted := chatDiffTextCounts(a.git.commitDiff.Text)
								return [2]int{added, deleted}
							})
							ui.Dynamic(func() {
								files := commitSummary.Get()
								counts := diffCounts.Get()
								if len(files) == 0 {
									return
								}
								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.Padding(6, 10), s.Radius(6), s.Background(jui.InspectorSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).Children(func() {
									ui.Text(fmt.Sprintf("%d 个文件", len(files))).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.NoShrink(true))
									if counts[0] > 0 {
										ui.Text(fmt.Sprintf("+%d", counts[0])).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Success), s.NoShrink(true))
									}
									if counts[1] > 0 {
										ui.Text(fmt.Sprintf("-%d", counts[1])).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Danger), s.NoShrink(true))
									}
									for _, p := range files {
										base := filepath.Base(p)
										ui.Box().Style(s.Padding(1, 6), s.Radius(4), s.Background(s.Palette.SurfaceHover)).Tooltip(p).Children(func() {
											ui.Text(base).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
										})
									}
								})
							})
							a.gitPatchSections("")
							if !a.git.diffLoading && a.git.diffErr == "" && len(a.git.sections) == 0 && a.git.selectedCommit.Hash != "" {
								ui.Text("该提交没有文件变更").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Padding(8, 0))
							}
						})
						return
					}
					entries := a.git.data.Status.Entries
					switch {
					case a.git.allChanges:
						a.gitChangeInlinePatch("全部改动", "")
					case a.git.selectedPath != "":
						a.gitChangeInlinePatch(a.git.selectedPath, a.git.selectedPath)
					case len(entries) == 0:
						ui.Text(i18n.T("No changes", "没有变更")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
					default:
						a.gitChangeInlinePatch(entries[0].Path, entries[0].Path)
					}
				})
			})
		})
	})
}

func (a *App) workbenchGitTabs() {
	c := ui.Current()
	t := c.Theme()
	historyTab := sel(a, func() bool { return a.git.historyTab })
	ui.Row().Label("git ops tabs").Style(s.Height(38), s.Width(s.Fill), s.Padding(6, 8), s.Gap(2), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(2), s.Radius(7), s.Background(s.Palette.
				SurfaceHover), s.Gap(2)).Children(func() {
				tab := func(label, text string, count int, selected bool, fn func()) {
					b := ui.ButtonBase().Label(label).Style(s.Grow(1), s.Height(24), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, 6),
						s.When(selected, s.Background(jui.RaisedSurface(t)), s.TextColor(s.Palette.Text)),
						s.When(!selected, s.TextColor(s.Palette.TextMuted)),
						s.When(!selected, s.Hover(s.Background(s.Palette.SurfaceHover))))
					b.Children(func() {
						ui.Text(text).Style(s.FontSize(textSize(textInterface, -1.5)), s.SingleLine(true))
						if count > 0 {
							ui.Text(" "+strconv.Itoa(count)).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
						}
					})
					b.OnClick(func() {
						fn()
						a.publishUI()
					})
				}
				ui.DynamicOn(historyTab.Get, func(history bool) {
					entries := len(a.git.data.Status.Entries)
					tab("git tab changes", "Changes", entries, !history, func() {
						a.switchGitHistoryTab(false)
					})
					tab("git tab history", "History", 0, history, func() {
						a.switchGitHistoryTab(true)
					})
				})
			})
		})
}

func (a *App) workbenchFilesPage() {
	a.ensureFilesLoaded()

	ui.Column().Label("workbench files page").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Label("files panel").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Label("files tree").Style(s.Width(260), s.NoShrink(true), s.Height(s.Fill), s.BorderColor(s.Palette.
				Border), s.BorderWidth(0, 0.5, 0, 0)).Children(func() {
				a.workbenchFilesTreeHeader()
				a.workbenchFilesSearch()
				workbenchRebuild(a.workbenchRepaint(), func() {
					a.workbenchFilesTree()
				})
			})
			ui.Column().Label("files editor pane").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).
				Children(func() {
					a.workbenchFilesEditor()
				})
		})
	})
}

func (a *App) workbenchFilesTreeHeader() {
	target := a.files.req.target
	root := filepath.Base(target.Root)
	if root == "." || root == "/" {
		root = target.Root
	}
	ui.Row().Label("files tree header").Style(s.Height(44), s.Width(s.Fill), s.Padding(0, 14), s.Gap(6), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			ui.Text(i18n.T("Files", "文件")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			if root != "" {
				ui.Text(root).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1)).Tooltip(target.Root)
			}
			ui.Spacer()
			ui.Show(sel(a, func() bool { return a.files.loading }), func() {
				a.spinner("files tree", s.Palette.TextMuted)
			})
			jui.IconButton(jui.IconRefresh, "refresh files", "刷新", false, a.retryFiles)
		})
}

func (a *App) workbenchFilesSearch() {
	ui.Row().Style(s.Width(s.Fill), s.Height(38), s.NoShrink(true), s.Padding(6, 10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Radius(6), s.Background(s.Palette.SurfaceHover), s.Padding(0, 8), s.Gap(6), s.Align(s.Center),
			s.Hover(s.Background(s.Palette.SurfacePressed))).Children(func() {
			ui.Icon(iconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("Go to file…", "跳转到文件…")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1))
		})
	})
}

func (a *App) workbenchFilesTree() {
	c := ui.Current()
	t := c.Theme()
	entries := a.files.data.entries
	dir := a.files.data.dir
	if a.files.data.file != "" && a.files.navigation.dir != "" {
		dir = a.files.navigation.dir
		entries = a.files.navigation.entries
	}
	if dir == "" {
		return
	}
	rows := make([]pathEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Name == ".." {
			continue
		}
		rows = append(rows, entry)
	}
	ui.ScrollView().Label("files tree scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 6)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
			for _, entry := range rows {
				entry := entry
				path := filepath.Join(dir, entry.Name)
				active := !entry.Dir && path == a.files.req.file
				b := ui.ButtonBase().Label("files tree row "+entry.Name).Style(s.Width(s.Fill), s.Height(26), s.Radius(5), s.Padding(0, 8), s.Gap(7), s.Align(s.Center),
					s.When(active, s.Background(jui.SidebarSelectedFill(t))),
					s.When(!active, s.Hover(s.Background(s.Palette.SurfaceHover)))).
					Tooltip(path)
				b.Children(func() {
					if entry.Dir {
						ui.Icon(jui.IconChevronRight).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						ui.Icon(jui.IconFolder).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					} else {
						ui.Box().Style(s.Width(9), s.NoShrink(true))
						ui.Icon(jui.IconFile).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					}
					ui.Text(entry.Name).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.
						Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
				b.OnClick(func() {
					if entry.Dir {
						a.enterFilesDir(entry.Name)
					} else {
						a.openFilesFile(entry.Name)
					}
					a.publishUI()
				})
			}
		})
	})
}

type workbenchFilesPathKey struct {
	revision string
	dirty    bool
	saving   bool
}

func (a *App) workbenchFilesPathBar() {
	c := ui.Current()
	t := c.Theme()
	path := a.files.req.file
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	name := filepath.Base(path)
	status := sel(a, func() workbenchFilesPathKey {
		w := &a.files.workspace
		return workbenchFilesPathKey{revision: w.document.revision, dirty: w.dirty(), saving: w.saving}
	})
	ui.Row().Label("files document head").Style(s.Height(44), s.Width(s.Fill), s.Padding(0, 14), s.Gap(6), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			ui.Text(filepath.Base(dir)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Tooltip(dir)
			ui.Text("/").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
			ui.Text(name).Key("files title "+path).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0), s.Enter(s.Opacity(0), s.X(4)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, Pose: true})).Tooltip(path)
			ui.Spacer()
			ui.Show(func() bool { return status.Get().revision != "" }, func() {
				ui.DynamicOn(status.Get, func(status workbenchFilesPathKey) {
					if status.dirty {
						ui.Text(i18n.T("Unsaved", "未保存")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Warning), s.SingleLine(true))
					} else {
						ui.Text(i18n.T("Saved", "已保存")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					}
					jui.IconButton(jui.IconSave, "save file", "保存", !status.dirty || status.saving, a.saveFilesDocument)
				})
			})
		})
}

type workbenchFilesEditorKey struct {
	rootEmpty bool
	loading   bool
	err       string
	file      string
	loaded    string
	diff      bool
	revision  string
}

func (a *App) workbenchFilesEditor() {
	key := sel(a, func() workbenchFilesEditorKey {
		return workbenchFilesEditorKey{
			rootEmpty: a.files.req.target.Root == "",
			loading:   a.files.loading,
			err:       a.files.data.err,
			file:      a.files.req.file,
			loaded:    a.files.data.file,
			diff:      a.files.data.diff != nil,
			revision:  a.files.workspace.document.revision,
		}
	})
	ui.DynamicOn(key.Get, func(key workbenchFilesEditorKey) {
		if key.rootEmpty {
			a.filesEmptyState()
			return
		}
		if key.loading {
			a.filesLoadingView()
			return
		}
		if key.err != "" {
			a.filesErrorState()
			return
		}
		if key.file == "" || key.loaded == "" {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(iconFile).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Label("files editor empty")
				ui.Text(i18n.T("Select a file", "选择一个文件")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		a.workbenchFilesPathBar()
		a.filesNotices()
		if key.diff {
			a.chatFileDiffView()
			return
		}
		if key.revision != "" {
			a.filesDocumentView()
			return
		}
		a.filesPreviewView()
	})
}

func (a *App) workbenchTerminalPage() {
	selected := selFunc(a, func() *terminalItem {
		if a.terminals.selected == nil || !a.terminalInWorkbenchProject(a.terminals.selected) {
			return nil
		}
		return a.terminals.selected
	}, func(a, b *terminalItem) bool { return a == b })
	ui.DynamicOn(selected.Get, func(item *terminalItem) {
		if item == nil {
			ui.Column().Label("terminal page empty").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).
				Children(func() {
					ui.Icon(iconTerminal).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Label("no terminal")
					ui.Text(i18n.T("Select a terminal", "选择一个终端")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				})
			return
		}
		a.terminalPageView()
	})
}
