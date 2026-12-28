package app

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) View() {
	c := ui.Current()
	a.uiCtx = c
	a.applyTheme()
	c.SetTooltipStyle(jui.TooltipMotion())

	c.SetMenuPresentation(ui.PopoverMenus)

	ui.Shortcut(ui.Cmd, ui.KeyV, a.pasteClipboardImageKey)

	ui.Shortcut(ui.Cmd, ui.KeyF, a.openChatSearch)

	ui.Shortcut(ui.Cmd, ui.KeyK, a.openSidebarSearch)

	ui.Shortcut(ui.Cmd, ui.KeyComma, a.openSettings)
	ui.Shortcut(ui.Cmd, ui.KeyN, a.newChatOrDeny)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyP, a.openCommandPalette)
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
		a.toggleSidebar()
		a.publishUI()
	})

	ui.Shortcut(ui.Cmd, ui.KeyJ, a.toggleChatTerminalDock)
	ui.Shortcut(ui.Cmd, ui.KeyT, a.newChatTerminal)

	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyN, a.newChat)

	a.pendingPromptShortcuts()

	ui.Shortcut(0, ui.KeyEscape, func() {
		switch {
		case a.commandPalette.open:
			a.closeCommandPalette()
		case a.settingsOpen:
			a.closeSettingsFromEscape()
		case a.archive.open:
			a.closeArchive()
		}
	})
	a.startHousekeeping()
	ui.Column().Label("window").Style(s.Width(s.Fill), s.Height(s.Fill), s.BorderWidth(0.5), s.BorderColor(c.Theme().Border.Mix(c.Theme().TextMuted, 0.25)), s.Overflow(s.Clip)).Children(func() {
		a.installMotionToasts(c)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), jui.RecedeMotion(a.overlayRecede)).Children(func() {
			a.workbenchView()
		})
		a.chatTurnMarkPreview()
		a.templatesView()
		a.botGoalsView()
		a.pathPickerView()
		a.settingsView()
		a.mobilePairingView()
		a.renameView()
		a.newBotDialogView()
		a.botProjectsDialogView()
		a.confirmDeleteView()
		a.newWorkerView()
		a.diagramView()
		a.imagePreviewView()
		a.commandPaletteView()
		a.motionTunerView()
	})
}

func (a *App) wakeHousekeeping() {
	if a.mobileMode || a.stopping || a.inDesktopHousekeep {
		return
	}
	a.desktopHousekeepPublish = true
	a.wakeHousekeepingDeferred()
}

func (a *App) wakeHousekeepingDeferred() {
	if a.mobileMode || a.stopping || a.inDesktopHousekeep {
		return
	}
	a.desktopHousekeepDirty = true
	if a.desktopHousekeepLoop != nil {
		a.desktopHousekeepLoop.Start()
	}
	if !a.desktopTickFast && a.desktopTickResched != nil && a.desktopNeedsTick() {
		a.desktopTickResched()
	}
}

func (a *App) hasWorkingChat() bool {
	for _, c := range a.chats {
		if c != nil && (c.sending || a.remoteChatWorking(c)) {
			return true
		}
	}
	return false
}

func (a *App) desktopNeedsTick() bool {
	return len(a.deleting) > 0 || len(a.notices) > 0 || a.hasWorkingRun.Load() || a.chatRefPending != nil || a.chatRefScroll != nil || a.hasWorkingChat()
}

func (a *App) runHousekeepingPass(needPublish bool) {
	a.applyThemeIfChanged()
	a.syncBindings()
	a.syncFolds()
	a.publishChatRows()
	if needPublish {
		a.viewSerial++
		a.publishUI()
	}
	a.applyPendingChatRef()
	a.applyPendingChatRefScroll()
	a.noteRenderedChat()
	a.tickDeletingChats(time.Now())
	a.drainNotices()
}

func (a *App) desktopHousekeepingPass() {
	needPublish := a.win == nil || a.desktopHousekeepPublish
	a.desktopHousekeepDirty = false
	a.desktopHousekeepPublish = false
	a.inDesktopHousekeep = true
	defer func() { a.inDesktopHousekeep = false }()
	a.runHousekeepingPass(needPublish)
}

func (a *App) startHousekeeping() {
	if a.mobileMode {
		return
	}
	c := ui.Current()
	a.desktopHousekeepLoop = ui.OnFrame(func(ui.Frame) bool {
		a.desktopHousekeepingPass()
		if a.win == nil {
			return true
		}
		return a.desktopHousekeepDirty
	})
	ui.AfterFrame(func() {
		a.syncBindings()
		a.syncFolds()
		if len(a.notices) > 0 {
			a.drainNotices()
		}
		if a.chatRefPending != nil || a.chatRefScroll != nil {
			a.wakeHousekeeping()
		}
	})
	if a.win == nil {
		return
	}
	var cancelTimer func()
	var schedule func()
	schedule = func() {
		if a.stopping {
			return
		}
		if cancelTimer != nil {
			cancelTimer()
			cancelTimer = nil
		}
		fast := a.desktopNeedsTick()
		a.desktopTickFast = fast
		interval := 15 * time.Second
		if fast {
			interval = 250 * time.Millisecond
		}
		cancelTimer = c.After(interval, func() {
			if a.stopping {
				return
			}
			a.wakeHousekeeping()
			schedule()
		})
	}
	a.desktopTickResched = schedule
	schedule()
	ui.OnCleanup(func() {
		a.desktopTickResched = nil
		a.desktopTickFast = false
		if cancelTimer != nil {
			cancelTimer()
		}
	})
}

func (a *App) toggleSidebar() {
	if a.sidebarCollapsed {
		a.sidebarCollapsed = false
		if a.sidebarRestoreWidth > 0 {
			a.sidebarWidth = a.sidebarRestoreWidth
		}
		return
	}
	a.sidebarRestoreWidth = a.sidebarWidth
	a.sidebarCollapsed = true
	a.sidebarWidth = 0
}

func (a *App) drainNotices() {
	c := a.uiCtx
	if c == nil {
		c = ui.Current()
	}
	for _, n := range a.notices {
		if n.action != "" && n.onAction != nil {
			c.AddToast(ui.Toast{
				Title:    n.text,
				Timeout:  n.timeout,
				Action:   n.action,
				OnAction: n.onAction,
			})
			continue
		}
		if n.isErr {
			c.AddToast(ui.Toast{Title: n.text, Type: "error"})
			continue
		}
		c.Toast(n.text)
	}
	a.notices = a.notices[:0]
}

func (a *App) connDot() ui.Element {
	c := ui.Current()
	connState := sel(a, func() string {
		switch {
		case a.connConnecting():
			return "connecting"
		case a.conn.Connected():
			return "on"
		case a.conn.Err != nil:
			return "error"
		default:
			return "off"
		}
	})
	b := ui.ButtonBase().Style(
		s.Width(16), s.Height(16), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label("hc status").Tooltip(func() string {
		label, _, hint := a.connStatus(c.Theme())
		if hint != "" {
			return label + "\n" + hint
		}
		return label
	})
	b.Children(func() {
		ui.Dynamic(func() {
			_, color, _ := a.connStatus(c.Theme())
			switch connState.Get() {
			case "connecting":
				a.spinner("conn", color)
			case "on":
				ui.Icon(sbPlugIcon.rest).Style(s.FontSize(11), s.TextColor(color))
			default:
				ui.Icon(sbPlugOffIcon.rest).Style(s.FontSize(11), s.TextColor(color))
			}
		})
	})
	b.OnClick(func() {
		label, _, hint := a.connStatus(c.Theme())
		if hint != "" {
			a.notify(label+"："+hint, true)
		}
	})
	return b
}

func (a *App) connStatus(t *ui.Theme) (label string, color s.Color, hint string) {
	label, hint = a.connHint()
	switch {
	case a.conn.Connected():
		color = t.TextMuted
	case a.conn.Err != nil:
		color = t.Danger
	default:
		color = t.Warning
	}
	return label, color, hint
}

func (a *App) chatColumnContent() {
	ui.Show(sel(a, func() bool { return a.activeBotChat() != nil }), func() {
		ui.Column().Label("bot conversation").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			a.conversationColumn()
		})
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			a.conversationColumn()
		})
	})
}

func (a *App) conversationColumn() {
	active := sel(a, func() bool { return a.active() != nil })
	bot := sel(a, func() bool { return a.activeBotChat() != nil })
	ui.Show(active, func() {

		linkOpen := sel(a, func() bool { return a.mobileMode && a.mobileUI.linkOpen })
		ui.Show(linkOpen, func() { a.mobileLinkSheetView() }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Label("chat thread").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
					searchOpen := sel(a, func() bool { return a.chatSearch.open })
					ui.Box().Style(
						s.Width(s.Fill),
						s.Height(func() float32 {
							if searchOpen.Get() {
								return jui.ChatSearchBarHeight
							}
							return 0
						}),
						s.Overflow(s.Clip),
						ui.Animate(&ui.Transition{
							Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut},
							Height:    true,
						}),
					).Children(func() {
						ui.Show(searchOpen, func() {
							a.chatSearchBar(a.chatRows.Peek())
						})
					})
					ui.Show(sel(a, func() bool { return len(a.chatRows.Get()) == 0 }), func() {
						a.chatEmptyGuide()
					}, func() {
						messages := ui.List(a.chatListRows, func(r chatListRow) string { return r.key }, func(row chatListRow, lr ui.ListRow) {
							i := lr.Index()
							if row.loadMoreRow {
								a.chatLoadMoreRow()
								return
							}
							if bot.Peek() {
								rows := a.chatRows.Peek()
								if i < len(rows) {
									a.botTranscriptRow(rows, i)
								}
								return
							}
							rowStyle := []s.Attr{s.Width(s.Fill)}
							if i > a.chatListRowOffset() && !row.stableProcess && len(row.row.process) == 0 && row.row.item.Kind == ChatUser && !isContextSummary(row.row.item.Text, false) {
								if _, parked := chatParkedEventOf(row.row.item.Text); !parked {
									rowStyle = append(rowStyle, s.Padding(jui.ChatTurnGap-jui.ChatMessageGap, 0, 0, 0))
								}
							}
							ui.Column().Style(rowStyle...).Children(func() {
								if row.stableProcess {
									a.turnProcessWindowLive(row.key)
									return
								}
								if row.stableAssistant {
									a.assistantMessageLive(row.key)
									return
								}
								r := row.row
								if len(r.process) > 0 {
									a.turnProcessWindow(r)
									return
								}
								item := r.item
								if r.shown != "" {
									item.Text = r.shown
								}
								switch item.Kind {
								case ChatUser:
									a.userMessage(item)
								case ChatAssistant:
									a.assistantMessage(item)
								case ChatTool:
									a.toolMessage(item)
								case ChatNotice:
									a.noticeMessage(item)
								case ChatPermission:
									a.permissionMessage(item)
								case ChatRun:
									if r, ok := a.runByID(item.RunID); ok {
										a.runCard(r)
									}
								}
							})
						})
						messages.Key("chat-messages:" + a.activeChatID)
						messages.Label("chat messages")
						if bot.Peek() {
							messages.Style(s.Grow(1), s.Width(s.Fill), s.Padding(jui.Space16, jui.Space32, jui.Space8, jui.Space32), s.Gap(0))
						} else {

							pane := sel(a, a.chatPaneWidth)
							messages.Style(s.Grow(1), s.Width(pane.Get), s.AlignSelf(s.Center),
								s.Padding(jui.Space20, 0, jui.Space8, 0), s.PaddingX(func() float32 {
									return (pane.Get() - a.chatColumnWidth()) / 2
								}), s.Gap(jui.ChatMessageGap))
						}
						if a.chatFollowEnd {
							messages.FollowEnd()
						}
						if !a.activeChatStreaming() {
							messages.FollowAnimation(ui.Smooth)
						}

						followChatID := a.activeChatID
						ui.Effect(func() {
							atEnd := messages.AtEnd()
							if a.activeChatID == followChatID {
								a.chatFollowEnd = atEnd
								if c := a.chatByID(followChatID); c != nil {
									c.list.FollowEnd = atEnd
								}
							}
						})

						messages.OnShortcut(0, ui.KeyEscape, func() { a.collapseLastToolFold() })
						a.chatList = messages
						a.bindChatTurnMarks(messages, a.activeChatID)
					})
				})
			})
		})
		a.pendingPromptStrip()
		a.outboxStrip()
		ui.Show(sel(a, func() bool { return !bot.Peek() }), func() { a.chatAgentStatusBar() })
		ui.Show(sel(a, func() bool { return !bot.Peek() }), func() { a.chatBtwCard() })
		ui.Show(bot, func() {
			a.botLaunchRow(a.active())
			a.botComposer()
		}, func() {
			if a.mobileMode && ui.Current().Size().Get().Width >= mobileWideBreakpoint {

				ui.Row().Label("ipad composer status line").Style(s.Width(func() float32 { return a.chatColumnWidth() }), s.AlignSelf(s.Center), s.Height(32), s.Gap(jui.SpaceTight), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					a.chatGitToggle()
					ui.Spacer()
					a.agentChangeToggle()
					a.paperToolsToggle()
					a.chatToolsToggle()
					a.chatTerminalToggle()
				})
			}
			if !a.mobileMode && a.chatDeskVisible() {

				ui.Row().Label("composer status line").Style(s.Width(s.Fill), s.AlignSelf(s.Start), s.Height(24), s.Gap(jui.SpaceTight), s.Align(s.Center), s.Margin(0, 0, 6, 0), s.NoShrink(true)).Children(func() {
					a.chatGitToggle()
					ui.Spacer()
					a.agentChangeToggle()
					a.paperToolsToggle()
					a.chatToolsToggle()
					a.chatTerminalToggle()
				})
			}
			a.composer()
		})
	})
}

func (a *App) chatEmptyGuide() {
	c := ui.Current()
	t := c.Theme()
	chat := a.active()
	var contextLabel string
	var inProject bool
	if chat != nil {
		if p, ok := a.projectByID(chat.meta.ProjectID); ok {
			inProject = true
			host := strings.TrimSpace(p.Machine)
			if host == "" {
				host = i18n.T("Local", "本地")
			}
			contextLabel = p.Name + " " + host
		} else if a.chatIsRemote(chat) {
			contextLabel = a.restartHostName(chat)
		}
	}
	prefill := func(text string) {
		a.draft = text
		a.chatSearch.restoreComposer = true
		a.syncBindings()
		a.publishUI()
	}
	ui.Column().Label("chat messages").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space12), s.Padding(jui.Space24)).Children(func() {
		ui.Icon(jui.IconChat).Style(s.FontSize(28), s.TextColor(s.Palette.TextMuted)).Label("empty chat")
		if contextLabel != "" {
			ui.Row().Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusPill), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Text(contextLabel).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		}
		ui.Text(i18n.T("Type a message to start, or / for commands", "输入消息开始对话，或输入 / 查看指令")).
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.Justify(s.Center), s.Wrap(true)).Children(func() {
			if inProject {
				a.chatStarterChip(i18n.T("Explore codebase", "了解项目结构"), func() {
					prefill(i18n.T("Summarize the structure and key entry points of this project.", "帮我梳理这个项目的目录结构和核心入口。"))
				})
				a.chatStarterChip(i18n.T("Review changes", "查看最近改动"), func() {
					prefill(i18n.T("Check the current git status and summarize recent changes.", "检查当前 Git 状态并总结最近的改动。"))
				})
			}
			a.chatStarterChip(i18n.T("/ Commands", "/ 指令"), func() {
				prefill("/")
			})
			paletteLabel := i18n.T("Command palette (⌘⇧P)", "命令面板 (⌘⇧P)")
			if a.mobileMode {
				paletteLabel = i18n.T("Command palette", "命令面板")
			}
			a.chatStarterChip(paletteLabel, func() {
				a.openCommandPalette()
			})
		})
		if !a.mobileMode {
			ui.Text(i18n.T("Enter to send · Shift+Enter newline · ⌘F find in chat", "Enter 发送 · Shift+Enter 换行 · ⌘F 页内搜索")).
				Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(jui.InkTertiaryColor(t)))
		}
	})
}

func (a *App) chatStarterChip(label string, onClick func()) {
	c := ui.Current()
	t := c.Theme()
	chipHeight, chipPadX := float32(26), float32(10)
	if a.mobileMode {
		chipHeight, chipPadX = 36, 14
	}
	b := ui.ButtonBase().Style(
		s.Height(chipHeight), s.Padding(0, chipPadX), s.Radius(jui.RadiusPill),
		s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label("starter " + label)
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
	b.OnClick(onClick)
}

func (a *App) chatHeader() {
	sig := sel(a, func() string {
		archived := len(a.archivedChats())
		chat := a.active()
		if chat == nil {
			return fmt.Sprint(archived)
		}
		activity, _ := a.chatActivityFor(chat)
		return fmt.Sprint(chat.meta.ID, "|", chat.meta.Title, "|", activity, "|", chatArchived(chat), "|", ChatRoleOf(chat.meta), "|", archived, "|", a.remoteChatHibernated(chat), "|", chatEngineID(chat.meta))
	})
	headerHeight := func() float32 {
		sig.Get()
		if chat := a.active(); chat != nil && ChatRoleOf(chat.meta) == ChatRoleBot {
			return 52
		}
		return 44
	}
	ui.Row().Label("chat header").Style(s.Height(headerHeight), s.NoShrink(true), s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(0, jui.Space16), s.Align(s.Center), s.Background(s.Palette.
		Background), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).DragWindow().Children(func() {
		ui.Dynamic(func() {
			sig.Get()
			chat := a.active()
			if chat != nil && ChatRoleOf(chat.meta) == ChatRoleBot {

				a.botChatHeaderContent(chat)
			} else if chat != nil {

				title := sidebarChatTitle(chat.meta.Title)
				chatEngineIcon(chatEngineID(chat.meta), 14)
				ui.Text(title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MaxWidth(280)).Tooltip(title)
				chatStatusIndicator("chat header status", a.chatStatusViewFor(chat), runningToolText(chat))
				if chatArchived(chat) {
					ui.Text(i18n.T("Archived", "已归档")).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).Tooltip(i18n.T("This chat is archived; restore it from Archive", "此对话已归档；可从归档中恢复"))
				}
				ui.Spacer()
			} else {
				ui.Spacer()
			}
			if chat == nil || ChatRoleOf(chat.meta) != ChatRoleBot {
				a.chatArchiveButton(len(a.archivedChats()))
				iconButton(iconSearch, "chat search", "Search chat", false, a.openChatSearch)
				iconButton(iconGear, "settings", "Settings", false, a.openSettings)
				iconButton(iconPlus, "new chat", "New chat", false, a.newChat)
			}
		})
	})
	a.chatRestartBanner()
}

func (a *App) chatRestartBanner() {
	ui.Show(sel(a, func() bool {
		st := a.remoteChatRestartTarget(a.active()).state
		return st != remoteChatRestartReady
	}), func() {
		chat := a.active()
		st := a.remoteChatRestartTarget(chat).state
		a.chatRestartHint(chat, st, st.hint(a.restartHostName(chat)))
	})
}

func (a *App) chatArchiveButton(count int) ui.Element {
	c := ui.Current()
	t := c.Theme()
	tip := i18n.T("Archive", "归档")
	if count > 0 {
		tip = i18n.Tf("Archive (%d)", "归档 (%d)", count)
	}
	b := ui.ButtonBase().Style(
		s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Scale(0.94)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Pose: true}),
	).Label("chat archive").Tooltip(tip).Children(func() {
		ui.Icon(iconArchive).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		if count > 0 {
			ui.Text(fmt.Sprint(count)).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
		}
	})
	b.OnClick(a.openArchive)
	return b
}

func (a *App) chatAttention(chat *chatState) (bool, string) {
	if chat == nil {
		return false, ""
	}
	activity, run := a.chatActivityFor(chat)
	switch activity {
	case chatRowQuestion:
		return true, "需要你回答"
	case chatRowApproval:
		return true, "等待批准"
	case chatRowError:
		return true, "上次执行出错"
	}
	if activity == chatRowBlocked {
		if tip := runDetail(run); tip != "" {
			return true, tip
		}
		return true, "worker 被阻塞"
	}
	return false, ""
}

func (a *App) composerHostLabel(chat *chatState) (string, string) {
	if chat == nil {
		return "", ""
	}
	hostID := strings.TrimSpace(chat.meta.HostID)
	if hostID == "" || hostID == a.localDeviceID() {
		return "local", "在本机运行"
	}
	name := a.remoteChatHostLabel(chat)
	if name == "" {
		name = hostID
	}
	return name, "在 " + name + " 上运行"
}

func (a *App) assistantItemByKey(key string) (ChatItem, bool) {
	rows := a.chatRows.Get()
	for i := len(rows) - 1; i >= 0; i-- {
		if len(rows[i].process) == 0 && rows[i].item.ID == key {
			item := rows[i].item
			if rows[i].shown != "" {
				item.Text = rows[i].shown
			}
			return item, true
		}
	}
	return ChatItem{}, false
}

func (a *App) assistantMessageLive(key string) {
	var last ChatItem
	itemMemo := ui.NewMemoFunc(func() ChatItem {
		if it, ok := a.assistantItemByKey(key); ok {
			last = it
		}
		return last
	}, func(x, y ChatItem) bool { return reflect.DeepEqual(x, y) })
	initial := itemMemo.Peek()
	if initial.ID == "" {
		return
	}
	origin := a.messageFileOrigin(initial)
	done := sel(a, func() bool {
		a.chatRows.Get()
		return !a.chatItemStreamingID(key)
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
		a.chatMarkdownForReplyLive(key, itemMemo.Get, origin, jui.ChatContentWidth, done.Get)
		a.assistantFileRowsLive(itemMemo.Get, origin)
		a.assistantLinkRowsLive(itemMemo.Get)
		a.assistantImagesLive(itemMemo.Get, origin, 6)
	})
}

func (a *App) assistantMessage(item ChatItem) {
	if isContextSummary(item.Text, false) {
		machineGuide(func() { a.contextSummaryRow(item) })
		return
	}
	origin := a.messageFileOrigin(item)
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
		a.chatMarkdownForAssistantItem(item, origin)
		a.assistantFileRows(item)
		a.assistantLinkRows(item)
		a.assistantImages(item, origin, 6)
	})
}

func machineGuide(fn func()) {
	c := ui.Current()
	t := c.Theme()
	ui.Column().Style(s.Width(s.Fill), s.Padding(jui.SpaceTight, 0, jui.SpaceTight, jui.ChatGuideInset), s.BorderColor(jui.ChatGuideColor(t)), s.BorderWidth(0, 0, 0, jui.ChatGuideWidth)).
		Children(fn)
}

type toolFoldKind uint8

const (
	toolFoldGroup toolFoldKind = iota + 1
	toolFoldLone
	toolFoldFailure
	toolFoldSummary
	toolFoldError
	toolFoldMessage
)

type toolFoldRef struct {
	key  string
	kind toolFoldKind
}

func (a *App) toolFoldChanged(key string, kind toolFoldKind, open bool) {
	if a.toolGroups == nil {
		a.toolGroups = make(map[string]bool)
	}
	a.toolGroups[key] = open
	if open {
		a.lastToolFold = toolFoldRef{key: key, kind: kind}
		return
	}
	if a.lastToolFold.key == key {
		a.lastToolFold = toolFoldRef{}
	}
}

func (a *App) closeToolFold(key string) {
	a.toolGroups[key] = false
	if a.lastToolFold.key == key {
		a.lastToolFold = toolFoldRef{}
	}
	a.holdChatList = true
	a.publishUI()
}

func (a *App) forgetToolFold(key string) {
	delete(a.toolGroups, key)
	if a.lastToolFold.key == key {
		a.lastToolFold = toolFoldRef{}
	}
}

func (a *App) collapseLastToolFold() {
	c := ui.Current()
	if c.FocusTakesText() {
		return
	}
	ref := a.lastToolFold
	if ref.key == "" || ref.kind == 0 || !a.toolGroups[ref.key] {
		return
	}
	a.closeToolFold(ref.key)
}

func toolFoldFooterLabel(key string, kind toolFoldKind) string {
	name := "tool fold"
	switch kind {
	case toolFoldGroup:
		name = "tool group"
	case toolFoldLone:
		name = "tool row"
	case toolFoldFailure:
		name = "tool failure"
	case toolFoldSummary:
		name = "context summary"
	case toolFoldError:
		name = "error detail"
	case toolFoldMessage:
		name = "message"
	}
	return "collapse " + name + " " + key
}

func (a *App) toolFoldFooter(key string, kind toolFoldKind) {
	b := ui.ButtonBase().Style(
		s.Width(s.Fill), s.Gap(jui.Space4), s.Padding(jui.Space4, jui.Space4), s.Radius(jui.RadiusXS),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Label(toolFoldFooterLabel(key, kind)).Tooltip("收起")
	b.Children(func() {
		ui.Icon(jui.IconUp).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text("收起").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
	b.OnClick(func() {
		a.closeToolFold(key)
	})
}

func (a *App) toolMessage(item ChatItem) {
	machineGuide(func() {
		a.toolMessageBody(item, textSize(textCode, 0))
	})
}

func (a *App) toolMessageBody(item ChatItem, lineSize float32) {
	if item.ToolDone && !item.ToolOK {
		a.toolFailureRow(item.ID, []ChatItem{item}, "tool failure "+item.ID)
		return
	}
	a.toolFoldRow(item, lineSize)
}

func (a *App) toolFoldRow(item ChatItem, lineSize float32) {
	key := item.ID
	open := a.foldSignal(key, toolFoldLone)
	line := chatToolRowFoldLine(item)
	parts := ui.CollapsibleBase(open)
	parts.Trigger.Key("tool:" + key)
	parts.Trigger.Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.SpaceTight, 0), s.Align(s.Center))
	parts.Trigger.Label("tool row " + line).Tooltip(func() string {
		if open.Get() {
			return "点击收起"
		}
		return "点击查看完整命令与输出"
	}).Children(func() {
		ui.Icon(jui.IconDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.Rotate(func() float32 {
			return chatDisclosureAngle(open.Get())
		})).Label("tool row disclosure")
		live := sel(a, func() bool { return a.liveToolID() == item.ID })
		ui.Dynamic(func() {
			switch {
			case !item.ToolDone && (item.ToolUnknown || !live.Get()):
				ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(s.Palette.TextMuted)).Tooltip("状态未知")
			case !item.ToolDone:
				a.spinner("tool:"+item.ID, s.Palette.TextMuted)
			}
		})
		ui.Text(line).Style(s.FontSize(lineSize), s.Font("monospace"), s.TextColor(s.Palette.
			TextMuted), s.SingleLine(true), s.Grow(1))
	})
	parts.Panel(func(panel ui.Element) {
		panel.Style(s.Gap(jui.Space8), s.Padding(jui.Space4, 0, jui.SpaceTight, 0)).Children(func() {
			a.toolDetail(item)
			a.toolFoldFooter(key, toolFoldLone)
		})
	})

	a.toolImage(item)
}

func (a *App) toolFailureRow(key string, tools []ChatItem, label string) {
	c := ui.Current()
	t := c.Theme()
	open := a.foldSignal(key, toolFoldFailure)
	_, failed, _ := chatToolGroupCounts(tools)
	line := chatToolFailureLine(tools)
	at := chatToolFailureTime(tools)
	tip := chatToolGroupFailureTip(tools)
	if tip == "" {
		tip = "调用失败"
	}
	tip += "\n点击查看完整命令与输出"
	parts := ui.CollapsibleBase(open)
	parts.Trigger.Key("failure:" + key)
	parts.Trigger.Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Background(jui.ChatFailureSurface(t)))
	parts.Trigger.Label(label).Tooltip(tip).Children(func() {
		ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(s.Palette.Danger), s.NoShrink(true))
		ui.Text(chatToolGroupFailureLabel(failed)).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.
			Danger), s.SingleLine(true), s.NoShrink(true))
		if line != "" {
			ui.Text(line).Style(s.FontSize(textSize(textCode, -1)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1))
		} else {
			ui.Spacer()
		}
		if !at.IsZero() {
			ui.Text(chatHeaderAge(at, time.Now())).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).Tooltip(chatAgeTip(at))
		}
	})
	parts.Panel(func(panel ui.Element) {
		panel.Style(s.Gap(jui.Space12), s.Padding(jui.Space8, 0, jui.SpaceTight, 0)).Children(func() {
			for _, tool := range tools {
				a.toolDetail(tool)
				a.toolImage(tool)
			}
			a.toolFoldFooter(key, toolFoldFailure)
		})
	})
}

func (a *App) toolDetail(item ChatItem) {
	c := ui.Current()
	t := c.Theme()
	ui.Column().Style(s.Gap(jui.Space4)).Children(func() {
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Text(chatToolVerbName(item)).Style(s.FontSize(textSize(textCode, -1)), s.Font("monospace"), s.TextColor(s.Palette.
				TextMuted), s.SingleLine(true), s.NoShrink(true))
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				if state := chatToolStateLabel(item, live.Get()); state != "" {
					ui.Icon(jui.IconDot).Style(s.FontSize(5), s.TextColor(chatToolStateColor(t, item)))
					ui.Text(state).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(chatToolStateColor(t, item)), s.SingleLine(true))
				}
			})
		})
		if input := chatToolExpandedInput(item); input != "" {
			ui.Text(input).Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.TextColor(s.Palette.Text), s.MaxLines(30)).Selectable()
		} else {
			ui.Text("（未记录到参数）").Style(s.FontSize(textSize(textCode, -1)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		}
		ui.Text("输出").Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(s.Semibold), s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }), s.SingleLine(true))
		if summary := strings.TrimSpace(item.ToolSummary); summary != "" {
			ui.Text(summary).Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.TextColor(s.Palette.Text), s.MaxLines(30)).Selectable()
		} else {
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				label := "（未记录到输出）"
				if live.Get() && !item.ToolDone {
					label = "等待结果…"
				} else if item.ToolDone {
					label = "（无输出）"
				}
				ui.Text(label).Style(s.FontSize(textSize(textCode, -1)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		}
		if (item.ToolName == "mcp__jijm_ssh__query_logs" || item.ToolName == "mcp__jijm_ssh__docker_ps" || item.ToolName == "mcp__jijm_ssh__docker_logs") && item.ToolDone {
			sshResourceButton("查看 SSH 操作记录", "open SSH operation record", func() { a.showSSHOperation(item) })
		}
	})
}

func (a *App) noticeMessage(item ChatItem) {
	if item.IsErr {
		a.errorNoticeMessage(item)
		return
	}
	ui.Row().Style(s.Gap(jui.Space8), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		ui.Text(item.Text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.MaxWidth(640)).Selectable()
	})
}

func (a *App) chatLoadMoreRow() {
	chatID := a.activeChatID
	if c := a.active(); c != nil && c.docHasMoreBefore && !c.docLoadingOlder && !a.chatFollowEnd {
		a.submit(func() { a.loadOlderChatPage(chatID) })
	}
	loading := sel(a, func() bool { c := a.active(); return c != nil && c.docLoadingOlder })
	label := sel(a, func() string { return a.chatLoadMoreLabel(a.active()) })
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(jui.Space4, 0, jui.Space8, 0)).Children(func() {
		btn := ui.ButtonBase().Label("load older chat messages").Style(
			s.Gap(jui.Space8), s.Padding(jui.Space4, jui.Space12), s.Radius(999),
			s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			s.Background(s.Palette.Surface), s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Cursor(s.CursorPointer),
		)
		btn.Children(func() {
			ui.Show(loading, func() {
				a.spinner("chat-load-more", s.Palette.TextMuted)
			})
			ui.Text(label.Get).Style(
				s.FontSize(textSize(textInterface, -1)), s.FontFeatures("tnum"),
				s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
			)
		})
		btn.OnClick(func() {
			a.loadOlderChatPage(chatID)
		})
	})
}

const (
	userMessageMaxWidth       float32 = 600
	userMessageCollapsedLines         = 8
)

func (a *App) userMessage(item ChatItem) {
	c := ui.Current()
	if ev, ok := chatParkedEventOf(item.Text); ok {
		a.parkedEventRow(item, ev)
		return
	}
	if isContextSummary(item.Text, false) {
		machineGuide(func() { a.contextSummaryRow(item) })
		return
	}
	t := c.Theme()
	waiting := item.ExecState == "queued" || item.ExecState == "waiting_blob"
	ink, imageOpacity := t.Text, float32(1)
	if waiting {
		ink, imageOpacity = t.Text.Alpha(0.68), 0.65
	}
	foldID, open := a.userMessageFold(item)
	age := chatHeaderAge(item.Time, time.Now())
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
		ui.Column().Style(s.Align(s.End), s.Shrink(1), s.MinWidth(0), s.MaxWidth(func() float32 {
			return min(userMessageMaxWidth, a.chatColumnWidth())
		}), s.Gap(jui.Space4)).Children(func() {
			row := ui.Row().Style(
				s.MinHeight(30), s.Radius(jui.RadiusLG),
				s.Background(jui.UserBubbleSurface(t)),
				s.BorderWidth(0.5), s.BorderColor(jui.UserBubbleBorder(t)),
				s.Gap(jui.Space12), s.Padding(10, 14), s.Align(s.Start),
			).Label("user turn")
			if waiting {
				row.Tooltip(i18n.T("Waiting for the model", "等待模型读取"))
			}

			var cut ui.Reader[bool]
			row.Children(func() {
				if item.Text != "" {
					cut = a.userMessagePartialText(item, ink, open)
				}
			})
			a.userMessageMetaRow(foldID, open, cut, age, item.Time)
			if len(item.Images) > 0 {
				ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Gap(jui.Space8), s.Padding(jui.Space8, 0, 0, 0), s.Opacity(imageOpacity)).Children(func() {
					for i := range item.Images {
						a.userMessageImage(item, i).Tooltip(item.Images[i].Name)
					}
				})
			}
			a.userMessageAttachments(item, imageOpacity)
			a.userMessageStateRows(item, s.End)
		})
	})
}

func chatUserFoldKey(item ChatItem) string {
	id := item.ID
	if id == "" {
		id = item.Text
	}
	return "msg:" + id
}

func (a *App) userMessageFold(item ChatItem) (string, *ui.Signal[bool]) {
	id := item.ID
	if id == "" {
		id = item.Text
	}
	return id, a.foldSignal(chatUserFoldKey(item), toolFoldMessage)
}

func hasLongUnbrokenToken(text string) bool {
	run := 0
	for _, r := range text {
		if r <= ' ' || r == '/' || r == '-' || r >= 0x2E80 {
			run = 0
			continue
		}
		run++
		if run >= 40 {
			return true
		}
	}
	return false
}

func (a *App) userMessagePartialText(item ChatItem, ink s.Color, open *ui.Signal[bool]) ui.Reader[bool] {
	attrs := []s.Attr{
		s.Font(func() string { return a.fontFamily(fontBody) }),
		s.FontSize(textSize(textBody, 0)), s.LineHeight(1.5), s.FontWeight(400),
		s.TextColor(ink), s.Pretty(true),
		s.MaxLines(func() int {
			if open.Get() {
				return 0
			}
			return userMessageCollapsedLines
		}),
		s.Shrink(1), s.MinWidth(0),
	}
	if hasLongUnbrokenToken(item.Text) {
		attrs = append(attrs, s.BreakAll(true))
	}
	text := ui.Text(item.Text).Style(attrs...).Selectable()
	return text.Truncated()
}

func (a *App) userMessageMetaRow(foldID string, open *ui.Signal[bool], cut ui.Reader[bool], age string, at time.Time) {
	t := ui.Current().Theme()
	ui.Dynamic(func() {
		isOpen := open != nil && open.Get()
		showFold := (foldID != "" || cut != nil) && (isOpen || (cut != nil && cut.Get()))
		// On phone/iPad the lone age word hugs the screen edge under the own
		// bubble and reads as clutter; the fold control still shows when needed.
		showAge := age != "" && !a.mobileMode
		if !showFold && !showAge {
			return
		}
		ui.Row().Label("user message meta "+foldID).Style(s.Justify(s.End), s.Align(s.Center), s.Gap(jui.Space8), s.Padding(0, jui.Space4, 0, 0)).Children(func() {
			if showFold {
				toggle := ui.ButtonBase().Key("user-fold:"+foldID).Label("toggle user message "+foldID).Style(
					s.Gap(jui.Space4), s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center),
					s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
				).Tooltip(func() string {
					if isOpen {
						return "收起消息"
					}
					return "展开完整消息"
				})
				toggle.Children(func() {
					label := "展开全文"
					if isOpen {
						label = "收起"
					}
					ui.Text(label).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					ui.Icon(jui.IconDown).Style(s.FontSize(9), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
						s.Rotate(func() float32 { return chatDisclosureAngle(isOpen) }))
				})
				toggle.OnClick(func() {
					next := !open.Peek()
					open.Set(next)
					a.toolFoldChanged("msg:"+foldID, toolFoldMessage, next)
					if !next {
						a.holdChatList = true
					}
					a.publishUI()
				})
			}
			if showAge {
				ui.Text(age).Style(
					s.FontSize(textSize(textInterface, -1)), s.FontFeatures("tnum"),
					s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true),
				).Tooltip(chatAgeTip(at))
			}
		})
	})
}

func (a *App) userMessageFoldControl(foldID string, open *ui.Signal[bool], cut ui.Reader[bool]) {
	if foldID == "" && cut == nil {
		return
	}
	t := ui.Current().Theme()
	ui.Dynamic(func() {
		isOpen := open.Get()
		if !isOpen && (cut == nil || !cut.Get()) {
			return
		}
		ui.Row().Label("user message fold " + foldID).Style(s.Justify(s.End)).Children(func() {
			toggle := ui.ButtonBase().Key("user-fold:"+foldID).Label("toggle user message "+foldID).Style(
				s.Gap(jui.Space4), s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Tooltip(func() string {
				if isOpen {
					return "收起消息"
				}
				return "展开完整消息"
			})
			toggle.Children(func() {
				label := "展开全文"
				if isOpen {
					label = "收起"
				}
				ui.Text(label).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				ui.Icon(jui.IconDown).Style(s.FontSize(9), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
					s.Rotate(func() float32 { return chatDisclosureAngle(isOpen) }))
			})
			toggle.OnClick(func() {
				next := !open.Peek()
				open.Set(next)
				a.toolFoldChanged("msg:"+foldID, toolFoldMessage, next)
				if !next {
					a.holdChatList = true
				}
				a.publishUI()
			})
		})
	})
}

func (a *App) userMessageStateRows(item ChatItem, align s.Alignment) {
	rowStyle := s.Of(s.Padding(jui.Space8, 0, 0, 0))
	if align == s.End {
		rowStyle = s.Of(rowStyle, s.Justify(s.End))
	}
	if item.ExecState == "error" || item.ExecState == "interrupted" {
		if label, tip := a.userMessageExecLabel(item); label != "" {
			health := a.remoteChatHealth()
			retryable := a.chatIsRemote(a.active()) && chatUserRetryable(item)
			if retryable {
				if health.Online() {
					tip += "\n点击重试：host 会重新执行这条消息，不会复制"
				} else {
					tip += "\n" + chatUserRetryBlockedTip(health)
				}
			}
			row := ui.Row().Style(rowStyle).Label("message state " + item.ID).Tooltip(tip)
			row.Children(func() {
				if !retryable {
					ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
					return
				}
				retry := ui.ButtonBase().Key("retry message "+item.ID).KeepFocus().
					Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover))).
					Label("retry message").Tooltip(tip).Group()
				retry.Children(func() {
					ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true), s.NoShrink(true),
						s.TextColor(s.Palette.TextMuted), s.GroupHover(s.TextColor(s.Palette.Text)))
				})
				retry.OnClick(func() {
					a.retryRemoteUserItem(a.active(), item)
				})
			})
		}
	}
}

func (a *App) parkedEventRow(item ChatItem, ev chatParkedEvent) {
	machineGuide(func() {
		a.parkedEventRowBody(item, ev, textSize(textInterface, 0))
	})
}

func (a *App) parkedEventRowBody(item ChatItem, ev chatParkedEvent, nameSize float32) {
	c := ui.Current()
	t := c.Theme()
	color := chatParkedEventColor(t, ev)
	ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.Padding(jui.SpaceTight, 0)).
		Label("worker event " + ev.Name).Tooltip(ev.Raw).Children(func() {
		ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(color), s.NoShrink(true))
		ui.Text(ev.Name).Style(s.FontSize(nameSize), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
		meta := ev.State
		if age := chatHeaderAge(item.Time, time.Now()); age != "" {
			if meta != "" {
				meta += " · "
			}
			meta += age
		}
		if meta != "" {
			ui.Text(meta).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(color), s.SingleLine(true), s.Grow(1))
		} else {
			ui.Spacer()
		}
	})
}

func (a *App) runCard(r Run) {
	id := r.ID
	sig := sel(a, func() string {
		cur, ok := a.runByID(id)
		if !ok {
			return ""
		}
		progress := ""
		if cur.Progress != nil {
			progress = fmt.Sprint(*cur.Progress)
		}
		return fmt.Sprint(cur.Status, "|", cur.StatusMsg, "|", cur.StatusTitle, "|", cur.StatusKind, "|", cur.Terminal, "|", cur.Cwd, "|", progress)
	})
	ui.Dynamic(func() {
		sig.Get()
		cur, ok := a.runByID(id)
		if !ok {
			cur = r
		}
		machineGuide(func() { a.runCardBody(cur) })
	})
}

func (a *App) runCardBody(r Run) {
	c := ui.Current()
	t := c.Theme()
	openPtr := a.openCards[r.ID]
	if openPtr == nil {
		closed := false
		openPtr = &closed
		a.openCards[r.ID] = openPtr
	}
	open := a.bindBool(openPtr)

	blocked := r.Status == "blocked"
	failed := r.Status == "error" || r.Status == "lost" || r.Status == "removed"
	attention := blocked || failed
	card := ui.Column()
	switch {
	case failed:
		card.Style(s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusMD), s.Gap(jui.SpaceTight), s.Background(jui.ChatFailureSurface(t)))
	case blocked:
		card.Style(s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusMD), s.Gap(jui.SpaceTight), s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
	default:
		card.Style(s.Padding(jui.Space8, 0), s.Gap(jui.SpaceTight), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border))
	}
	card.Children(func() {
		parts := ui.CollapsibleBase(open)
		parts.Trigger.Key("card:" + r.ID)
		parts.Trigger.Style(s.Gap(jui.Space8))
		parts.Trigger.Label("run card " + r.Title()).Children(func() {
			a.runEventMark(r, "card:"+r.ID)
			titleStyle := s.Of(s.SingleLine(true), s.Grow(1))
			if attention {
				titleStyle = s.Of(titleStyle, s.FontSize(textSize(textInterface, 1)), s.FontWeight(600))
			} else {
				titleStyle = s.Of(titleStyle, s.FontSize(textSize(textInterface, 0)))
			}
			ui.Text(r.Title()).Style(titleStyle)
			ui.Text(chatRunStateLabel(r)).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(statusColor(t, r.Status)), s.SingleLine(true), s.NoShrink(true))
			ui.Spacer()
			runAgeLabel(r, time.Now())
			if p, mismatch := a.projectMismatch(r); mismatch {
				ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.Warning)).
					Tooltip("不属于项目 " + p.Name)
			}
			if r.Terminal != "" {
				terminalChip(r.Terminal)
			}
		})
		ui.Watch(open.Get, func(v, prev bool) {
			if v == prev {
				return
			}
			a.selectRun(r.ID)
			delete(a.readKeys, r.ID)
			if v {
				a.readLater(r.Terminal, readLines(r))
				return
			}

			if a.worker.send.runID == r.ID {
				a.cancelWorkerSend()
			}
		})

		ui.Show(sel(a, func() bool { return attention && !open.Get() }), func() {
			if r.Cwd != "" {
				ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
					ui.Icon(jui.IconFolder).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
					ui.Text(r.Cwd).Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true))
				})
			}
			if detail := runDetail(r); detail != "" {
				ui.Text(detail).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(statusColor(t, r.Status)))
			}
		})
		parts.Panel(func(panel ui.Element) {
			panel.Style(s.Gap(jui.SpaceTight)).Children(func() {
				a.runFacts(r)
				a.outputPane(r)
				a.runActions(r)
			})
		})
	})
}

func (a *App) runFacts(r Run) {
	c := ui.Current()
	t := c.Theme()
	if r.Cwd != "" {
		ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
			ui.Icon(jui.IconFolder).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			ui.Text(r.Cwd).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
	}
	if r.Progress != nil {
		ui.ProgressBar(float64(*r.Progress) / 100).Style(s.Width(120))
	}
	if detail := runDetail(r); detail != "" {
		ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
			ui.Icon(statusIcon(r)).Style(s.FontSize(10), s.TextColor(statusColor(t, r.Status)))
			ui.Text(detail).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		})
	}
}

func (a *App) outputPane(r Run) {
	sig := sel(a, func() string {
		out := a.outputs[r.Terminal]
		if out == nil {
			return ""
		}
		state := "loading"
		if !out.Loading {
			state = "ready"
		}
		return fmt.Sprint(state, "|", out.Err, "|", out.Why, "|", out.Complete, "|", len(out.Text), "|", out.Text)
	})
	ui.Dynamic(func() {
		if sig.Get() == "" {
			return
		}
		out := a.outputs[r.Terminal]
		ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space8), s.Gap(jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(s.Palette.
			Surface)).Children(func() {
			warn := out.Why != "" || !out.Complete
			if out.Loading || warn || out.Err != "" {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					if out.Loading {
						a.spinner("read:"+r.ID, s.Palette.TextMuted)
					}
					if out.Why != "" {
						ui.Icon(jui.IconAlert).Style(s.FontSize(10), s.TextColor(s.Palette.Warning)).
							Tooltip("仅当前屏幕：" + out.Why)
					} else if !out.Complete {
						ui.Icon(jui.IconAlert).Style(s.FontSize(10), s.TextColor(s.Palette.Warning)).Tooltip("输出可能不完整")
					}
					if out.Err != "" {
						ui.Icon(jui.IconAlert).Style(s.FontSize(10), s.TextColor(s.Palette.Danger))
						ui.Text(out.Err).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger))
					}
					ui.Spacer()
				})
			}
			if out.Text != "" && out.Err == "" {

				ui.TextArea(a.bindString(&out.Text)).Lines(6, 32).ReadOnly(true).Style(s.BorderWidth(0), s.Padding(0), s.Background(s.Transparent), s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					Text))
			}
		})
	})
}

func (a *App) runActions(r Run) {
	a.runActionRow(r)
}

func (a *App) pendingPromptShortcuts() {
	ui.Shortcut(ui.Cmd, ui.KeyY, func() { a.answerPendingPermission(true) })
	ui.Shortcut(ui.Cmd, ui.KeyEnter, a.submitPendingQuestion)
}

func (a *App) pendingPromptKey(chat *chatState, k ui.TextKey) bool {
	if k.Mods != ui.Cmd {
		return false
	}
	switch k.Key {
	case ui.KeyY, ui.KeyN:
		if _, ok := firstPendingPermission(chat); !ok {
			return false
		}
		a.answerPendingPermission(k.Key == ui.KeyY)
		return true
	case ui.KeyEnter:
		if _, ok := firstPendingQuestion(chat); !ok {
			return false
		}
		a.submitPendingQuestion()
		return true
	}
	return false
}

func (a *App) pendingPromptStrip() {
	sig := sel(a, func() string {
		chat := a.active()
		item, ok := firstPendingPrompt(chat)
		if !ok {
			return ""
		}
		return fmt.Sprint(chat.meta.ID, "|", item.ID, "|", item.QuestionsReady(), "|", len(item.Questions), "|", item.ToolDetail)
	})
	ui.Dynamic(func() {
		if sig.Get() == "" {
			return
		}
		chat := a.active()
		item, ok := firstPendingPrompt(chat)
		if !ok {
			return
		}
		t := ui.Current().Theme()
		question := len(item.Questions) > 0
		summary := permissionInputSummary(item.ToolDetail)
		tip := item.ToolDetail
		if question {
			summary = promptQuestionSummary(item)
			tip = promptQuestionText(item)
		}
		ui.Row().Label("pending prompt").Style(
			s.Width(func() float32 { return a.chatColumnWidth() }), s.AlignSelf(s.Center), s.Margin(0, 0, 6, 0),
			s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusMD), s.Gap(jui.Space8), s.NoShrink(true), s.Align(s.Center),
			s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Warning),
		).Children(func() {
			icon := jui.IconLock
			label := item.ToolName
			if question {
				icon, label = iconHelp, "Claude question"
			}
			ui.Icon(icon).Style(s.FontSize(12), s.NoShrink(true), s.TextColor(s.Palette.Warning)).Tooltip(i18n.T("Waiting for your answer", "等待你的回答"))
			ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.NoShrink(true), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			if summary != "" {
				ui.Text(summary).Style(s.FontSize(textSize(textInterface, 0)), s.Grow(1), s.MinWidth(0), s.TextColor(s.Palette.Text), s.SingleLine(true)).
					Tooltip(tip)
			} else {
				ui.Spacer()
			}
			if question {
				ready := item.QuestionsReady()
				submit := ui.ButtonBase().Key("pending question submit "+item.ID).KeepFocus().
					Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).
					Label("pending question submit").
					Tooltip("Send these answers to Claude (⌘↵)")
				submit.Disabled(!ready)
				submit.Children(func() {
					ui.Text("Submit").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Accent))
				})
				submit.OnClick(func() {
					if ready {
						a.submitQuestionAnswer(chat, item)
					}
				})
				return
			}
			allow := ui.ButtonBase().Key("pending permission allow "+item.ID).KeepFocus().
				Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("pending permission allow").
				Tooltip(i18n.T("Allow this call once (⌘Y)", "允许本次调用 (⌘Y)"))
			allow.Children(func() {
				ui.Text(i18n.T("Allow", "允许")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Accent))
			})
			allow.OnClick(func() {
				a.decidePermission(chat, item, true)
			})
			deny := ui.ButtonBase().Key("pending permission deny "+item.ID).KeepFocus().
				Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("pending permission deny").
				Tooltip(i18n.T("Deny this call; Claude receives the reason (⌘N)", "拒绝本次调用；Claude 会收到原因 (⌘N)"))
			deny.Children(func() {
				ui.Text(i18n.T("Deny", "拒绝")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger))
			})
			deny.OnClick(func() {
				a.decidePermission(chat, item, false)
			})
		})
	})
}

func promptQuestionSummary(item ChatItem) string {
	if len(item.Questions) == 0 {
		return ""
	}
	return truncate(strings.Join(strings.Fields(item.Questions[0].Question), " "), 120)
}

func promptQuestionText(item ChatItem) string {
	lines := make([]string, 0, len(item.Questions))
	for _, q := range item.Questions {
		if text := strings.TrimSpace(q.Question); text != "" {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "\n")
}

func (a *App) outboxStrip() {
	ui.Dynamic(func() {
		_ = sel(a, func() string {
			label, _ := chatOutboxStatus(a.active())
			return label
		}).Get()
		label, tip := chatOutboxStatus(a.active())
		if label == "" {
			return
		}
		ui.Row().Label("composer outbox").Style(
			s.Width(func() float32 { return a.chatColumnWidth() }), s.AlignSelf(s.Center), s.Margin(0, 0, 4, 0),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(label).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Tooltip(tip)
		})
	})
}

func (a *App) composer() {
	if a.mobileMode {
		a.mobileComposer()
		return
	}
	t := ui.Current().Theme()
	box := ui.Column().Label("composer").Style(
		s.Width(s.Fill), s.Margin(0, 0, jui.ComposerBottomInset, 0),
		s.Padding(10, 12), s.Radius(jui.RadiusMD), s.NoShrink(true), s.Background(jui.RaisedSurface(t)),
		s.BorderWidth(func() float32 {
			if c := a.active(); c != nil && c.btw.open {
				return 1.5
			}
			return 1
		}),
		s.BorderColor(func() s.Color {
			if c := a.active(); c != nil && c.btw.open {
				return s.Palette.Accent
			}
			return s.Palette.Border
		}),
	)

	box.Children(func() {

		ui.Show(sel(a, func() bool {
			c := a.active()
			return c == nil || !c.btw.open
		}), func() { a.draftImageView(); a.draftAttachmentView() })

		ui.DynamicOn(sel(a, func() string {
			if chat := a.active(); chat != nil {
				return chat.meta.ID
			}
			return ""
		}).Get, func(string) {
			ui.Row().Children(func() {
				a.composerInput(box, 36, 6)
			})
		})

		sig := sel(a, func() string {
			chat := a.active()
			btw := chat != nil && chat.btw.open
			ready, note := a.composerSendReady(chat)
			working := a.remoteChatWorking(chat)
			stopReady, stopTip := a.composerStopReady(chat)
			id := ""
			if chat != nil {
				id = chat.meta.ID
			}
			return fmt.Sprint(id, "|", btw, "|", working, "|", stopReady, "|", stopTip, "|", ready, "|", note, "|", strings.TrimSpace(a.draft) == "", "|", len(a.draftImages), "|", len(a.draftAttachments))
		})
		ui.Dynamic(func() {
			sig.Get()
			chat := a.active()
			btwOpen := chat != nil && chat.btw.open
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
				if btwOpen {
					ui.Row().Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Background(s.Palette.Accent), s.NoShrink(true)).Children(func() {
						ui.Text("/btw").Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.FontWeight(s.Bold), s.TextColor(s.Palette.
							AccentText), s.SingleLine(true))
					})
					ui.Text(i18n.T("Side question · Esc to exit", "追问当前旁白 · Esc 退出")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true), s.NoShrink(true))
				} else if chat != nil {
					ui.Row().Style(s.Gap(jui.Space12), s.MinWidth(0), s.Shrink(1), s.Align(s.Center)).Children(func() {
						if ChatRoleOf(chat.meta) == ChatRoleUser {
							a.composerEngineView(chat, box)
						}
						a.composerModelView(chat, box)
						a.composerEffortView(chat, box)
						if ChatRoleOf(chat.meta) != ChatRoleBot {
							a.composerPermissionView(chat, box)
						}
					})
				}
				ui.Spacer()
				if !btwOpen && chat != nil {
					a.composerAttachButtons(false)
				}
				if !btwOpen && a.remoteChatWorking(chat) {
					ready, tip := a.composerStopReady(chat)
					workbenchStopButton(tip, !ready, a.stopActiveChatTurn)
				}

				ready, note := a.composerSendReady(chat)
				tip := "Send"
				if btwOpen {
					tip = "Ask about the aside"
				}
				if note != "" {
					tip = tip + "（" + note + "）"
				}
				disabled := !ready || (strings.TrimSpace(a.draft) == "" && (btwOpen || (len(a.draftImages) == 0 && len(a.draftAttachments) == 0)))
				b := ui.ButtonBase().Style(
					s.Width(26), s.Height(26), s.Radius(jui.RadiusMD), s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Palette.Text), s.Hover(s.Background(s.Palette.AccentHover)),
				).Label("send").Tooltip(tip).Disabled(disabled)
				b.Children(func() {
					ui.Icon(jui.IconSend).Style(s.FontSize(12), s.TextColor(s.Palette.Background))
				})
				b.OnClick(func() {
					if !disabled {
						a.send(a.draft)
					}
				})
			})
		})
	})
}

func (a *App) composerInput(box ui.Element, minHeight, padY float32) *ui.TextAreaElement {

	c := ui.Current()
	draft := a.bindString(&a.draft)
	maxLines := 6
	if a.mobileMode {
		maxLines = 5
	}
	in := ui.TextArea(draft).Lines(1, maxLines).
		Placeholder(func() string {
			if chat := a.active(); chat != nil && chat.btw.open {
				if a.mobileMode {
					return i18n.T("Ask about the aside…", "追问当前旁白…")
				}
				return "Ask about the aside… Enter to ask, Esc to leave"
			}
			if a.mobileMode {
				return i18n.T("Message jijm…", "给 jijm 发消息…")
			}
			return "Message jijm… Enter to send, Shift+Enter for a new line"
		}).
		OnPaste(a.pasteDraftImage)

	if a.mobileMode {
		// 只用键盘右下角的发送：回车键标成「发送」，按下走下面 Enter 发送。
		in.ReturnKey(ui.ReturnSend)
	}
	in.OnTextKey(func(k ui.TextKey) bool {
		chat := a.active()
		if in.Composing() && k.Mods == 0 {
			switch k.Key {
			case ui.KeyEnter, ui.KeyTab, ui.KeyEscape, ui.KeyUp, ui.KeyDown:
				return true
			}
		}
		if a.pendingPromptKey(chat, k) {
			return true
		}
		if a.composerKey(chat, k) {
			return true
		}
		if k.Key == ui.KeyEscape && k.Mods == 0 && a.handleBtwEscape(chat) {
			return true
		}
		if k.Key == ui.KeyEnter && k.Mods == 0 {
			a.send(k.Text())
			return true
		}
		return false
	})
	in.Style(s.MinHeight(minHeight), s.Grow(1), s.Padding(padY, 0), s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(textSize(textBody, 0)), s.LineHeight(1.5), s.PlaceholderColor(jui.InkTertiaryColor(c.Theme())))
	in.Label("message")
	if !a.mobileMode {
		in.AutoFocus()
	}
	if !a.mobileMode {
		if chat := a.active(); chat != nil {
			focusComposer(in, &chat.composer, draft)
		}
	}

	restore := sel(a, func() bool { return a.chatSearch.restoreComposer || a.chatTerm.restoreComposer })
	ui.Effect(func() {
		if restore.Get() {
			in.Focus()
			a.chatSearch.restoreComposer = false
			a.chatTerm.restoreComposer = false
		}
	})
	a.composerDiscoveryView(a.active(), in, box)
	return in
}

func (a *App) chatRunsFor(chatID string) []Run {
	runs := make([]Run, 0, len(a.runs))
	for _, r := range a.runs {
		if chatID != "" && r.ChatID == chatID {
			runs = append(runs, r)
		}
	}
	return runs
}

func (a *App) runEventMark(r Run, key string) {
	c := ui.Current()
	t := c.Theme()
	color := statusColor(t, r.Status)
	switch r.Status {
	case "working":
		a.spinner(key, color)
	case "blocked":
		ui.Icon(statusIcon(r)).Style(s.FontSize(12), s.TextColor(color)).Tooltip(statusTip(r))
	default:
		ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(color)).Tooltip(statusTip(r))
	}
}

func (a *App) spinner(key string, color s.Color) ui.Element {
	ic := ui.Icon(jui.IconLoader).Style(s.FontSize(13), s.TextColor(color))
	if !ui.Current().Preferences().ReduceMotion {
		turn := ui.Loop(time.Second, ui.Linear)
		ic.Style(s.Rotate(func() float32 { return turn.Get() * 360 }))
	}
	return ic
}

func terminalChip(text string) {
	c := ui.Current()
	t := c.Theme()
	ui.Text(text).Style(s.FontSize(textSize(textCode, -1)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space4, jui.Space4), s.Radius(jui.RadiusXS), s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border), s.SingleLine(true), s.NoShrink(true))
}

func workbenchStopButton(tip string, disabled bool, fn func()) {
	t := ui.Current().Theme()
	b := ui.ButtonBase().Style(
		s.Width(26), s.Height(26), s.Radius(jui.RadiusMD), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Palette.Danger),
		s.Hover(s.Background(t.Danger.Mix(t.Text, 0.15))),
		s.Pressed(s.Scale(0.94)),
		s.Disabled(s.Opacity(0.35)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Pose: true}),
	).Label("stop").Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Icon(jui.IconStop).Style(s.FontSize(12), s.TextColor(s.Palette.Background))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
}

func runStatusLabel(status string) string {
	switch status {
	case "working":
		return "运行中"
	case "blocked":
		return "阻塞"
	case "done":
		return "已完成"
	case "finished":
		return "已结束"
	case "error":
		return "错误"
	case "lost":
		return "已丢失"
	case "removed":
		return "已移除"
	case "unknown", "":
		return "未知"
	default:
		return "未知"
	}
}

func statusKindLabel(kind string) string {
	switch kind {
	case "permission":
		return "需要批准"
	case "question":
		return "需要回答"
	case "auth":
		return "需要登录"
	default:
		return kind
	}
}

func statusTip(r Run) string {
	status := runStatusLabel(r.Status)
	if r.Status != "" {
		status += "（" + r.Status + "）"
	}
	parts := []string{status}
	if r.StatusKind != "" {
		kind := statusKindLabel(r.StatusKind)
		if kind != r.StatusKind {
			kind += "（" + r.StatusKind + "）"
		}
		parts = append(parts, kind)
	}
	if r.StatusMsg != "" {
		parts = append(parts, r.StatusMsg)
	}
	return strings.Join(parts, "\n")
}

func runDetail(r Run) string {
	switch r.Status {
	case "blocked", "error", "lost", "removed":
	default:
		return ""
	}
	if r.StatusMsg != "" {
		return r.StatusMsg
	}
	return r.StatusTitle
}

func statusColor(t *ui.Theme, status string) s.Color {
	switch status {
	case "working":
		return t.Accent
	case "blocked":
		return t.Warning
	case "done":
		return t.TextMuted
	case "error", "lost", "removed":
		return t.Danger
	default:
		return t.TextMuted
	}
}

func machineColor(t *ui.Theme, m Machine) s.Color {
	switch m.State {
	case "connected":
		return t.TextMuted
	case "connecting":
		return t.Warning
	case "needs_login", "unreachable":
		return t.Danger
	default:
		return t.TextMuted
	}
}

func machineUnavailableHint(m Machine) string {
	switch m.State {
	case "connected":
		return ""
	case "connecting":
		return "正在连接该机器"
	case "needs_login":
		return "远端 hc 需要登录；在远端运行 hc login"
	case "unreachable":
		return "无法连接该机器；检查网络和 hc server"
	case "disconnected", "unknown", "":
		if m.Local {
			return "hc 未连接；在终端运行 hc server start"
		}
		return "尚未连接该机器"
	default:
		return ""
	}
}

func machineTip(m Machine) string {
	state := machineStateLabel(m.State)
	if m.State != "" {
		state += "（" + m.State + "）"
	}
	parts := []string{state}
	if m.Host != "" && m.Host != m.Name {
		parts = append(parts, m.Host)
	}
	if m.Version != "" {
		parts = append(parts, m.Version)
	}
	if hint := machineUnavailableHint(m); hint != "" {
		parts = append(parts, hint)
	}
	if m.Why != "" {
		parts = append(parts, m.Why)
	}
	return strings.Join(parts, "\n")
}

func iconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	b := ui.ButtonBase().Style(
		s.Padding(jui.Space4), s.Radius(jui.RadiusSM),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Scale(0.94)),
		s.Disabled(s.Opacity(0.35)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Pose: true}),
	).Label(label).Tooltip(tip).Disabled(disabled).Children(func() {
		ui.Icon(ic).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}
