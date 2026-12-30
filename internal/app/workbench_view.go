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

	"jijm/internal/core"
	"jijm/internal/i18n"
	"jijm/internal/model"
	jui "jijm/internal/ui"
)

func (a *App) workbenchView() {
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
	a.registerWorkbenchShortcuts()
	ui.Column().Label("workbench base").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
		a.chatDesk()
	})
}

func (a *App) workbenchBandProjectSwitcher() {
	c := ui.Current()
	state := a.sidebarView()
	open := sel(a, func() bool { return a.sidebarState.projectPicker })
	b := ui.ButtonBase().Label("workbench project switcher").Style(
		s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true), s.Margin(0, 0, 0, 8),
		s.When(open, s.Background(s.Palette.SurfaceHover)),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Colors: true})).
		Tooltip(i18n.T("Switch project", "切换项目"))
	name := sel(a, func() string {
		if project, ok := a.selectedProject(); ok {
			return project.Name
		}
		return generalChatName()
	})
	activity := sel(a, func() bool { return a.otherProjectActivity() })
	b.Children(func() {
		ui.Dynamic(func() {
			ui.Text(name.Get()).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(func() float32 {
				if c.Size().Get().Width < deskUltraNarrowWidth {
					return 88
				}
				return 120
			}))
			if activity.Get() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.Background(func() s.Color { return jui.UnreadDotColor(ui.Current().Theme()) }), s.NoShrink(true)).
					Label("project switcher activity").
					Tooltip(i18n.T("Other project active", "其他项目有动态"))
			}
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
		})
	})
	b.OnClick(func() {
		state.projectPicker = !state.projectPicker
		a.publishUI()
	})
	workbenchPopover(b, a.bindBool(&state.projectPicker), func(ui.Element) { a.sidebarProjectPickerPanel() })
}

func (a *App) workbenchBotRow(entry sidebarBotEntry, layout s.Attr, hl *slidingListHighlight) {
	t := ui.Current().Theme()
	projectID, bot, chat, name := entry.project.ID, entry.bot, entry.chat, entry.name
	active := sel(a, func() bool { return chat != nil && chat.meta.ID == a.activeChatID })
	type indicator struct {
		kind   botStatus
		status string
		color  s.Color
		ring   bool
	}
	activity := sel(a, func() indicator {
		project, _ := a.projectByID(projectID)
		kind, ink := a.sidebarBotCardState(t, project, chat)
		switch kind {
		case botStatusIdle:
			if chat != nil && a.chatUnreadState(chat) {
				return indicator{kind, i18n.T("New reply", "新回复"), jui.InkTertiaryColor(t), true}
			}
		case botStatusRunning:
			ink = t.Success
		}
		return indicator{kind, kind.label(), ink, false}
	})
	instr := botCapRunes(strings.Join(strings.Fields(bot.Instructions), " "), 36)
	rowStyle := s.Of(layout, jui.ListRowStyle(sidebarRowHeight))
	if hl == nil {
		rowStyle = s.Of(rowStyle, s.When(active, sidebarActiveRow(t)),
			s.When(func() bool { return !active.Get() }, s.Hover(s.Background(t.Text.Alpha(.09)))))
	}
	b := ui.ButtonBase().Key("wb-bot:" + projectID + ":" + bot.Key()).Label("bot row " + name).
		Style(rowStyle).
		Tooltip(func() string {
			tip := name + " · " + activity.Get().status
			if entry.project.BotHome {
				if len(entry.projects) > 0 {
					tip += "\n" + i18n.T("Projects: ", "负责项目：") + strings.Join(entry.projects, "、")
				} else {
					tip += "\n" + i18n.T("Unassigned", "未分配")
				}
			}
			if instr != "" {
				tip += "\n" + instr
			}
			return tip
		})
	b.Children(func() {
		picture := a.botAvatarPicture(projectID, bot.Key())
		ui.Box().Style(s.Width(20), s.Height(20), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).
			Label("bot row avatar " + bot.Key()).Children(func() {
			ui.Dynamic(func() {
				v := picture.Get()
				botAvatarGlyph(21, 5, 14, v.src, v.custom)
			})
			ui.Show(func() bool { return activity.Get().kind != botStatusIdle || activity.Get().ring }, func() {
				ui.Box().Label("bot status "+bot.Key()).Style(s.Position(s.Absolute), s.Bottom(-1), s.Right(-1),
					s.Width(7), s.Height(7), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
					s.BorderWidth(1), s.BorderColor(s.Palette.Background),
					s.Background(func() s.Color {
						if activity.Get().ring {
							return s.Palette.Background
						}
						return activity.Get().color
					})).Children(func() {
					ui.Show(sel(a, func() bool { return activity.Get().ring }), func() {
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(s.Transparent),
							s.BorderWidth(1.2), s.BorderColor(func() s.Color { return activity.Get().color }))
					})
				})
			})
		})
		ui.Text(name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(400), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
		if entry.project.BotHome && name == BotDefaultName && len(entry.projects) > 0 {
			hint := "· " + botCapRunes(entry.projects[0], 10)
			if len(entry.projects) > 1 {
				hint += fmt.Sprintf(" +%d", len(entry.projects)-1)
			}
			ui.Text(hint).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
		}
	})
	b.ContextMenu(func(m *ui.Menu) {
		m.Style(jui.MenuStyle())
		m.Item(i18n.T("Open", "打开")).Icon(jui.IconBotMenu).OnClick(func() {
			a.openBot(projectID, bot.Key())
			a.publishUI()
		})
		m.Item(i18n.T("Projects…", "项目…")).Icon(jui.IconFolderMenu).Disabled(a.projectSaving).OnClick(func() {
			a.openBotProjects(projectID, bot.Key())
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
		m.Item(i18n.T("Rename…", "重命名…")).Icon(jui.IconPencilMenu).Disabled(a.projectSaving).OnClick(func() {
			a.openBotRename(projectID, bot.Key(), name)
			a.publishUI()
		})
		m.Separator()
		canDelete := entry.project.BotHome || bot.Key() != normalizeChatRef(projectID)
		delBot := m.Item(i18n.T("Delete Bot", "删除 Bot")).Icon(jui.IconTrashMenu).Danger().Disabled(a.projectSaving || !canDelete)
		if !canDelete {
			delBot.Tooltip(i18n.T("Default Bot", "默认 Bot 不可删"))
		}
		delBot.OnClick(func() {
			a.requestDeleteBotFrom(projectID, bot.Key(), confirmAnchorBotRow)
			a.publishUI()
		})
	})
	a.confirmDeletePopover(b, confirmAnchorBotRow, deleteBotKind, bot.Key(), projectID, ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 8})
	if hl != nil && chat != nil {
		key := chatHighlightKey(chat.meta.ID)
		hl.register(key, b)
		ui.OnCleanup(func() { hl.unregister(key, b) })
	}
	b.OnClick(func() {
		a.openBot(projectID, bot.Key())
		a.publishUI()
	})
}

type workbenchChatRowKey struct {
	deleting bool

	hibernated bool

	dot      s.Color
	ring     bool
	working  bool
	toolIcon chatRowToolIconKind
	activity chatRowActivity
	title    string
	age      string
	// host names the machine holding this chat's session, set only for
	// remote chats: a local row needs no label, a remote one must not
	// look like it runs on this device.
	host    string
	hostTip string

	subLabel string
	subColor s.Color
	subText  string
}

type chatRowBackdropKey struct {
	active   bool
	fresh    bool
	deleting bool
}

var (
	chatRowSlotFade = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut},
		Opacity:   true,
	})
	chatRowRevealDesktop = s.Of(
		s.Opacity(0),
		s.GroupHover(s.Opacity(1)),
		s.GroupFocusWithin(s.Opacity(1)),
		chatRowSlotFade,
	)
	chatRowRevealMobile = s.Of(s.Opacity(1), chatRowSlotFade)
	historySlotRest     = s.Of(
		s.Opacity(1),
		s.GroupHover(s.Opacity(0)),
		s.GroupFocusWithin(s.Opacity(0)),
		chatRowSlotFade,
	)
	historySlotHovered = s.Of(
		s.Opacity(0),
		s.GroupHover(s.Opacity(1)),
		s.GroupFocusWithin(s.Opacity(1)),
		chatRowSlotFade,
	)
)

func chatRowReveal(mobile bool) s.Attr {
	if mobile {
		return chatRowRevealMobile
	}
	return chatRowRevealDesktop
}

func (a *App) workbenchChatRow(chat *chatState, tr s.Attr, hl *slidingListHighlight, index int, activeSel *ui.Selector[string]) {
	deleting := sel(a, func() bool { return a.chatDeleting(chat.meta.ID) })
	var active *ui.Memo[bool]
	if activeSel != nil {
		active = ui.NewMemo(func() bool { return !deleting.Get() && activeSel.Is(chat.meta.ID) })
	} else {
		active = sel(a, func() bool { return !a.chatDeleting(chat.meta.ID) && a.assets.activeID == "" && a.active() == chat })
	}
	fresh := sel(a, func() bool { return !a.chatDeleting(chat.meta.ID) && a.chatUnreadState(chat) })
	backdrop := ui.NewMemo(func() chatRowBackdropKey {
		return chatRowBackdropKey{active: active.Get(), fresh: fresh.Get() && !active.Get(), deleting: deleting.Get()}
	})
	label := ui.NewMemo(func() string {
		if deleting.Get() {
			return "chat deleting " + chat.meta.ID
		}
		return "chat row " + chat.meta.ID
	})
	row := sel(a, func() workbenchChatRowKey {
		now := a.frameTime()
		key := workbenchChatRowKey{
			deleting: a.chatDeleting(chat.meta.ID),
		}
		activity, run := a.chatActivityFor(chat)
		key.activity = activity
		attention := false
		switch activity {
		case chatRowWorking:
			key.dot = s.Palette.Success
			key.working = true
			key.toolIcon = runningChatToolIcon(chat)
		case chatRowBlocked, chatRowApproval:
			key.dot = s.Palette.Warning
			attention = true
		case chatRowQuestion, chatRowError:
			key.dot = s.Palette.Danger
			attention = true
		}
		if activity == chatRowIdle && !attention {
			switch {
			case a.remoteChatWorking(chat):
				key.dot = s.Palette.Success
				key.working = true
				key.toolIcon = runningChatToolIcon(chat)
			case a.chatUnreadState(chat):
				key.dot = s.Palette.Text
				key.ring = true
			default:
				key.hibernated = a.remoteChatHibernated(chat)
			}
		}
		key.title = sidebarChatTitle(chat.meta.Title)
		if label, tip := a.headerHostLabel(chat); label != "" && label != "Local" {
			key.host, key.hostTip = label, tip
		}
		key.age = sidebarChatAge(chat, now)
		if !key.deleting {
			key.subLabel, key.subText = chatRowSubtitle(chat, activity, run, now)
			switch activity {
			case chatRowQuestion, chatRowError:
				key.subColor = s.Palette.Danger
			case chatRowBlocked, chatRowApproval:
				key.subColor = s.Palette.Warning
			case chatRowWorking:
				key.subColor = s.Palette.Success
			}
		}
		return key
	})
	rowStyle := s.Of(tr,
		s.Position(s.Relative), s.Width(s.Fill),
		s.Height(func() float32 {
			if row.Get().subLabel != "" || row.Get().subText != "" {
				return 43
			}
			return 26
		}),
		s.Radius(jui.RadiusSM), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		jui.ListRowMotion(index),
		ui.LiveOpacity(func() float32 {
			if deleting.Get() {
				return 0.55
			}
			return 1
		}))

	rowStyle = s.Of(rowStyle, s.When(func() bool { return fresh.Get() && !active.Get() && !deleting.Get() }, s.Background(s.Palette.SurfaceHover)))

	if hl == nil {
		rowStyle = s.Of(rowStyle, s.When(func() bool { return active.Get() }, s.Of(s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))),
			s.When(func() bool { return !active.Get() && !deleting.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover))))
	}
	b := ui.ButtonBase().Key("wb-chat:" + chat.meta.ID).Style(rowStyle).Label(label)
	hovered := ui.NewSignal(false)
	b.Group()
	b.OnHover(func(in bool) { hovered.Set(in) })
	b.Children(func() {
		ui.DynamicOn(row.Get, func(row workbenchChatRowKey) {
			titleColor := func() s.Color {
				t := ui.Current().Theme()
				switch {
				case row.deleting:
					return t.TextMuted
				case row.hibernated:
					return jui.HibernatedInkColor(t)
				default:
					return t.Text
				}
			}
			if row.ring {
				ui.Box().Label("chat updated "+chat.meta.ID).Style(
					s.Position(s.Absolute), s.Left(0), s.Top(9), s.Bottom(9), s.Width(2.5), s.Radius(jui.RadiusXS), s.Background(s.Palette.Text))
			}

			// Indent to the project row's beginning above; an unread
			// dot takes its place inside that indent when it fits.
			ui.Box().Label("chat indent "+chat.meta.ID).Style(s.Width(func() float32 {
				w := historyChatTitleIndent - 2*jui.Space8
				if row.ring {
					w -= 6 + jui.Space8
				}
				return max(w, 0)
			}), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					if row.ring {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(s.Palette.Text)).
							Label("chat status " + chat.meta.ID)
					}
					titleWeight := 400
					if row.ring {
						titleWeight = 600
					}
					ui.Text(row.title).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(titleWeight), s.TextColor(titleColor), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					if row.host != "" {
						ui.Text(row.host).Label("chat row host "+chat.meta.ID+" "+row.host).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true), s.MaxWidth(120)).Tooltip(row.hostTip)
					}
					ui.Box().Style(s.Grow(1))
					if row.deleting {
						ui.Text("Deleting…").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
							TextMuted), s.SingleLine(true), s.NoShrink(true))
					} else if row.age != "" {
						if row.ring {
							ui.Text(row.age).Style(s.FontSize(textSize(textInterface, -1)), s.FontFeatures("tnum"), s.TextColor(s.Palette.Text), s.FontWeight(600), s.SingleLine(true), s.NoShrink(true))
						} else {
							ui.Text(row.age).Style(s.FontSize(textSize(textInterface, -1)), s.FontFeatures("tnum"), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true), s.NoShrink(true))
						}
					}
					if !row.ring && !row.deleting {
						chatStatusIndicator("chat status "+chat.meta.ID, chatStatusView{activity: row.activity, working: row.working, tool: row.toolIcon}, row.subText)
					}
				})
				if row.subLabel != "" || row.subText != "" {
					ui.Row().Label("chat subtitle "+chat.meta.ID).Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
						if row.subLabel != "" {
							ui.Text(row.subLabel).Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(600), s.TextColor(row.subColor), s.SingleLine(true), s.NoShrink(true))
						}
						if row.subLabel != "" && row.subText != "" {
							ui.Text("·").Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true), s.NoShrink(true))
						}
						if row.subText != "" {
							ui.Text(row.subText).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
						}
					})
				}
			})
		})

		ui.DynamicOn(backdrop.Get, func(key chatRowBackdropKey) {
			if key.deleting {
				return
			}
			rt := ui.Current().Theme()
			end := sidebarBackdrop(rt)
			switch {
			case key.active:
				end = sidebarActiveFill(rt)
			case hl == nil:
				end = rt.SurfaceHover
			}
			if key.fresh {
				end = end.Mix(rt.Text, .055)
			}
			fade := ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
				{Color: end.Alpha(0), At: 0},
				{Color: end.Alpha(0), At: .35},
				{Color: end, At: .7},
				{Color: end, At: 1},
			}}
			reveal := chatRowReveal(a.mobileMode)
			ui.Box().Label("chat row scrim "+chat.meta.ID).Style(
				s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(96), s.Radius(0, jui.RadiusSM, jui.RadiusSM, 0),
				ui.GradientFill(fade), reveal,
			).PassThrough(true).AccessHidden(true)
			ui.Row().Label("chat row actions "+chat.meta.ID).Style(
				s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0),
				s.Align(s.Center), s.Gap(jui.SpaceTight), reveal,
			).Children(func() {
				if ChatRoleOf(chat.meta) != ChatRoleBot {
					a.chatRowAction("chat add remote desktop "+chat.meta.ID, jui.IconMonitor, i18n.T("New desktop", "新建桌面"), hovered, func() {
						a.openAssetInlineAddForChat(chat.meta.ID, core.AssetKindRDP)
					})
					a.chatRowAction("chat add web "+chat.meta.ID, jui.IconGlobe, i18n.T("New web", "新建网页"), hovered, func() {
						a.createQuickWebAssetForChat(chat.meta.ID)
					})
					a.chatRowAction("chat archive "+chat.meta.ID, jui.IconArchive, i18n.T("Archive", "归档"), hovered, func() {
						a.archiveChatFromSidebar(chat)
						a.publishUI()
					})
				}
				a.chatRowAction("chat delete "+chat.meta.ID, jui.IconTrash, i18n.T("Delete", "删除"), hovered, func() {
					a.requestDeleteChatFrom(chat.meta.ID, confirmAnchorChatRow)
					a.publishUI()
				})
			})
		})
	})
	ui.PreviewCardBase(b, func(panel ui.Element) {
		a.chatHoverCard(panel, chat, row)
	}, ui.PreviewCardOptions{
		Placement:  ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 8},
		Delay:      chatHoverCardDelay,
		CloseDelay: chatHoverCardCloseDelay,
	})
	b.ContextMenu(func(m *ui.Menu) { a.sidebarChatMenuItems(m, chat) })
	a.hostRebindPopover(b, hostRebindChat, chat.meta.ID)
	a.confirmDeletePopover(b, confirmAnchorChatRow, deleteChatKind, chat.meta.ID, "", ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 8})
	if hl != nil {
		key := chatHighlightKey(chat.meta.ID)
		hl.register(key, b)
		ui.OnCleanup(func() { hl.unregister(key, b) })
	}
	b.OnClick(func() {
		if a.chatDeleting(chat.meta.ID) {
			return
		}
		a.compactRailOpen = false
		a.selectChat(chat.meta.ID)
		a.publishUI()
	})
}

func (a *App) chatRowAction(label string, ic *ui.SVG, tip string, hovered *ui.Signal[bool], fn func()) {
	b := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover))).Label(label).Tooltip(tip).
		Disabled(func() bool { return !hovered.Get() })
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(fn)
}

func (a *App) workbenchChatPage() {
	ui.Column().Label("chat pane").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).
		ObserveInput(a.observeActiveChatInput).Children(func() {
		if !a.chatDeskVisible() {
			a.chatHeader()
		}
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.PaddingX(func() float32 { return chatSidePaddingFor(a.chatPaneWidth()) })).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(jui.ChatContentWidth), s.Grow(1), s.MinHeight(0)).Children(func() {
				if a.chatDeskVisible() {
					a.chatRestartBanner()
				}
				a.chatColumnContent()
			})
		})
		if a.chatDeskVisible() {
			a.chatTerminalDockView()
		}
	})
}

func (a *App) workbenchVisibleChats(chats []*chatState) []*chatState {
	if a.workbenchChatFilter == "" {
		return chats
	}

	active := a.active()
	out := make([]*chatState, 0, len(chats))
	for _, chat := range chats {
		if chat == active || historyChatMatches(a.workbenchChatFilter, chat) {
			out = append(out, chat)
		}
	}
	return out
}

func sameBotBoard(x, y core.ProjectBoard) bool {
	if x.ProjectID != y.ProjectID || x.BotID != y.BotID || len(x.Groups) != len(y.Groups) {
		return false
	}
	for i := range x.Groups {
		a, b := x.Groups[i], y.Groups[i]
		if a.Key != b.Key || a.Title != b.Title || !slices.Equal(a.Rows, b.Rows) {
			return false
		}
	}
	return true
}

func (a *App) workbenchBotBoard(chat *chatState) {
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	if projectID == "" {
		return
	}
	botID := botChatScopeID(chat)
	board := selFunc(a, func() core.ProjectBoard { return a.botProjectBoard(projectID, botID) }, sameBotBoard)
	name := sel(a, func() string {
		project, _ := a.projectByID(projectID)
		return botHeaderProjectName(project, projectID)
	})
	ui.Dynamic(func() {
		a.workbenchBotBoardView(chat, name.Get(), board.Get())
	})
}

func (a *App) workbenchBotBoardView(chat *chatState, projectName string, board core.ProjectBoard) {
	c := ui.Current()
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
		ui.Row().Label("bot board head").Style(s.Width(s.Fill), s.Height(52), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0, 0.5, 0)).
			Children(func() {
				ui.Text(i18n.T("Board", "看板")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text))
				ui.Text(projectName).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				jui.IconButton(jui.IconRefresh, "refresh board", "Refresh board", false, a.refresh)
				jui.IconButton(jui.IconGear, "settings", "Settings", false, a.openSettings)
			})
		ui.Row().Label("bot board sub").Style(s.Width(s.Fill), s.Height(24), s.Padding(0, jui.Space16), s.Align(s.Center)).Children(func() {
			ui.Text(strconv.Itoa(len(rows))+" items").Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.
				TextMuted), s.SingleLine(true))
			ui.Spacer()
			if latest > 0 {
				ui.Text("Updated "+time.UnixMilli(latest).Local().Format("15:04")).
					Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
		})
		ui.ScrollView().Label("bot board scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(jui.Space4, jui.Space12, jui.Space8, jui.Space12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
				for _, group := range board.Groups {
					ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
						ui.Row().Style(s.Height(24), s.Padding(0, jui.Space4), s.Gap(jui.Space8), s.Align(s.Center)).
							Label("board group " + group.Key).Children(func() {
							ui.Text(group.Title).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.
								TextMuted), s.SingleLine(true))
							ui.Text(strconv.Itoa(len(group.Rows))).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
						})
						if len(group.Rows) == 0 {
							ui.Row().Style(s.Height(24), s.Padding(0, jui.Space8)).Label("board group empty " + group.Key).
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
							rowH := float32(38)
							if a.mobileMode {
								rowH = 44
							}
							prominentBg := s.Color{}
							if t.Dark {
								prominentBg = t.Warning.Mix(t.Background, 0.90)
							} else {
								prominentBg = s.Hex("#FEFBE9")
							}
							b := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(rowH), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space8), s.Gap(jui.Space8),
								s.When(botBoardGroupProminent(group.Key), s.Background(prominentBg)),
								s.Hover(s.Background(s.Palette.SurfaceHover))).Label("board row " + row.ChatID).
								Tooltip(botBoardRowTip(row, now)).Children(func() {
								ui.Text(row.Title).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(row.Title)
								ui.Text(state).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(botBoardStatusColor(t, group.Key)), s.SingleLine(true), s.NoShrink(true))
								if c := botBoardDotColor(t, group.Key); c != (s.Color{}) {
									ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(c)).Label("board dot " + row.ChatID)
								}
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
		ui.Row().Label("bot board foot").Style(s.Width(s.Fill), s.Height(42), s.NoShrink(true), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
			ui.Icon(iconTarget).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("Goals", "目标")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Spacer()
			ui.Icon(jui.IconChevronRight).Style(s.FontSize(9), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
		})
	})
}

func (a *App) workbenchGitTabs() {
	historyTab := sel(a, func() bool { return a.git.historyTab })
	ui.Row().Label("git ops tabs").Style(s.Height(38), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Gap(jui.SpaceTight), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(s.Palette.
				SurfaceHover), s.Gap(jui.SpaceTight)).Children(func() {
				tab := func(label, text string, count int, selected bool, fn func()) {
					b := ui.ButtonBase().Label(label).Style(s.Grow(1), s.Height(24), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, jui.Space8),
						s.When(selected, s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text)),
						s.When(!selected, s.TextColor(s.Palette.TextMuted)),
						s.When(!selected, s.Hover(s.Background(s.Palette.SurfaceHover))))
					b.Children(func() {
						ui.Text(text).Style(s.FontSize(textSize(textInterface, -1.5)), s.SingleLine(true))
						if count > 0 {
							ui.Text(" "+strconv.Itoa(count)).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true))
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

type workbenchFilesPathKey struct {
	revision string
	dirty    bool
	saving   bool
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
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
				ui.Icon(iconFile).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Label("files editor empty")
				ui.Text(i18n.T("Select file", "选择文件")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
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

type gitLogListItem struct {
	commit model.Commit
	day    string
}

func gitLogListItems(commits []model.Commit, now time.Time) []gitLogListItem {
	items := make([]gitLogListItem, 0, len(commits))
	for i, commit := range commits {
		day := ""
		if d := commitDayLabel(commit.Time, now); d != "" &&
			(i == 0 || d != commitDayLabel(commits[i-1].Time, now)) {
			day = d
		}
		items = append(items, gitLogListItem{commit: commit, day: day})
	}
	return items
}

func (a *App) gitLogCommitRowLive(commit model.Commit, selected *ui.Memo[bool], compact bool, now time.Time) ui.Element {
	return a.gitLogCommitRowDynamic(commit, func() bool { return selected.Get() }, compact, now)
}

func (a *App) gitLogCommitRowDynamic(commit model.Commit, selected func() bool, compact bool, now time.Time) ui.Element {
	selectedBg := s.Palette.SurfacePressed
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(44), s.Radius(jui.RadiusSM), s.Padding(jui.Space8, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		s.When(func() bool { return selected() }, s.Background(selectedBg)),
		s.When(func() bool { return !selected() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).Label("commit " + commit.Hash)
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
			ui.Text(commit.Subject).Key("git commit subject "+commit.Hash).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.
				Text), s.SingleLine(true), s.MinWidth(0))
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				ui.Text(commit.Short).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true), s.NoShrink(true))
				if author := strings.TrimSpace(gitAuthor(commit)); author != "" {
					ui.Text(author).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
				}
				ui.Text(relativeTime(commit.Time, now)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true), s.NoShrink(true))
				if refs := strings.TrimSpace(commit.Refs); refs != "" {
					ui.Box().Style(s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.Background(s.Palette.SurfaceHover), s.MaxWidth(110), s.MinWidth(0)).Children(func() {
						ui.Text(refs).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.Accent), s.SingleLine(true), s.MinWidth(0))
					})
				}
			})
		})
	})
	a.gitCommitHoverCard(row, gitLogHoverCard(commit, now))
	return row
}

func (a *App) workbenchGitHistory() {
	filterOpen := sel(a, func() bool { return a.git.historyFilterOpen || a.git.historyFilter != "" })
	filterSig := a.bindString(&a.git.historyFilter)
	ui.Show(filterOpen, func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center), s.Radius(jui.RadiusXS), s.Background(s.Palette.
				SurfaceHover)).Children(func() {
				ui.Icon(jui.IconSearch).Style(s.FontSize(11), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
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
	visible := selFunc(a, func() []gitLogListItem {
		commits := filterGitCommits(slices.Clone(a.git.data.Log.Commits), a.git.historyFilter)
		return gitLogListItems(commits, time.Now())
	}, slices.Equal)
	hasAll := sel(a, func() bool { return len(a.git.data.Log.Commits) > 0 })
	hasVisible := sel(a, func() bool {
		return len(filterGitCommits(slices.Clone(a.git.data.Log.Commits), a.git.historyFilter)) > 0
	})
	logErr := sel(a, func() string { return a.git.logErr })
	truncated := sel(a, func() bool { return a.git.data.Log.Truncated })
	limit := sel(a, func() int { return a.currentLogLimit() })
	loading := sel(a, func() bool { return a.git.logLoading })
	ui.Show(hasAll, func() {
		ui.ScrollView().Label("workbench git log").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(jui.Space8, jui.Space8)).Children(func() {
			ui.Show(hasVisible, func() {
				ui.Column().Style(s.Width(s.Fill)).Children(func() {
					ui.For(visible, func(it gitLogListItem) string { return it.commit.Hash }, func(it gitLogListItem) {
						if it.day != "" {
							gitDayCaption(it.day)
						}
						commit := it.commit
						selected := sel(a, func() bool { return commit.Hash == a.git.selectedCommit.Hash })
						row := a.gitLogCommitRowLive(commit, selected, false, time.Now())
						row.OnClick(func() {
							a.selectGitCommit(commit)
							a.publishUI()
						})
					})
					ui.Dynamic(func() {
						if err := logErr.Get(); err != "" {
							ui.Text(err).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Danger), s.Padding(jui.Space8, jui.Space8))
						}
						if truncated.Get() && limit.Get() < gitLogMax {
							busy := loading.Get()
							more := ui.ButtonBase().Label("load more git log").Style(s.Width(s.Fill), s.Height(30), s.Radius(jui.RadiusSM), s.Margin(4, 0, 0, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8),
								s.When(!busy, s.Hover(s.Background(s.Palette.SurfaceHover)))).
								Disabled(busy)
							more.Children(func() {
								if busy {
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
			}, func() {
				ui.Text(i18n.T("No matches", "无匹配")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
					TextMuted), s.Padding(jui.Space12, jui.Space12))
			})
		})
	}, func() {
		ui.Text(i18n.T("No history", "无历史")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space12, jui.Space12))
	})
}

func (a *App) workbenchFilesPathBar() {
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
	ui.Row().Label("files document head").Style(s.Height(44), s.Width(s.Fill), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			ui.Text(filepath.Base(dir)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Tooltip(dir)
			ui.Text("/").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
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

type workbenchGitPaneKey struct {
	history      bool
	allChanges   bool
	selectedPath string
	entries      int
	firstPath    string
	commit       string
}

func (a *App) workbenchGitPage() {
	a.git.open = true
	a.workbenchGitShortcuts()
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
			Border), s.Background(func() s.Color { return jui.InspectorSurface(ui.Current().Theme()) }), s.BorderWidth(0, 0.5, 0, 0)).Children(func() {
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
			ui.ScrollView().Label("git main scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(jui.Space12, jui.Space16)).Children(func() {
				ui.DynamicOn(pane.Get, func(pane workbenchGitPaneKey) {
					if pane.history {
						commits := a.git.data.Log.Commits
						if len(commits) == 0 {
							ui.Text(i18n.T("No history", "无历史")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
							return
						}
						commit := a.git.selectedCommit
						if commit.Hash == "" {
							commit = commits[0]
						}
						ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
							ui.Text(commit.Subject).Key("git header "+commit.Hash).Style(s.FontSize(textSize(textInterface, 3)), s.FontWeight(600), s.TextColor(s.Palette.
								Text), s.Width(s.Fill)).Tooltip(commit.Subject)
							ui.Row().Style(s.Gap(jui.Space12), s.Align(s.Baseline)).Children(func() {
								copyHash := ui.ButtonBase().Label("copy commit hash").Tooltip("复制完整 Hash: "+commit.Hash).
									Style(s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
								copyHash.Children(func() {
									ui.Text(commit.Short).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true))
									ui.Icon(iconClipboard).Style(s.FontSize(10), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
								})
								copyHash.OnClick(func() {
									c().WriteClipboard(commit.Hash)
									a.notify("已复制 "+commit.Short, false)
								})
								ui.Text(gitAuthor(commit)).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
									TextMuted), s.SingleLine(true))
								if commit.Time > 0 {
									ui.Text(time.Unix(commit.Time, 0).Format("2006-01-02 15:04")).
										Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(textSize(textCode, -1)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true))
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

								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(jui.Space8), s.Align(s.Baseline), s.Padding(jui.Space8, 0)).Children(func() {
									ui.Text(fmt.Sprintf("%d 个文件", len(files))).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.NoShrink(true))
									if counts[0] > 0 {
										ui.Text(fmt.Sprintf("+%d", counts[0])).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Success), s.NoShrink(true))
									}
									if counts[1] > 0 {
										ui.Text(fmt.Sprintf("-%d", counts[1])).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Danger), s.NoShrink(true))
									}
									for _, p := range files {
										base := filepath.Base(p)
										ui.Box().Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Background(s.Palette.SurfaceHover)).Tooltip(p).Children(func() {
											ui.Text(base).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
										})
									}
								})
							})
							a.gitPatchSections("")
							if !a.git.diffLoading && a.git.diffErr == "" && len(a.git.sections) == 0 && a.git.selectedCommit.Hash != "" {
								ui.Text("该提交没有文件变更").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space8, 0))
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
						ui.Text(i18n.T("No changes", "无改动")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
					default:
						a.gitChangeInlinePatch(entries[0].Path, entries[0].Path)
					}
				})
			})
		})
	})
}

func (a *App) workbenchGitHeader() {
	currentBranch := sel(a, a.gitBranchName)
	branches := selFunc(a, func() []model.Branch { return a.git.data.Branches }, slices.Equal)
	trees := selFunc(a, func() []model.Worktree { return a.git.data.Worktrees }, slices.Equal)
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
	ui.Row().Label("git panel header").Style(s.Height(44), s.Width(s.Fill), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			iconButton(iconArrowLeft, "close git page", i18n.T("Back", "返回"), false, func() {
				a.setWorkbenchPage(pageChat)
				a.publishUI()
			})
			ui.Dynamic(func() {
				if len(branches.Get()) > 0 {
					a.gitBranchSelector(currentBranch.Get())
					return
				}
				ui.Icon(jui.IconBranch).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(branchName).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.
					Text), s.SingleLine(true)).Tooltip(i18n.T("Branch", "分支"))
			})
			ui.Dynamic(func() {
				if len(trees.Get()) > 1 {
					a.gitWorktreeSelector()
				}
			})
			ui.Show(hasAheadBehind, func() {
				ui.Text(aheadBehind).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
			})
			ui.Spacer()
			a.workbenchGitViewControls()
			a.gitSyncControl()
			jui.IconButton(jui.IconRefresh, "refresh git", "刷新 (⌘R)", false, a.refreshGitPanel)
			more := ui.ButtonBase().Style(s.Width(26), s.Height(26), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
				s.When(moreOpen, s.Background(s.Palette.SurfaceHover)),
				s.Hover(s.Background(s.Palette.SurfaceHover))).Label("git more").
				Tooltip(i18n.T("More", "更多"))
			more.Children(func() { ui.Icon(jui.IconMore).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)) })
			more.OnClick(func() {
				a.git.moreOpen = !a.git.moreOpen
				a.publishUI()
			})
			ui.Popover(more, a.bindBool(&a.git.moreOpen), func(panel ui.Element) { panel.Style(jui.PopoverMotion()); a.gitMorePanel() })
		})
}
