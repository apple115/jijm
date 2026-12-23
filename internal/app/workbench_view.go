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
	"jijm/internal/hostcore"
	"jijm/internal/i18n"
	"jijm/internal/model"
	jui "jijm/internal/ui"
)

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
	a.registerWorkbenchShortcuts()
	t := c.Theme()
	ui.Column().Label("workbench base").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex(workbenchCanvas))).Children(func() {
		a.chatDesk(t)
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
		s.Height(30), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
		s.Background(bg), s.Hover(s.Background(hoverBg)),
		s.When(!primary, s.Of(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))),
	).Label(label)
	b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(12), s.TextColor(fg), s.NoShrink(true))
		}
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(fg), s.SingleLine(true))
		if shortcut != "" {
			scColor := jui.InkTertiaryColor(t)
			if primary {
				scColor = fg.Alpha(0.72)
			}
			ui.Text(shortcut).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(scColor), s.SingleLine(true))
		}
	})
	b.OnClick(onClick)
}

func (a *App) workbenchBandProjectSwitcher() {
	c := ui.Current()
	t := c.Theme()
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
			ui.Text(name.Get()).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(120))
			if activity.Get() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.Background(jui.UnreadDotColor(t)), s.NoShrink(true)).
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

func (a *App) workbenchBotRow(entry sidebarBotEntry, layout s.Attr, hl *slidingListHighlight) {
	t := ui.Current().Theme()
	projectID, bot, chat, name := entry.project.ID, entry.bot, entry.chat, entry.name
	active := sel(a, func() bool { return chat != nil && chat.meta.ID == a.activeChatID })
	type indicator struct {
		status string
		color  s.Color
		ring   bool
	}
	activity := sel(a, func() indicator {
		project, _ := a.projectByID(projectID)
		status, ink := a.sidebarBotCardState(t, project, chat)
		switch status {
		case "空闲":
			if chat != nil && a.chatUnread(chat.meta.ID) {
				return indicator{i18n.T("New reply", "新回复"), jui.InkTertiaryColor(t), true}
			}
		case "运行中":
			ink = t.Success
		}
		return indicator{status, ink, false}
	})
	instr := botCapRunes(strings.Join(strings.Fields(bot.Instructions), " "), 36)
	rowStyle := s.Of(layout, s.Height(sidebarRowHeight), s.NoShrink(true), s.Radius(sidebarRowRadius), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center), s.Justify(s.Start))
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
					tip += "\n" + i18n.T("No assigned projects", "未分配项目")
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
			ui.Show(func() bool { return activity.Get().status != "空闲" }, func() {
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
		m.Item(i18n.T("Manage projects…", "管理项目…")).Icon(jui.IconFolderMenu).Disabled(a.projectSaving).OnClick(func() {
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
		m.Item(i18n.T("Rename Bot…", "重命名 Bot…")).Icon(jui.IconPencilMenu).Disabled(a.projectSaving).OnClick(func() {
			a.openBotRename(projectID, bot.Key(), name)
			a.publishUI()
		})
		m.Separator()
		canDelete := entry.project.BotHome || bot.Key() != normalizeChatRef(projectID)
		delBot := m.Item(i18n.T("Delete Bot", "删除 Bot")).Icon(jui.IconTrashMenu).Danger().Disabled(a.projectSaving || !canDelete)
		if !canDelete {
			delBot.Tooltip(i18n.T("The project default Bot cannot be deleted", "项目默认 Bot 不可删除"))
		}
		delBot.OnClick(func() {
			a.requestDeleteBot(projectID, bot.Key())
			a.publishUI()
		})
	})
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

func sidebarTrailing(t *ui.Theme, visible func() bool, count int, width float32, actions func()) {
	hidden := func() bool { return !visible() }
	slot := ui.Box().Style(
		s.Position(s.Absolute), s.Right(6), s.Top((sidebarRowHeight-20)/2),
		s.Width(width), s.Height(20), s.Align(s.Center), s.Justify(s.Center),
	)
	slot.Children(func() {
		if count > 0 {
			ui.Text(strconv.Itoa(count)).Style(
				s.Font("monospace"), s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true),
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
			s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.SpaceTight),
			s.Opacity(1),
			s.When(hidden, s.Opacity(0)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}),
		).Children(actions)
	})
}

// sidebarAction is one 20 DIP control revealed by its row's hover.
func sidebarAction(label string, ic *ui.SVG, tip string, fn func()) {
	b := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.RGBA(27, 27, 24, 0.08)))).Label(label).Tooltip(tip)
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(fn)
}

type workbenchChatRowKey struct {
	deleting bool
	// hibernated marks the resting row of a chat whose engine the host
	// reclaimed: only a row with nothing else to say ever shows it.
	hibernated bool
	// dot is the trailing mark's colour; the zero Color (not set) draws no
	// mark at all, which is how an idle or sleeping chat stays quiet. ring
	// draws a hollow mark for an unread update instead of a solid dot.
	dot     s.Color
	ring    bool
	title   string
	botTag  string
	age     string
	preview string
	// workspace and status carry the hover detail card's extra context;
	// status is empty for idle or finished chats.
	workspace   string
	status      string
	statusColor s.Color
	// subLabel/subText are the row's second line: a status word and what
	// the chat is doing or last said. Both empty on a quiet row.
	subLabel string
	subColor s.Color
	subText  string
}

// chatRowBackdropKey is what a chat row's hover scrim must fade to: the
// colour actually behind the row (selected pill, unread wash, or dock).
type chatRowBackdropKey struct {
	active   bool
	fresh    bool
	deleting bool
}

func (a *App) workbenchChatRow(chat *chatState, tr s.Attr, hl *slidingListHighlight, index int) {
	c := ui.Current()
	t := c.Theme()
	deleting := sel(a, func() bool { return a.chatDeleting(chat.meta.ID) })
	active := sel(a, func() bool { return !a.chatDeleting(chat.meta.ID) && a.active() == chat })
	fresh := sel(a, func() bool { return !a.chatDeleting(chat.meta.ID) && a.chatUnread(chat.meta.ID) })
	backdrop := sel(a, func() chatRowBackdropKey {
		return chatRowBackdropKey{active: active.Get(), fresh: fresh.Get() && !active.Get(), deleting: deleting.Get()}
	})
	label := sel(a, func() string {
		if a.chatDeleting(chat.meta.ID) {
			return "chat deleting " + chat.meta.ID
		}
		return "chat row " + chat.meta.ID
	})
	row := sel(a, func() workbenchChatRowKey {
		now := time.Now()
		key := workbenchChatRowKey{
			deleting: a.chatDeleting(chat.meta.ID),
		}
		activity, run := a.chatActivityFor(chat)
		attention := false
		switch activity {
		case chatRowWorking:
			key.dot = s.Palette.Success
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
			case a.chatUnread(chat.meta.ID):
				key.dot = t.Text
				key.ring = true
			default:
				key.hibernated = a.remoteChatHibernated(chat)
			}
		}
		key.title = sidebarChatTitle(chat.meta.Title)
		key.botTag = a.sidebarChatBotLabel(chat)
		key.age = sidebarChatAge(chat, now)
		key.preview = workbenchChatPreview(chat)
		key.workspace = a.chatHoverWorkspaceLabel(chat)
		if !key.deleting {
			key.status, key.statusColor = chatHoverCardStatus(activity, run, key.hibernated)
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
				return 52
			}
			return 34
		}),
		s.Radius(jui.RadiusSM), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		jui.ListRowMotion(index),
		ui.LiveOpacity(func() float32 {
			if deleting.Get() {
				return 0.55
			}
			return 1
		}))
	// A row with a new reply since last read gets one quiet warm wash and an
	// ink rule beside its title; the selected row keeps its white pill instead.
	rowStyle = s.Of(rowStyle, s.When(func() bool { return fresh.Get() && !active.Get() && !deleting.Get() }, s.Background(t.Text.Alpha(.055))))
	// In a sliding-highlight list the one moving pill is the only row
	// highlight: a per-row hover fill would ghost straight over it.
	if hl == nil {
		rowStyle = s.Of(rowStyle, s.When(func() bool { return active.Get() }, sidebarActiveRow(t)),
			s.When(func() bool { return !active.Get() && !deleting.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover))))
	}
	b := ui.ButtonBase().Key("wb-chat:" + chat.meta.ID).Style(rowStyle).Label(label)
	hovered := ui.NewSignal(false)
	b.Group()
	b.OnHover(func(in bool) { hovered.Set(in) })
	b.Children(func() {
		ui.DynamicOn(row.Get, func(row workbenchChatRowKey) {
			titleColor := s.Palette.Text
			switch {
			case row.deleting:
				titleColor = s.Palette.TextMuted
			case row.hibernated:
				titleColor = jui.HibernatedInkColor(t)
			}
			if row.ring {
				ui.Box().Label("chat updated "+chat.meta.ID).Style(
					s.Position(s.Absolute), s.Left(0), s.Top(9), s.Bottom(9), s.Width(2.5), s.Radius(jui.RadiusXS), s.Background(t.Text))
			}
			// Title first, then — only while running, waiting, or fresh
			// within the hour — one quiet line saying what the chat is
			// doing. Unread leads with a solid ink dot and a heavier
			// title so it is found before reading.
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					if row.ring {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(t.Text)).
							Label("chat status " + chat.meta.ID)
					}
					titleWeight := 400
					if row.ring {
						titleWeight = 600
					}
					ui.Text(row.title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(titleWeight), s.TextColor(titleColor), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					if row.botTag != "" && !row.deleting {
						a.workbenchChatBotTag(chat, row.botTag)
					}
					ui.Box().Style(s.Grow(1))
					if row.deleting {
						ui.Text("Deleting…").Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.
							TextMuted), s.SingleLine(true), s.NoShrink(true))
					} else if row.age != "" {
						if row.ring {
							ui.Text(row.age).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.Text), s.FontWeight(600), s.SingleLine(true), s.NoShrink(true))
						} else {
							ui.Text(row.age).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
						}
					}
					if row.dot != (s.Color{}) && !row.ring {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true),
							s.Background(row.dot)).
							Label("chat status " + chat.meta.ID)
					}
				})
				if row.subLabel != "" || row.subText != "" {
					ui.Row().Label("chat subtitle "+chat.meta.ID).Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
						if row.subLabel != "" {
							ui.Text(row.subLabel).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(row.subColor), s.SingleLine(true), s.NoShrink(true))
						}
						if row.subLabel != "" && row.subText != "" {
							ui.Text("·").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
						}
						if row.subText != "" {
							ui.Text(row.subText).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Tooltip(row.subText)
						}
					})
				}
			})
		})
		// Hover actions ride a scrim over the row's tail: transparent at
		// its left edge, the colour behind the row at its right, so the
		// title stays readable and only its end under the icons fades.
		ui.DynamicOn(backdrop.Get, func(key chatRowBackdropKey) {
			if key.deleting {
				return
			}
			end := sidebarBackdrop(t)
			switch {
			case key.active:
				end = sidebarActiveFill(t)
			case hl == nil:
				end = s.Palette.SurfaceHover
			}
			if key.fresh {
				end = end.Mix(t.Text, .055)
			}
			fade := ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
				{Color: end.Alpha(0), At: 0},
				{Color: end.Alpha(0), At: .35},
				{Color: end, At: .7},
				{Color: end, At: 1},
			}}
			reveal := s.Of(s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
			ui.Box().Label("chat row scrim "+chat.meta.ID).Style(
				s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(96), s.Radius(0, jui.RadiusSM, jui.RadiusSM, 0),
				ui.GradientFill(fade), reveal,
			).PassThrough(true).AccessHidden(true)
			ui.Row().Label("chat row actions "+chat.meta.ID).Style(
				s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0),
				s.Align(s.Center), s.Gap(jui.SpaceTight), reveal,
			).Children(func() {
				if ChatRoleOf(chat.meta) != ChatRoleBot {
					a.chatRowAction(t, "chat archive "+chat.meta.ID, jui.IconArchive, i18n.T("Archive", "归档"), hovered, func() {
						a.archiveChatFromSidebar(chat)
						a.publishUI()
					})
				}
				a.chatRowAction(t, "chat delete "+chat.meta.ID, jui.IconTrash, i18n.T("Delete", "删除"), hovered, func() {
					a.requestDeleteChat(chat.meta.ID)
					a.publishUI()
				})
			})
		})
	})
	ui.PreviewCardBase(b, func(panel ui.Element) {
		a.chatHoverCard(panel, row)
	}, ui.PreviewCardOptions{
		Placement:  ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 8},
		Delay:      chatHoverCardDelay,
		CloseDelay: chatHoverCardCloseDelay,
	})
	b.ContextMenu(func(m *ui.Menu) { a.sidebarChatMenuItems(m, chat) })
	a.hostRebindPopover(b, hostRebindChat, chat.meta.ID)
	if hl != nil {
		key := chatHighlightKey(chat.meta.ID)
		hl.register(key, b)
		ui.OnCleanup(func() { hl.unregister(key, b) })
	}
	b.OnClick(func() {
		if a.chatDeleting(chat.meta.ID) {
			return
		}
		a.selectChat(chat.meta.ID)
		a.publishUI()
	})
}

// chatRowAction is one icon button of a chat row's hover actions. It
// stays disabled until the row is hovered, so an invisible button can
// never take the click that should open the chat.
func (a *App) chatRowAction(t *ui.Theme, label string, ic *ui.SVG, tip string, hovered *ui.Signal[bool], fn func()) {
	b := ui.ButtonBase().Style(s.Width(20), s.Height(20), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(t.Text.Alpha(.09)))).Label(label).Tooltip(tip).
		Disabled(func() bool { return !hovered.Get() })
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(fn)
}

// workbenchChatPreview is the newest message shown by the hover card and
// matched by history search. A chat with no text yet keeps the card's
// preview area with a placeholder instead of collapsing it.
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
	if homeID, resolvedBotID, _, ok := a.botHomeForChat(chat); ok {
		projectID, botID = homeID, resolvedBotID
	}
	src, custom := a.botAvatarSource(t, projectID, botID)
	ui.Row().Style(s.Gap(jui.Space4), s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.Background(s.Palette.SurfaceHover), s.NoShrink(true), s.Align(s.Center)).Label("chat bot tag " + name).Children(func() {
		face := ui.Row().Style(s.Width(12), s.Height(12), s.NoShrink(true))
		face.Children(func() {
			switch {
			case src == nil:
				ui.Icon(jui.IconBot).Style(s.FontSize(8), s.TextColor(s.Palette.TextMuted))
			case custom:
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Cover).Style(s.Width(11), s.Height(11), s.Radius(jui.RadiusXS))
			default:
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(10), s.Height(10), s.Radius(jui.RadiusXS))
			}
		})
		ui.Text(botCapRunes(name, 8)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.
			TextMuted), s.SingleLine(true))
	})
}

func (a *App) workbenchChatPage() {
	ui.Column().Label("chat pane").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).
		ObserveInput(a.observeActiveChatInput).Children(func() {
		if !a.chatDeskVisible() {
			a.chatHeader()
		}
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Padding(0, chatSidePadding)).Children(func() {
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

// workbenchVisibleChats applies the chat list header's own text filter
// without touching the rail's project filter.
func (a *App) workbenchVisibleChats(chats []*chatState) []*chatState {
	if a.workbenchChatFilter == "" {
		return chats
	}
	// The chat being read is never the row a filter hides: seeing it vanish
	// reads as the filter being broken.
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
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12)).Children(func() {
				for _, group := range board.Groups {
					ui.Column().Style(s.Width(s.Fill)).Children(func() {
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
							prominentBg := s.Color{}
							if t.Dark {
								prominentBg = t.Warning.Mix(t.Background, 0.90)
							} else {
								prominentBg = s.Hex("#FEFBE9")
							}
							b := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(38), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space8), s.Gap(jui.Space8),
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

type workbenchBotPageKey struct {
	chatID string
	memory bool
}

func (a *App) workbenchGitTabs() {
	c := ui.Current()
	t := c.Theme()
	historyTab := sel(a, func() bool { return a.git.historyTab })
	ui.Row().Label("git ops tabs").Style(s.Height(38), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Gap(jui.SpaceTight), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(s.Palette.
				SurfaceHover), s.Gap(jui.SpaceTight)).Children(func() {
				tab := func(label, text string, count int, selected bool, fn func()) {
					b := ui.ButtonBase().Label(label).Style(s.Grow(1), s.Height(24), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, jui.Space8),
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
	ui.ScrollView().Label("files tree scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(jui.Space4, jui.Space8)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
			for _, entry := range rows {
				entry := entry
				path := filepath.Join(dir, entry.Name)
				active := !entry.Dir && path == a.files.req.file
				b := ui.ButtonBase().Label("files tree row "+entry.Name).Style(s.Width(s.Fill), s.Height(26), s.Radius(jui.RadiusXS), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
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

// gitLogCommitRow is one history row: subject above hash, author, age and
// refs. The whole row is clickable, so no leading disclosure arrow is shown.
func (a *App) gitLogCommitRow(commit model.Commit, selected, compact bool, now time.Time) ui.Element {
	return a.gitLogCommitRowDynamic(commit, func() bool { return selected }, compact, now)
}

func (a *App) gitLogCommitRowLive(commit model.Commit, selected *ui.Memo[bool], compact bool, now time.Time) ui.Element {
	return a.gitLogCommitRowDynamic(commit, func() bool { return selected.Get() }, compact, now)
}

func (a *App) gitLogCommitRowDynamic(commit model.Commit, selected func() bool, compact bool, now time.Time) ui.Element {
	c := ui.Current()
	t := c.Theme()
	selectedBg := jui.SidebarSelectedFill(t)
	if compact {
		selectedBg = s.Palette.SurfacePressed
	}
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(44), s.Radius(jui.RadiusSM), s.Padding(jui.Space8, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		s.When(func() bool { return selected() }, s.Background(selectedBg)),
		s.When(func() bool { return !selected() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).Label("commit " + commit.Hash).
		Tooltip(commit.Hash + "\n" + commitTimeTip(commit))
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
			ui.Text(commit.Subject).Key("git commit subject "+commit.Hash).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.
				Text), s.SingleLine(true), s.MinWidth(0)).Tooltip(commit.Subject)
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				ui.Text(commit.Short).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
				if author := strings.TrimSpace(gitAuthor(commit)); author != "" {
					ui.Text(author).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
				}
				ui.Text(relativeTime(commit.Time, now)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
				if refs := strings.TrimSpace(commit.Refs); refs != "" {
					ui.Box().Style(s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.Background(s.Palette.SurfaceHover), s.MaxWidth(110), s.MinWidth(0)).Tooltip(refs).Children(func() {
						ui.Text(refs).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.Accent), s.SingleLine(true), s.MinWidth(0))
					})
				}
			})
		})
	})
	return row
}

func (a *App) workbenchGitHistory() {
	c := ui.Current()
	t := c.Theme()
	filterOpen := sel(a, func() bool { return a.git.historyFilterOpen || a.git.historyFilter != "" })
	filterSig := a.bindString(&a.git.historyFilter)
	ui.Show(filterOpen, func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center), s.Radius(jui.RadiusXS), s.Background(s.Palette.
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
				ui.Text(i18n.T("No matching commits", "没有匹配的提交")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
					TextMuted), s.Padding(jui.Space12, jui.Space12))
			})
		})
	}, func() {
		ui.Text(i18n.T("No history", "没有历史")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space12, jui.Space12))
	})
}

func (a *App) workbenchRailRow(label string, ic *ui.SVG, text string, count int, active bool, fn func()) {
	c := ui.Current()
	t := c.Theme()
	ink := sidebarRowInk(t, active)
	b := ui.ButtonBase().Label(label).Style(s.Width(s.Fill), s.Height(sidebarRowHeight), s.Radius(sidebarRowRadius), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		s.When(active, sidebarActiveRow(t)),
		s.When(!active, s.Hover(s.Background(sidebarHoverFill(t)))),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true}))
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(16), s.TextColor(ink), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		if count > 0 {
			ui.Text(strconv.Itoa(count)).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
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

func (a *App) workbenchFilesTreeHeader() {
	target := a.files.req.target
	root := filepath.Base(target.Root)
	if root == "." || root == "/" {
		root = target.Root
	}
	ui.Row().Label("files tree header").Style(s.Height(44), s.Width(s.Fill), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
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
	ui.Row().Style(s.Width(s.Fill), s.Height(38), s.NoShrink(true), s.Padding(jui.Space8, jui.Space12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
			s.Hover(s.Background(s.Palette.SurfacePressed))).Children(func() {
			ui.Icon(iconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("Go to file…", "跳转到文件…")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1))
		})
	})
}

// sidebarAction is one 20 DIP control revealed by its row's hover.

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
	ui.Row().Label("files document head").Style(s.Height(44), s.Width(s.Fill), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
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
			ui.ScrollView().Label("git main scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(jui.Space12, jui.Space16)).Children(func() {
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
						ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
							ui.Text(commit.Subject).Key("git header "+commit.Hash).Style(s.FontSize(textSize(textInterface, 3)), s.FontWeight(600), s.TextColor(s.Palette.
								Text), s.Width(s.Fill)).Tooltip(commit.Subject)
							ui.Row().Style(s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
								copyHash := ui.ButtonBase().Label("copy commit hash").Tooltip("复制完整 Hash: "+commit.Hash).
									Style(s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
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
								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(jui.Space8), s.Align(s.Center), s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM), s.Background(jui.InspectorSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).Children(func() {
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
						ui.Text(i18n.T("No changes", "没有变更")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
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
			iconButton(iconArrowLeft, "close git page", i18n.T("Back to the conversation", "返回对话"), false, func() {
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
					Text), s.SingleLine(true)).Tooltip(i18n.T("Current branch", "当前分支"))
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
				Tooltip(i18n.T("More Git actions", "更多 Git 操作"))
			more.Children(func() { ui.Icon(jui.IconMore).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)) })
			more.OnClick(func() {
				a.git.moreOpen = !a.git.moreOpen
				a.publishUI()
			})
			ui.Popover(more, a.bindBool(&a.git.moreOpen), func(panel ui.Element) { panel.Style(jui.PopoverIn); a.gitMorePanel() })
		})
}
