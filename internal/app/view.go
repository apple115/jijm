package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/model"
)

// View is the window's only view. It speaks in layout and icons: text is
// data (a run's name, an address, a path, terminal output), never prose.
// It draws only; side effects live in hc callbacks and Window.Update.
func (a *App) View(c *ui.Context) {
	a.applyPendingChatRef()
	a.applyPendingChatRefScroll()
	a.viewSerial++
	a.applyTheme(c)
	// Popup menus are the app's own, not the desktop's: every right-click in
	// this window is a row of paper, in the same ink and at the same 32 DIP
	// rhythm as the lists it acts on. A system menu beside the paper UI
	// would be the one surface this design does not own.
	c.SetMenuPresentation(ui.PopoverMenus)
	a.noteRenderedChat()
	// Deletions confirmed earlier leave once their sidecar closed and the
	// row has been visible long enough; this frame must already draw the
	// list without them.
	a.tickDeletingChats(time.Now())
	a.drainNotices(c)
	// Cmd+V normally reaches the focused composer's OnPaste. With the focus
	// elsewhere the Edit menu's Paste is disabled, so a copied picture went
	// nowhere. A window shortcut keeps the command enabled and lands it on
	// the composer; a focused input still takes the command first, so text
	// paste is untouched.
	c.OnShortcut(ui.Cmd, ui.KeyV, a.pasteClipboardImageKey)
	// Cmd+F opens the conversation's find bar, wherever the focus is.
	c.OnShortcut(ui.Cmd, ui.KeyF, a.openChatSearch)
	// Cmd+K opens the sidebar's filter row and hands it the keyboard; Cmd+N
	// starts a conversation in the active chat's project from wherever the
	// focus is. A waiting approval keeps Cmd+N as its deny key. Neither chord
	// is claimed by an editor, a prompt, or the inspector.
	c.OnShortcut(ui.Cmd, ui.KeyK, a.openSidebarSearch)
	// Cmd+, opens Settings, as every Mac app does.
	c.OnShortcut(ui.Cmd, ui.KeyComma, a.openSettings)
	c.OnShortcut(ui.Cmd, ui.KeyN, a.newChatOrDeny)
	// Cmd+T opens a new terminal on the default machine; the terminal page
	// takes the same chord from inside a terminal, as every Command key on
	// macOS goes to the app's shortcuts before the program. Escape is never
	// claimed here, so the terminal's own Escape reaches it.
	c.OnShortcut(ui.Cmd, ui.KeyT, a.newTerminalKey)
	// The older chord keeps working for anyone used to it.
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyN, a.newChat)
	// A waiting prompt gets direct keys, so answering it never requires
	// scrolling the transcript or fighting the composer for Enter.
	a.pendingPromptShortcuts(c)
	// The settings frame is not a modal dialog, so Escape is its one global
	// close chord. An overlay above it owns Escape first.
	if a.settingsOpen {
		c.OnShortcut(0, ui.KeyEscape, a.closeSettingsFromEscape)
	}
	// The archive frame is the other page that replaces the chat area; Escape
	// returns to the conversation.
	if a.archive.open {
		c.OnShortcut(0, ui.KeyEscape, a.closeArchive)
	}
	width, height := c.Size()
	if a.workbenchShell {
		a.workbenchView(c)
	} else if a.sidebarCollapsed {
		a.chatAreaOrFrame(c)
	} else {
		a.constrainSidebar(width)
		ui.Split(c, &a.sidebarWidth, func() { a.sidebar(c) }, func() { a.chatAreaOrFrame(c) }).Fill()
	}
	a.templatesView(c)
	a.botGoalsView(c)
	a.pathPickerView(c)
	a.settingsView(c)
	a.mobilePairingView(c, width, height)
	a.renameView(c)
	a.scheduleView(c)
	a.newBotDialogView(c)
	a.confirmDeleteView(c)
	a.workerSendView(c)
	a.diagramView(c)
	a.imagePreviewView(c)
}

// chatAreaOrFrame is the right side of the split: Settings and the archive
// replace the conversation, everything else is the chat itself. A collapsed
// sidebar hands this side the whole window.
func (a *App) chatAreaOrFrame(c *ui.Context) {
	if a.settingsOpen {
		a.settingsFrame(c)
		return
	}
	if a.archive.open {
		a.archiveFrame(c)
		return
	}
	a.chatArea(c)
}

// toggleSidebar folds the sidebar away, or brings back the width it had.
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

// drainNotices shows queued outcomes once, after the frame that queued
// them. Toasts are the only chrome with sentences: they report a failure.
func (a *App) drainNotices(c *ui.Context) {
	for _, n := range a.notices {
		if n.isErr {
			c.AddToast(ui.Toast{Title: n.text, Type: "error"})
			continue
		}
		c.Toast(n.text)
	}
	a.notices = a.notices[:0]
}

func (a *App) sidebar(c *ui.Context) {
	t := c.Theme()
	// The rows below draw under sidebarAppearance, which replaces Accent with
	// a neutral fill; remember the frame's real accent for status ink.
	a.sidebarAccent = t.Accent
	ui.Themed(c, sidebarAppearance(t)).Fill().BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
		a.windowCell(c)
		a.sidebarTopControls(c)
		// One scroll owns the whole list: BOTS, projects and chats follow each
		// other in normal flow.
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Label("sidebar scroll").Children(func() {
			ui.Column(c).FillWidth().Padding(0, 0, 8, 0).Children(func() {
				a.projectChatsPane(c)
			})
		})
		a.sidebarFooter(c)
	})
}

// windowCell is the sidebar's first row, at the window's top edge: the
// traffic lights float over its left end and the search and new chat buttons
// sit at its right, on the switcher's edge. The whole cell drags the window,
// and it keeps no border, so the sidebar reads as one surface under the title
// bar.
func (a *App) windowCell(c *ui.Context) {
	// Keep clear of the window controls. In full screen they hide and
	// TitleBar is zero; the row then takes the plain inset.
	bar := c.TitleBar()
	left := bar.Left + 10
	if bar == (ui.TitleBar{}) {
		left = 16
	}
	ui.Row(c).Label("window cell").Height(bandHeight).Padding(0, 14, 0, left).
		Shrink(0).AlignItems(ui.Center).Gap(6).DragWindow().Children(func() {
		// The band clears the window controls and nothing else: the app's
		// name lives in the menu bar and the Dock, so the sidebar keeps this
		// row as the drag handle it already is.
		hide := ui.ButtonBase(c).Width(24).Height(24).Radius(6).Center().
			Label("hide sidebar").Tooltip("隐藏侧边栏").Children(func() {
			ui.Icon(c, iconPanelLeft).FontSize(13).TextColor(c.Theme().TextMuted)
		})
		if hide.Hovered() {
			hide.Background(c.Theme().SurfaceHover)
		}
		if hide.Clicked() {
			a.toggleSidebar()
		}
		ui.Spacer(c)
		// Search lives behind this icon; the filter row opens under the band
		// only when asked for, so the sidebar's list keeps the space.
		search := a.sidebarBandButton(c, "sidebar search", "搜索（⌘K）", func() {
			ui.Icon(c, iconSearch).FontSize(13).TextColor(c.Theme().Text)
		})
		if search.Clicked() {
			a.openSidebarSearch()
		}
		// The one always-present way to start a conversation. Cmd+N carries
		// the same action; newChatForProject hands the composer the keyboard
		// once the row exists. The button also anchors the host picker a
		// projectless new chat opens when remote hosts are paired.
		a.newChatButton(c)
	})
}

// sidebarBandButton is one top-band icon button: the artboard's white circle
// with a hairline and a soft shadow, 28 DIP across, sized to the plus.
func (a *App) sidebarBandButton(c *ui.Context, label, tip string, glyph func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(28).Height(28).Radius(999).Center().
		Label(label).Tooltip(tip).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 3, 10, 0, ui.RGBA(31, 30, 28, 0.09))
	b.Children(glyph)
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	return b
}

// sidebarFooter is the design's one 36 DIP row at the bottom edge: 归档 at
// the left and the connection mark at the right. The version and the update
// check live in Settings → About; a found release adds only a quiet hint.
func (a *App) sidebarFooter(c *ui.Context) {
	t := c.Theme()
	narrow := a.sidebarWidth < 100
	footer := ui.Column(c).Label("sidebar footer").FillWidth().Shrink(0).
		BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border)
	footer.Children(func() {
		ui.Row(c).Label("sidebar footer row").FillWidth().Height(36).Padding(0, 14).
			Gap(8).AlignItems(ui.Center).Children(func() {
			a.archivePane(c)
			ui.Spacer(c)
			if !narrow {
				a.sidebarSettingsEntry(c)
				a.connDot(c)
			}
			if a.updateCheck.available != "" {
				a.sidebarUpdateHint(c)
			}
		})
	})
}

// sidebarSettingsEntry is the footer's way into Settings: the gear and the
// word at the default width, the gear alone when the sidebar is squeezed,
// and the chord it answers to in the tooltip.
func (a *App) sidebarSettingsEntry(c *ui.Context) {
	t := c.Theme()
	b := ui.ButtonBase(c).Height(24).Radius(6).Padding(0, 6).Gap(5).
		Label("sidebar settings").Tooltip("设置（⌘,）").Children(func() {
		ui.Icon(c, iconGear).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		if a.sidebarWidth >= 180 {
			ui.Text(c, "设置").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, "⌘,").Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(inkTertiaryColor(t)).SingleLine()
		}
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openSettings()
	}
}

// connDot is the footer's connection mark: the same state the old plug row
// carried, in the one quiet glyph beside the version. A hint is one click
// (or one hover) away.
func (a *App) connDot(c *ui.Context) ui.Element {
	t := c.Theme()
	label, color, hint := a.connStatus(t)
	tip := label
	if hint != "" {
		tip += "\n" + hint
	}
	b := ui.ButtonBase(c).Width(16).Height(16).Radius(4).Center().
		Label("hc status").Tooltip(tip)
	b.Children(func() {
		if a.connConnecting() {
			a.spinner(c, "conn", color)
		} else if a.conn.Connected() {
			ui.Icon(c, sbPlugIcon.rest).FontSize(11).TextColor(color)
		} else {
			ui.Icon(c, sbPlugOffIcon.rest).FontSize(11).TextColor(color)
		}
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && hint != "" {
		a.notify(label+"："+hint, true)
	}
	return b
}

func (a *App) connStatus(t *ui.Theme) (label string, color ui.Color, hint string) {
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

func (a *App) chatArea(c *ui.Context) {
	// A fold that closed from its footer or Escape asks the list to keep
	// its place for the frame its rows change. A list already at its end
	// still clamps to the shrinking content across the close animation,
	// so mygo's hold cannot stop the whole glide; it spares the first frame.
	if a.holdChatList {
		a.chatList.HoldPlace()
		a.holdChatList = false
	}
	// The question cards below re-mark this frame when a free-text field
	// holds the keyboard under an input method. Shortcuts read the last
	// frame's answer, so it must start clear.
	if chat := a.active(); chat != nil {
		chat.composer.questionComposing = false
	}
	ui.Row(c).FillWidth().FillHeight().Children(func() {
		if a.terminalPageOpen() {
			// The selected terminal owns the whole column, like the bot page
			// owns the conversation: no chat header, no inspector.
			a.terminalPageView(c)
			return
		}
		// The chat and the tool pane start at the window's top edge: each
		// column draws its own 36 DIP header, so the three top rows line up.
		ui.Column(c).Label("chat pane").Grow(1).MinWidth(0).FillHeight().Clip().Children(func() {
			a.chatHeader(c)
			a.chatColumnContent(c)
		})
		// The inspector is a real column beside the conversation.
		if a.git.open {
			a.inspectorDivider(c)
			a.inspectorColumn(c)
		}
	})
	a.newWorkerView(c)
}

// chatColumnContent is the conversation, unless the bot page's Memory page is
// open. The project board is no longer a left column: it lives in the
// inspector column, so the conversation keeps the page's width.
func (a *App) chatColumnContent(c *ui.Context) {
	if chat := a.activeBotChat(); chat != nil {
		if a.botMemoryVisible(chat) {
			// The rail stays at the page's corner: a board row is still one
			// click away while the memory page is open.
			ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Label("bot memory column").Grow(1).MinWidth(0).FillHeight().
					Children(func() { a.botMemorySubview(c) })
				a.toolRail(c)
			})
			return
		}
		// The conversation keeps the page's width; the board is in the
		// inspector column. The label stays for the tests and for the one
		// page identity the header names.
		ui.Column(c).Label("bot conversation").FillWidth().Grow(1).MinHeight(0).Children(func() {
			a.conversationColumn(c)
		})
		return
	}
	a.conversationColumn(c)
}

// conversationColumn is everything below the header for one chat: the thread
// with its tool rail, the pending and outbox strips, the worker line and the
// composer. The normal chat path and the bot page share it, so the bot's
// conversation cannot drift from any other.
func (a *App) conversationColumn(c *ui.Context) {
	// Archiving the last visible chat leaves no conversation. The window
	// says so rather than reviving the hidden chat or its messages.
	if a.active() == nil {
		chatEmptyState(c, "没有可显示的对话")
		return
	}
	// The bot page keeps the same list, rail and strips, but its rows are a
	// person-to-person chat: aligned bubbles with a sender rhythm, and
	// machine output centered between them. Every other chat keeps the
	// shared transcript.
	bot := a.activeBotChat() != nil
	ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Label("chat thread").Grow(1).MinWidth(0).FillHeight().Children(func() {
			// Rows and keys are one memoized pass (chat_rows.go), reused
			// until the active chat's items change, and the keys belong to
			// this frame: the List asks Key again while it lays out and
			// while it looks for its anchor, and those lookups must see
			// the rows drawn here, not a later chat event's.
			rows, keys := a.activeChatRowsAndKeys()
			anchors := a.chatNavigationAnchors(rows)
			a.chatList.Key = func(i int) any { return keys[i] }
			if a.chatSearch.open {
				a.chatSearchBar(c, rows)
			}
			if len(rows) == 0 {
				// The empty state is not a list child: a List's children
				// start under its rows, so the guidance would hang from the
				// top of the pane. A filling wrapper centers it in the space
				// the conversation will occupy.
				chatEmptyState(c, "输入消息开始，或用 / 查看命令")
			} else {
				messages := ui.List(c.Key("chat-messages:"+a.activeChatID), &a.chatList, len(rows), func(i int) {
					if bot {
						a.botTranscriptRow(c, rows, i)
						return
					}
					ui.Column(c).FillWidth().Children(func() {
						row := rows[i]
						if len(row.tools) > 0 {
							a.toolGroup(c, row)
							return
						}
						item := row.item
						switch item.Kind {
						case ChatUser:
							a.userMessage(c, item)
						case ChatAssistant:
							a.assistantMessage(c, item)
						case ChatTool:
							a.toolMessage(c, item)
						case ChatNotice:
							a.noticeMessage(c, item)
						case ChatPermission:
							a.permissionMessage(c, item)
						case ChatRun:
							if r, ok := a.runByID(item.RunID); ok {
								a.runCard(c, r)
							}
						}
					})
				}).Label("chat messages").Grow(1).FillWidth().
					Padding(14, a.chatMessagesRightPadding(), 8, chatMessagePadding)
				if bot && a.workbenchShell {
					messages.Padding(14, 28, 8, 28)
				}
				if bot {
					// The bot row carries its own sender rhythm below the
					// bubble, so the list itself adds no gap.
					messages.Gap(0)
				} else {
					messages.Gap(chatMessageGap)
				}
				messages.Children(func() {
					a.chatNavigationView(c, anchors)
				})
				// Escape belongs to the transcript while the focus is in
				// it. Scoping it here, rather than to the window, leaves a
				// text field elsewhere its own Escape handling.
				messages.OnShortcut(0, ui.KeyEscape, func() { a.collapseLastToolFold(c) })
			}
		})
		if !a.workbenchShell {
			a.toolRail(c)
		}
	})
	a.pendingPromptStrip(c)
	a.outboxStrip(c)
	a.workerCountLine(c)
	if !bot {
		a.chatBtwCard(c)
	}
	if bot {
		a.botLaunchRow(c, a.active())
		a.botComposer(c)
	} else {
		a.composer(c)
	}
}

// chatEmptyState centers the one line a conversation says when it has
// nothing to draw. Only the sentence differs: an empty chat invites a
// message, a window with no visible chat states that there is none.
func chatEmptyState(c *ui.Context, hint string) {
	ui.Column(c).Label("chat messages").Grow(1).FillWidth().MinHeight(0).
		Center().Gap(10).Children(func() {
		ui.Icon(c, iconChat).FontSize(28).TextColor(c.Theme().TextMuted).Label("empty chat")
		ui.Text(c, hint).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted)
	})
}

// chatHeader is the chat pane's one 36 DIP row: the orchestrator's state,
// the active chat, its attention dot, and the actions that belong to the
// column. The pane's top edge is the window's top edge, so this row lines
// up with the sidebar's window cell and the tool pane's own header.
func (a *App) chatHeader(c *ui.Context) {
	t := c.Theme()
	chat := a.active()
	restartDisabled := chat == nil || a.runCtx == nil || a.stopping
	restartTip, restartHint := "重启编排器", ""
	var restartState remoteChatRestartState
	if a.chatIsRemote(chat) {
		restartTip = "重启远端编排器"
		restartState = a.remoteChatRestartTarget(chat).state
		if restartState != remoteChatRestartReady {
			restartDisabled = true
			restartHint = restartState.hint(a.restartHostName(chat))
			restartTip += "：" + restartHint
		}
	} else if a.orch != nil {
		restartTip = "强制重启编排器"
	}
	leftPad := float32(14)
	if a.sidebarCollapsed {
		// The header now owns the window's left edge; clear the controls.
		bar := c.TitleBar()
		leftPad = bar.Left + 10
		if bar == (ui.TitleBar{}) {
			leftPad = 16
		}
	}
	headerHeight := chatHeaderHeight
	if a.workbenchShell {
		if chat != nil && (ChatRoleOf(chat.meta) == ChatRoleBot) {
			headerHeight = 52
		} else {
			headerHeight = 44
		}
	}
	ui.Row(c).Label("chat header").Height(headerHeight).Shrink(0).FillWidth().
		Gap(8).Padding(0, 14, 0, leftPad).AlignItems(ui.Center).Background(t.Background).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).DragWindow().Children(func() {
		if a.sidebarCollapsed {
			show := ui.ButtonBase(c).Width(24).Height(24).Radius(6).Center().
				Label("show sidebar").Tooltip("显示侧边栏").Children(func() {
				ui.Icon(c, iconPanelLeft).FontSize(13).TextColor(t.TextMuted)
			})
			if show.Hovered() {
				show.Background(t.SurfaceHover)
			}
			if show.Clicked() {
				a.toggleSidebar()
			}
		}
		if !a.workbenchShell {
			a.orchIcon(c)
		}
		if chat != nil && ChatRoleOf(chat.meta) == ChatRoleBot {
			// The bot page names the bot and its project instead of repeating
			// the chat title, and carries its two page pills; its Memory page
			// swaps the same row for its own header.
			a.botChatHeaderContent(c, chat)
		} else if chat != nil {
			if attention, tip := a.chatAttention(chat); attention {
				ui.Icon(c, iconDot).FontSize(6).TextColor(t.Danger).
					Label("chat needs attention").Tooltip(tip).Shrink(0)
			}
			title := sidebarChatTitle(chat.meta.Title)
			ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).
				SingleLine().Shrink(1).MaxWidth(230).Tooltip(title)
			if chatArchived(chat) {
				ui.Text(c, "已归档").FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
					SingleLine().Shrink(0).Tooltip("该对话已归档，可在「归档」中恢复")
			}
			ui.Spacer(c)
		} else {
			ui.Spacer(c)
		}
		inspectorColor := t.TextMuted
		if a.git.open {
			inspectorColor = t.Accent
		}
		// The inspector also holds the Browser, which needs no hc; Git and
		// Files show their own error or empty state when it is absent.
		if !a.workbenchShell {
			iconButtonTinted(c, iconPanelRight, "toggle inspector", "右侧检查器", inspectorColor,
				false, a.toggleGitPanel)
			iconButton(c, iconRefresh, "restart orchestrator", restartTip, restartDisabled, a.forceRestartOrchestrator)
			iconButton(c, iconGear, "settings", "设置", false, a.openSettings)
			iconButton(c, iconPlus, "new worker", "新建 worker", a.hc == nil, a.openNewWorker)
		} else if chat == nil || ChatRoleOf(chat.meta) != ChatRoleBot {
			iconButton(c, iconSearch, "chat search", "搜索对话", false, a.openChatSearch)
			iconButton(c, iconGear, "settings", "设置", false, a.openSettings)
			iconButton(c, iconPlus, "new chat", "新建会话", false, a.newChat)
		}
	})
	if restartHint != "" {
		a.chatRestartHint(c, chat, restartState, restartHint)
	}
}

// chatAttention reports whether a chat waits on a person, and the one line
// the red dot's tooltip carries. It is the same answer the sidebar row's
// leading dot and the chat header use.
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
	}
	if tip, lost := chatOrchAlert(chat); lost {
		return true, tip
	}
	if activity == chatRowBlocked {
		if tip := runDetail(run); tip != "" {
			return true, tip
		}
		return true, "worker 被阻塞"
	}
	return false, ""
}

// composerMetaDot is the quiet separator in the composer's one meta line.
func composerMetaDot(c *ui.Context) {
	ui.Text(c, "·").FontSize(textSize(textInterface, -2)).TextColor(inkTertiaryColor(c.Theme())).SingleLine().Shrink(0)
}

// composerHostLabel names where the active chat runs for the composer's
// right edge. A chat with no remote binding is this machine.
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

// assistantMessage renders replies as Markdown and folds compaction drafts.
// Pictures the reply names are drawn under the text as bounded thumbnails
// (chat_images.go).
func (a *App) assistantMessage(c *ui.Context, item ChatItem) {
	if isContextSummary(item.Text, a.itemStreaming(item)) {
		machineGuide(c, func() { a.contextSummaryRow(c, item) })
		return
	}
	origin := a.messageFileOrigin(item)
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		a.chatMarkdownForAssistantItem(c, item, origin)
		a.assistantFileRows(c, item)
		a.assistantLinkRows(c, item)
		a.assistantImages(c, item, origin)
	})
}

// machineGuide places a machine event behind the transcript's light left
// rule. Tool calls, failures and worker events are log output: they stay
// subordinate to the person's prose.
func machineGuide(c *ui.Context, fn func()) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(1, 0, 1, chatGuideInset).
		BorderWidth(0, 0, 0, chatGuideWidth).BorderColor(chatGuideColor(t)).
		Children(fn)
}

// toolFoldKind names the transcript row owning a fold.
type toolFoldKind uint8

const (
	toolFoldGroup toolFoldKind = iota + 1
	toolFoldLone
	toolFoldFailure
	toolFoldSummary
)

// toolFoldRef is the fold Escape closes: its row state key and the kind of
// row that owns it.
type toolFoldRef struct {
	key  string
	kind toolFoldKind
}

// toolFoldChanged stores a header's toggle and remembers the fold it just
// opened, so Escape can close the one the person chose last.
func (a *App) toolFoldChanged(key string, kind toolFoldKind, open bool) {
	a.toolGroups[key] = open
	if open {
		a.lastToolFold = toolFoldRef{key: key, kind: kind}
		return
	}
	if a.lastToolFold.key == key {
		a.lastToolFold = toolFoldRef{}
	}
}

// closeToolFold closes key from a footer or Escape, clears the remembered
// fold, and asks the list to keep its place while the panel disappears.
func (a *App) closeToolFold(key string) {
	a.toolGroups[key] = false
	if a.lastToolFold.key == key {
		a.lastToolFold = toolFoldRef{}
	}
	a.holdChatList = true
}

// forgetToolFold drops one key with the rows that owned it.
func (a *App) forgetToolFold(key string) {
	delete(a.toolGroups, key)
	if a.lastToolFold.key == key {
		a.lastToolFold = toolFoldRef{}
	}
}

// collapseLastToolFold is the transcript's Escape action. A text field
// keeps Escape for itself, and a fold already closed is a no-op rather
// than a stale key acting on another row.
func (a *App) collapseLastToolFold(c *ui.Context) {
	if c.FocusTakesText() {
		return
	}
	ref := a.lastToolFold
	if ref.key == "" || ref.kind == 0 || !a.toolGroups[ref.key] {
		return
	}
	a.closeToolFold(ref.key)
}

// toolFoldFooterLabel names the quiet close row for assistive technology
// and tests, using the kind of fold it ends.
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
	}
	return "collapse " + name + " " + key
}

// toolFoldFooter is the one quiet way out at the end of an open fold. It
// repeats the header's action where the person has finished reading, and
// its full row is the click target.
func (a *App) toolFoldFooter(c *ui.Context, key string, kind toolFoldKind) {
	t := c.Theme()
	b := ui.ButtonBase(c).FillWidth().Gap(5).Padding(4, 4).Radius(4).
		Label(toolFoldFooterLabel(key, kind)).Tooltip("收起")
	b.Children(func() {
		ui.Icon(c, iconUp).FontSize(10).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, "收起").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.closeToolFold(key)
	}
}

// toolMessage is one tool call as a single quiet line. The command, raw
// input and result wait behind the disclosure; only a failure is tinted.
func (a *App) toolMessage(c *ui.Context, item ChatItem) {
	machineGuide(c, func() {
		a.toolMessageBody(c, item, textSize(textCode, 0))
	})
}

// toolMessageBody is the lone call without its transcript guide, so the
// bot page can place the same row in its centered system capsule.
func (a *App) toolMessageBody(c *ui.Context, item ChatItem, lineSize float32) {
	if item.ToolDone && !item.ToolOK {
		a.toolFailureRow(c, item.ID, []ChatItem{item}, "tool failure "+item.ID)
		return
	}
	a.toolFoldRow(c, item, lineSize)
}

// toolFoldRow is a successful, running or unknown lone call folded to one
// line. Success draws no status glyph at all: quiet is the success signal.
func (a *App) toolFoldRow(c *ui.Context, item ChatItem, lineSize float32) {
	t := c.Theme()
	key := item.ID
	open := a.toolGroups[key]
	line := chatToolRowFoldLine(item)
	tip := "点击查看完整命令与输出"
	if open {
		tip = "点击收起"
	}
	parts := ui.CollapsibleBase(c.Key("tool:"+key), &open)
	parts.Trigger.FillWidth().Gap(6).Padding(1, 0).AlignItems(ui.Center).
		Label("tool row " + line).Tooltip(tip).Children(func() {
		ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted).Shrink(0).
			Rotate(chatDisclosureAngle(open)).Label("tool row disclosure")
		live := a.liveToolID() == item.ID
		switch {
		case !item.ToolDone && (item.ToolUnknown || !live):
			ui.Icon(c, iconDot).FontSize(6).TextColor(t.TextMuted).Tooltip("状态未知")
		case !item.ToolDone:
			a.spinner(c, "tool:"+item.ID, t.TextMuted)
		}
		ui.Text(c, line).FontSize(lineSize).Font("monospace").
			TextColor(t.TextMuted).SingleLine().Grow(1)
	})
	if parts.Trigger.Changed() {
		a.toolFoldChanged(key, toolFoldLone, open)
	}
	parts.Panel(func() {
		ui.Column(c).Gap(6).Padding(4, 0, 2, 0).Children(func() {
			a.toolDetail(c, item)
			a.toolFoldFooter(c, key, toolFoldLone)
		})
	})
	// A picture the call named stays under the folded line: output, not
	// protocol detail, so it is visible without opening the row.
	a.toolImage(c, item)
}

// toolGroup folds a run of consecutive tool calls into one line: the last
// call's verb and target, the step count and the run's duration. A run
// with a failure becomes the one tinted card, never a check beside a count.
func (a *App) toolGroup(c *ui.Context, row chatRow) {
	machineGuide(c, func() {
		a.toolGroupBody(c, row, textSize(textCode, 0))
	})
}

// toolGroupBody is the folded run without its transcript guide, shared by
// the normal transcript and the bot page's centered system row.
func (a *App) toolGroupBody(c *ui.Context, row chatRow, lineSize float32) {
	tools := row.tools
	t := c.Theme()
	key := tools[0].ID
	running, failed, unknown := chatToolGroupCounts(tools)
	if failed > 0 {
		a.toolFailureRow(c, key, tools, "tool group failure "+key)
		return
	}
	open := a.toolGroups[key]
	line := chatToolGroupFoldLine(tools)
	tip := "点击查看全部调用"
	if open {
		tip = "点击收起"
	}
	parts := ui.CollapsibleBase(c.Key("tools:"+key), &open)
	parts.Trigger.FillWidth().Gap(6).Padding(1, 0).AlignItems(ui.Center).
		Label("tool group " + line).Tooltip(tip).Children(func() {
		// The one disclosure glyph turns rather than swapping, so the
		// header reads the same open and closed.
		ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted).Shrink(0).
			Rotate(chatDisclosureAngle(open)).Label("tool group disclosure")
		last := tools[len(tools)-1]
		live := a.liveToolID() == last.ID
		switch {
		case live && !last.ToolDone && !last.ToolUnknown:
			a.spinner(c, "tools:"+key, t.TextMuted)
		case running > 0 || unknown > 0:
			ui.Icon(c, iconDot).FontSize(6).TextColor(t.TextMuted).Tooltip("状态未知")
		}
		ui.Text(c, line).FontSize(lineSize).Font("monospace").
			TextColor(t.TextMuted).SingleLine().Grow(1)
	})
	if parts.Trigger.Changed() {
		a.toolFoldChanged(key, toolFoldGroup, open)
	}
	parts.Panel(func() {
		ui.Column(c).Gap(10).Padding(4, 0, 2, 0).Children(func() {
			for _, tool := range tools {
				a.toolDetail(c, tool)
				a.toolImage(c, tool)
			}
			a.toolFoldFooter(c, key, toolFoldGroup)
		})
	})
}

// toolFailureRow is the only tinted container in the transcript: a soft red
// card with a red dot and the failure count. The command and age give it
// context; the full run stays one click away.
func (a *App) toolFailureRow(c *ui.Context, key string, tools []ChatItem, label string) {
	t := c.Theme()
	open := a.toolGroups[key]
	_, failed, _ := chatToolGroupCounts(tools)
	line := chatToolFailureLine(tools)
	at := chatToolFailureTime(tools)
	tip := chatToolGroupFailureTip(tools)
	if tip == "" {
		tip = "调用失败"
	}
	tip += "\n点击查看完整命令与输出"
	parts := ui.CollapsibleBase(c.Key("failure:"+key), &open)
	parts.Trigger.FillWidth().Gap(8).Padding(8, 11).Radius(8).AlignItems(ui.Center).
		Background(chatFailureSurface(t)).Label(label).Tooltip(tip).Children(func() {
		ui.Icon(c, iconDot).FontSize(6).TextColor(t.Danger).Shrink(0)
		ui.Text(c, chatToolGroupFailureLabel(failed)).FontSize(textSize(textInterface, 0)).FontWeight(500).
			TextColor(t.Danger).SingleLine().Shrink(0)
		if line != "" {
			ui.Text(c, line).FontSize(textSize(textCode, -1)).Font("monospace").TextColor(t.TextMuted).
				SingleLine().Grow(1)
		} else {
			ui.Spacer(c)
		}
		if !at.IsZero() {
			ui.Text(c, chatHeaderAge(at, time.Now())).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
				SingleLine().Shrink(0).Tooltip(chatAgeTip(at))
		}
	})
	if parts.Trigger.Changed() {
		a.toolFoldChanged(key, toolFoldFailure, open)
	}
	parts.Panel(func() {
		ui.Column(c).Gap(10).Padding(6, 0, 2, 0).Children(func() {
			for _, tool := range tools {
				a.toolDetail(c, tool)
				a.toolImage(c, tool)
			}
			a.toolFoldFooter(c, key, toolFoldFailure)
		})
	})
}

// toolDetail is a call's expanded body: its state, full command or raw
// input, and shortened result. None of it is on the collapsed line; a
// picture or file chips the call produced stay outside, under the row.
func (a *App) toolDetail(c *ui.Context, item ChatItem) {
	t := c.Theme()
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, chatToolVerbName(item)).FontSize(textSize(textCode, -1)).Font("monospace").
				TextColor(t.TextMuted).SingleLine().Shrink(0)
			if state := chatToolStateLabel(item, a.liveToolID() == item.ID); state != "" {
				ui.Icon(c, iconDot).FontSize(5).TextColor(chatToolStateColor(t, item))
				ui.Text(c, state).FontSize(textSize(textInterface, -1)).TextColor(chatToolStateColor(t, item)).SingleLine()
			}
		})
		if strings.EqualFold(item.ToolName, "Bash") {
			if command := strings.TrimSpace(chatToolCommand(item)); command != "" {
				ui.Text(c, command).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.Text).Selectable()
			}
		} else if raw := chatToolRawInput(item); raw != "" {
			ui.Text(c, raw).FontSize(textSize(textCode, -1)).Font("monospace").TextColor(t.TextMuted).
				MaxLines(10).Selectable()
		} else if detail := strings.TrimSpace(item.ToolDetail); detail != "" {
			ui.Text(c, detail).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.Text).Selectable()
		}
		if summary := strings.TrimSpace(item.ToolSummary); summary != "" {
			ui.Text(c, summary).FontSize(textSize(textCode, -1)).Font("monospace").TextColor(t.TextMuted).
				MaxLines(8).Selectable()
		}
		if (item.ToolName == "mcp__jijm_ssh__query_logs" || item.ToolName == "mcp__jijm_ssh__docker_ps" || item.ToolName == "mcp__jijm_ssh__docker_logs") && item.ToolDone {
			sshResourceButton(c, "查看 SSH 操作记录", "open SSH operation record", func() { a.showSSHOperation(item) })
		}
	})
}

// noticeMessage is the rare system sentence: an error or a notice the
// person should see. It stays a row in the conversation, not a transient
// toast, because it explains why the chat stopped.
func (a *App) noticeMessage(c *ui.Context, item ChatItem) {
	t := c.Theme()
	color := t.TextMuted
	if item.IsErr {
		color = t.Danger
	}
	ui.Row(c).Gap(6).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(11).TextColor(color)
		ui.Text(c, item.Text).FontSize(textSize(textInterface, 0)).TextColor(color).
			Selectable().MaxWidth(640)
		if item.IsErr {
			return
		}
		switch item.Action {
		case chatActionNewSession:
			iconButton(c, iconPlus, "new session", "开始新会话（清除旧会话 id）",
				false, a.startNewSession)
		case chatActionOpenLog:
			iconButton(c, iconFolder, "open logs", "打开 sidecar 日志",
				false, a.openOrchestratorLog)
		}
	})
}

// userMessage is a turn divider: the person's words start a full-width
// section under a hairline, with the turn's one timestamp on the right.
// There is no bubble; pictures, a host state and the resend control stay
// below the divider. A raw parked-wait turn is a worker event, not a
// person's message, and renders as such.
func (a *App) userMessage(c *ui.Context, item ChatItem) {
	if ev, ok := chatParkedEventOf(item.Text); ok {
		a.parkedEventRow(c, item, ev)
		return
	}
	if isContextSummary(item.Text, false) {
		machineGuide(c, func() { a.contextSummaryRow(c, item) })
		return
	}
	t := c.Theme()
	if a.workbenchShell {
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			ui.Column(c).AlignItems(ui.End).MaxWidth(600).Gap(3).Children(func() {
				row := ui.Row(c).MinHeight(36).Radius(10).Label("user turn").
					Background(inspectorSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
					Gap(12).Padding(8, 11).AlignItems(ui.Center)
				row.Children(func() {
					if item.Text != "" {
						ui.Text(c, item.Text).Font(a.fontFamily(fontBody)).FontSize(textSize(textBody, 0)).
							FontWeight(400).Selectable().TextColor(t.Text).Shrink(1).MinWidth(0)
					}
					ui.Spacer(c)
					if age := chatHeaderAge(item.Time, time.Now()); age != "" {
						ui.Text(c, age).Font("monospace").FontSize(textSize(textCode, -1)).
							TextColor(inkTertiaryColor(t)).SingleLine().
							Shrink(0).Tooltip(chatAgeTip(item.Time))
					}
				})
				if len(item.Images) > 0 {
					ui.ScrollHorizontal(c).Gap(6).Padding(8, 0, 0, 0).Children(func() {
						for i := range item.Images {
							img := &item.Images[i]
							a.messageImageThumb(c, img).Tooltip(img.Name)
						}
					})
				}
				a.userMessageStateRows(c, item, ui.End)
			})
		})
		return
	}
	ui.Column(c).FillWidth().Children(func() {
		// The person's turn is a card of washi laid on the page: the column's
		// width, 36 DIP tall, 8 DIP corners, the words in the body ink and the
		// turn's one age inside it at the right. It is the only filled
		// surface in the transcript, which is what makes a person's turn
		// findable while scrolling.
		ui.Row(c).FillWidth().MinHeight(36).Radius(8).Label("user turn").
			Background(t.Surface).Gap(12).Padding(8, 14).AlignItems(ui.Center).
			Children(func() {
				if item.Text != "" {
					ui.Text(c, item.Text).Font(a.fontFamily(fontBody)).FontSize(textSize(textBody, 0)).
						FontWeight(500).Selectable().TextColor(t.Text).Shrink(1).MinWidth(0)
				}
				ui.Spacer(c)
				if age := chatHeaderAge(item.Time, time.Now()); age != "" {
					ui.Text(c, age).Font("monospace").FontSize(textSize(textCode, -1)).
						TextColor(inkTertiaryColor(t)).SingleLine().
						Shrink(0).Tooltip(chatAgeTip(item.Time))
				}
			})
		if len(item.Images) > 0 {
			ui.ScrollHorizontal(c).FillWidth().Gap(6).Padding(8, 0, 0, 0).Children(func() {
				for i := range item.Images {
					img := &item.Images[i]
					a.messageImageThumb(c, img).Tooltip(img.Name)
				}
			})
		}
		a.userMessageStateRows(c, item, ui.Start)
	})
}

// userMessageStateRows draws a person's delivery marks under the message:
// the host execution state with its one retry, and the undelivered mark
// with its resend. The bot page passes End so the marks sit under the
// right-aligned bubble; every other chat keeps them at the divider's edge.
func (a *App) userMessageStateRows(c *ui.Context, item ChatItem, align ui.Align) {
	t := c.Theme()
	if label, tip := a.userMessageExecLabel(item); label != "" {
		// A remote chat's row state is the host's execution state: compact
		// and muted, with the failure detail in the tooltip. A failed or
		// interrupted row also carries the one retry action, which writes
		// item.retry for the host to consume.
		health := a.remoteChatHealth()
		retryable := a.chatIsRemote(a.active()) && chatUserRetryable(item)
		if retryable {
			if health.Online() {
				tip += "\n重试：让 host 重新执行这条消息"
			} else {
				tip += "\n" + chatUserRetryBlockedTip(health)
			}
		}
		stateRow := ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(6, 0, 0, 0).
			Label("message state " + item.ID)
		if align == ui.End {
			stateRow.Justify(ui.End)
		}
		stateRow.Tooltip(tip)
		stateRow.Children(func() {
			ui.Text(c, label).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
			if retryable {
				retry := ui.ButtonBase(c.Key("retry message "+item.ID)).KeepFocus().
					Padding(1, 6).Radius(4).Label("retry message").
					Tooltip("重试这条消息：host 会重新执行同一项，不会复制")
				retry.BorderWidth(0.5).BorderColor(t.Border).Shrink(0)
				retry.Children(func() {
					ui.Text(c, "重试").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
				})
				if retry.Hovered() {
					retry.Background(t.SurfaceHover)
				}
				if retry.Clicked() {
					a.retryRemoteUserItem(a.active(), item)
				}
			}
		})
	}
	if item.Undelivered {
		// The row stays so the message is not lost; the mark says the
		// sidecar never accepted this turn, and the action sends the same
		// text and pictures again.
		row := ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(6, 0, 0, 0)
		if align == ui.End {
			row.Justify(ui.End)
		}
		row.Children(func() {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
				Label("undelivered message")
			ui.Text(c, "未送达").FontSize(textSize(textInterface, 0)).TextColor(t.Warning).
				Tooltip("未被编排器接收，可重发")
			resend := ui.ButtonBase(c.Key("resend "+item.ID)).KeepFocus().
				Padding(2, 6).Radius(4).Label("resend message").
				Tooltip("重新发送这条消息及其图片")
			resend.Children(func() { ui.Text(c, "重发").FontSize(textSize(textInterface, 0)).TextColor(t.Accent) })
			if resend.Hovered() {
				resend.Background(t.SurfaceHover)
			}
			if resend.Clicked() {
				a.resendUndelivered(a.active(), item)
			}
		})
	}
}

// parkedEventRow is a worker wake in the transcript's words: a state dot,
// the worker's name, its state and the one relative time. The raw protocol
// turn stays in the tooltip.
func (a *App) parkedEventRow(c *ui.Context, item ChatItem, ev chatParkedEvent) {
	machineGuide(c, func() {
		a.parkedEventRowBody(c, item, ev, textSize(textInterface, 0))
	})
}

// parkedEventRowBody is the worker event without the transcript guide, for
// the bot page's centered system capsule.
func (a *App) parkedEventRowBody(c *ui.Context, item ChatItem, ev chatParkedEvent, nameSize float32) {
	t := c.Theme()
	color := chatParkedEventColor(t, ev)
	ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Padding(2, 0).
		Label("worker event " + ev.Name).Tooltip(ev.Raw).Children(func() {
		ui.Icon(c, iconDot).FontSize(6).TextColor(color).Shrink(0)
		ui.Text(c, ev.Name).FontSize(nameSize).TextColor(t.TextMuted).SingleLine().Shrink(0)
		meta := ev.State
		if age := chatHeaderAge(item.Time, time.Now()); age != "" {
			if meta != "" {
				meta += " · "
			}
			meta += age
		}
		if meta != "" {
			ui.Text(c, meta).FontSize(textSize(textInterface, -1)).TextColor(color).SingleLine().Grow(1)
		} else {
			ui.Spacer(c)
		}
	})
}

// runCard is the inline card for one run. It updates in place as status
// events arrive rather than appending a message per event
// (docs/architecture.md 10.1). The card is machine output, so it hangs
// behind the transcript's guide line.
func (a *App) runCard(c *ui.Context, r Run) {
	machineGuide(c, func() { a.runCardBody(c, r) })
}

func (a *App) runCardBody(c *ui.Context, r Run) {
	t := c.Theme()
	open := a.openCards[r.ID]
	if open == nil {
		closed := false
		open = &closed
		a.openCards[r.ID] = open
	}

	// A blocked run is waiting for a person and keeps a raised, neutral
	// surface. A failed run is the one tinted container: a soft red card. A
	// lost or removed worker is a failure too and keeps its status message.
	blocked := r.Status == "blocked"
	failed := r.Status == "error" || r.Status == "lost" || r.Status == "removed"
	attention := blocked || failed
	card := ui.Column(c)
	if failed {
		card.Padding(8, 10).Radius(10).Gap(2).Background(chatFailureSurface(t))
	} else if blocked {
		card.Padding(8, 10).Radius(10).Gap(2).
			Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border)
	} else {
		card.Padding(6, 0).Gap(2).
			BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border)
	}
	card.Children(func() {
		parts := ui.CollapsibleBase(c.Key("card:"+r.ID), open)
		parts.Trigger.Gap(8).Label("run card " + r.Title()).Children(func() {
			a.runEventMark(c, r, "card:"+r.ID)
			title := ui.Text(c, r.Title()).SingleLine().Grow(1)
			if attention {
				title.FontSize(textSize(textInterface, 1)).FontWeight(600)
			} else {
				title.FontSize(textSize(textInterface, 0))
			}
			ui.Text(c, chatRunStateLabel(r)).FontSize(textSize(textInterface, -1)).
				TextColor(statusColor(t, r.Status)).SingleLine().Shrink(0)
			ui.Spacer(c)
			runAgeLabel(c, r, time.Now())
			if p, mismatch := a.projectMismatch(r); mismatch {
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
					Tooltip("不属于项目 " + p.Name)
			}
			if r.Terminal != "" {
				terminalChip(c, r.Terminal)
			}
		})
		if parts.Trigger.Changed() {
			a.selectRun(r.ID)
			delete(a.readKeys, r.ID)
			if *open {
				a.readLater(r.Terminal, readLines(r))
			}
		}
		// Closed, the attention card keeps the reason and the path in view;
		// open, runFacts already draws both.
		if attention && !*open {
			if r.Cwd != "" {
				ui.Row(c).Gap(6).Children(func() {
					ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted)
					ui.Text(c, r.Cwd).FontSize(textSize(textCode, 0)).Font("monospace").
						TextColor(t.TextMuted).SingleLine()
				})
			}
			if detail := runDetail(r); detail != "" {
				ui.Text(c, detail).FontSize(textSize(textInterface, 0)).TextColor(statusColor(t, r.Status))
			}
		}
		parts.Panel(func() {
			ui.Column(c).Gap(2).Children(func() {
				a.runFacts(c, r)
				a.outputPane(c, r)
				a.runActions(c, r)
			})
		})
	})
}

// runFacts is the card's metadata as glyph + value rows, never a sentence.
func (a *App) runFacts(c *ui.Context, r Run) {
	t := c.Theme()
	if r.Cwd != "" {
		ui.Row(c).Gap(6).Children(func() {
			ui.Icon(c, iconFolder).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, r.Cwd).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
		})
	}
	if r.Progress != nil {
		ui.Progress(c, float64(*r.Progress)/100).Width(120)
	}
	if detail := runDetail(r); detail != "" {
		ui.Row(c).Gap(6).Children(func() {
			ui.Icon(c, statusIcon(r)).FontSize(10).TextColor(statusColor(t, r.Status))
			ui.Text(c, detail).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
	}
}

// outputPane is the terminal.read projection: the only large text in the
// UI, because it is the worker's actual output.
func (a *App) outputPane(c *ui.Context, r Run) {
	t := c.Theme()
	out := a.outputs[r.Terminal]
	if out == nil {
		return
	}
	ui.Column(c).FillWidth().Padding(6).Gap(2).Radius(6).
		Background(t.Surface).Children(func() {
		warn := out.Why != "" || !out.Complete
		if out.Loading || warn || out.Err != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if out.Loading {
					a.spinner(c, "read:"+r.ID, t.TextMuted)
				}
				if out.Why != "" {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).
						Tooltip("仅当前屏幕：" + out.Why)
				} else if !out.Complete {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Warning).Tooltip("输出可能不完整")
				}
				if out.Err != "" {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Danger)
					ui.Text(c, out.Err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger)
				}
				ui.Spacer(c)
			})
		}
		if out.Text != "" && out.Err == "" {
			// A read-only text area lays out only the paragraphs in view,
			// so a long screen does not cost a full layout each frame.
			ui.TextArea(c, &out.Text).ReadOnly(true).Lines(6, 32).BorderWidth(0).Padding(0).Background(ui.Transparent).
				Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.Text)
		}
	})
}

// runActions is the card's person controls. They act on this run, not on
// whatever the sidebar has selected, and each one reconciles after it
// finishes (worker_actions.go).
func (a *App) runActions(c *ui.Context, r Run) {
	a.runActionRow(c, r)
}

// pendingPromptShortcuts binds the keyboard to the active chat's waiting
// prompt: Cmd+Y allows the oldest approval and Cmd+Enter submits the oldest
// question once it is ready. Cmd+N denies only while an approval waits; the
// window's own binding starts a conversation otherwise. Each press answers
// exactly one card, and none fire while an input method composes into a
// question's free-text field.
func (a *App) pendingPromptShortcuts(c *ui.Context) {
	c.OnShortcut(ui.Cmd, ui.KeyY, func() { a.answerPendingPermission(true) })
	c.OnShortcut(ui.Cmd, ui.KeyEnter, a.submitPendingQuestion)
}

// pendingPromptKey lets the focused composer answer a waiting prompt with
// the same keys as the window shortcuts. The text editor claims Cmd+Y for
// redo before the window does, so OnTextKey must intercept it while an
// approval waits; with no prompt the key keeps its editor meaning.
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

// pendingPromptStrip keeps the active chat's oldest waiting prompt directly
// above the composer: the tool or question, one line of what it will do, and
// the same decision the card offers. A prompt can therefore be answered
// without scrolling back through the transcript.
func (a *App) pendingPromptStrip(c *ui.Context) {
	chat := a.active()
	item, ok := firstPendingPrompt(chat)
	if !ok {
		return
	}
	t := c.Theme()
	question := len(item.Questions) > 0
	summary := permissionInputSummary(item.ToolDetail)
	tip := item.ToolDetail
	if question {
		summary = promptQuestionSummary(item)
		tip = promptQuestionText(item)
	}
	ui.Row(c).Label("pending prompt").Width(a.chatColumnWidth(c)).
		Margin(a.chatColumnMargin(c, 6)...).Padding(7, 10).Radius(10).Gap(8).Shrink(0).
		AlignItems(ui.Center).Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Warning).
		Children(func() {
			icon := iconLock
			label := item.ToolName
			if question {
				icon, label = iconHelp, "Claude 提问"
			}
			ui.Icon(c, icon).FontSize(12).Shrink(0).TextColor(t.Warning).Tooltip("等待你回答")
			ui.Text(c, label).FontSize(textSize(textInterface, 0)).Shrink(0).TextColor(t.TextMuted).SingleLine()
			if summary != "" {
				ui.Text(c, summary).FontSize(textSize(textInterface, 0)).Grow(1).MinWidth(0).TextColor(t.Text).SingleLine().
					Tooltip(tip)
			} else {
				ui.Spacer(c)
			}
			if question {
				ready := item.QuestionsReady()
				submit := ui.ButtonBase(c.Key("pending question submit "+item.ID)).KeepFocus().
					Padding(3, 8).Radius(6).Label("pending question submit").
					Tooltip("把这些回答发给 Claude（⌘↵）")
				submit.Disabled(!ready)
				submit.Children(func() { ui.Text(c, "提交").FontSize(textSize(textInterface, 0)).TextColor(t.Accent) })
				if submit.Hovered() && ready {
					submit.Background(t.SurfaceHover)
				}
				if ready && submit.Clicked() {
					a.submitQuestionAnswer(chat, item)
				}
				return
			}
			allow := ui.ButtonBase(c.Key("pending permission allow "+item.ID)).KeepFocus().
				Padding(3, 8).Radius(6).Label("pending permission allow").
				Tooltip("仅允许这一次调用（⌘Y）")
			allow.Children(func() { ui.Text(c, "允许").FontSize(textSize(textInterface, 0)).TextColor(t.Accent) })
			if allow.Hovered() {
				allow.Background(t.SurfaceHover)
			}
			if allow.Clicked() {
				a.decidePermission(chat, item, true)
			}
			deny := ui.ButtonBase(c.Key("pending permission deny "+item.ID)).KeepFocus().
				Padding(3, 8).Radius(6).Label("pending permission deny").
				Tooltip("拒绝这次调用，Claude 会收到拒绝原因（⌘N）")
			deny.Children(func() { ui.Text(c, "拒绝").FontSize(textSize(textInterface, 0)).TextColor(t.Danger) })
			if deny.Hovered() {
				deny.Background(t.SurfaceHover)
			}
			if deny.Clicked() {
				a.decidePermission(chat, item, false)
			}
		})
}

// promptQuestionSummary is the strip's one line for a question card.
func promptQuestionSummary(item ChatItem) string {
	if len(item.Questions) == 0 {
		return ""
	}
	return truncate(strings.Join(strings.Fields(item.Questions[0].Question), " "), 120)
}

// promptQuestionText is the strip's tooltip: every question the card waits
// on, one per line.
func promptQuestionText(item ChatItem) string {
	lines := make([]string, 0, len(item.Questions))
	for _, q := range item.Questions {
		if text := strings.TrimSpace(q.Question); text != "" {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "\n")
}

// outboxStrip is the one quiet line about turns that have not left yet. It
// sits above the composer instead of inside the action row: at a narrow pane
// the action row has no room for a sentence, and a squeezed chip used to
// overlap the model and effort controls.
func (a *App) outboxStrip(c *ui.Context) {
	label, tip := chatOutboxStatus(a.active())
	if label == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).Label("composer outbox").Width(a.chatColumnWidth(c)).
		Margin(a.chatColumnMargin(c, 4)...).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().Tooltip(tip)
	})
}

// composer sends to the orchestrator: Enter sends, Shift+Enter breaks the
// line (docs/architecture.md 10.1). Attachments, text and actions share one
// surface; the command palette floats above it.
func (a *App) composer(c *ui.Context) {
	t := c.Theme()
	chat := a.active()
	btwOpen := chat != nil && chat.btw.open
	borderW := float32(1)
	borderCol := t.Border
	if btwOpen {
		borderW = 1.5
		borderCol = t.Accent
	}
	box := ui.Column(c).Label("composer").Width(a.chatColumnWidth(c)).
		Margin(a.chatColumnMargin(c, composerBottomInset)...).Padding(12).Radius(10).Shrink(0).
		Background(raisedSurface(t)).BorderWidth(borderW).BorderColor(borderCol)
	box.Children(func() {
		// Selected pictures sit above the input as removable thumbnails.
		if !btwOpen {
			a.draftImageView(c)
		}
		// The row holds no padding of its own: the input's own inset is the
		// one guide, so the first line of text starts on the same edge as
		// the metadata row under it.
		ui.Row(c).Children(func() {
			a.composerInput(c, chat, box, 36)
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if btwOpen {
				ui.Row(c).Padding(1, 6).Radius(4).Background(t.Accent).Shrink(0).Children(func() {
					ui.Text(c, "/btw").Font("monospace").FontSize(textSize(textCode, -2)).
						Bold().TextColor(t.AccentText).SingleLine()
				})
				ui.Text(c, "追问当前旁白 · Esc 退出").FontSize(textSize(textInterface, -1)).
					TextColor(t.TextMuted).SingleLine().Shrink(0)
			} else if a.workbenchShell {
				if chat != nil {
					if ChatRoleOf(chat.meta) == ChatRoleUser {
						a.composerEngineView(c, chat, box)
						composerMetaDot(c)
					}
					a.composerModelView(c, chat, box)
					composerMetaDot(c)
					a.composerEffortView(c, chat, box)
					if ChatRoleOf(chat.meta) != ChatRoleBot {
						composerMetaDot(c)
						a.composerPermissionView(c, chat, box)
					}
				}
			} else {
				// The settings and host read as metadata beside the input.
				showEngine := chat != nil && ChatRoleOf(chat.meta) == ChatRoleUser && !a.chatIsRemote(chat)
				engineID := model.Claude
				if chat != nil {
					engineID = chatEngineID(chat.meta)
				}
				a.composerModelView(c, chat, box)
				composerMetaDot(c)
				a.composerEffortView(c, chat, box)
				if chat == nil || ChatRoleOf(chat.meta) != ChatRoleBot {
					composerMetaDot(c)
					a.composerPermissionView(c, chat, box)
				}
				if showEngine {
					composerMetaDot(c)
					a.composerEngineView(c, chat, box)
				}
				if engineID == model.Codex {
					iconButton(c, iconImage, "attach image", "添加图片", false, a.pickImages)
				}
			}
			ui.Spacer(c)
			if !btwOpen && !a.workbenchShell {
				if label, tip := a.composerHostLabel(chat); label != "" {
					ui.Text(c, label).Font("monospace").FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).
						SingleLine().Shrink(0).Tooltip(tip)
				}
			}
			if !btwOpen && (a.orchWorking || a.remoteChatWorking(chat)) {
				ready, tip := a.composerStopReady(chat)
				if a.workbenchShell {
					workbenchStopButton(c, tip, !ready, a.stopOrchestrator)
				} else {
					iconButton(c, iconStop, "stop", tip, !ready, a.stopOrchestrator)
				}
			}
			// The button and Enter share one readiness answer: a chat
			// without a sidecar can still deliver when a run context can
			// start one, and neither control pretends otherwise.
			ready, note := a.composerSendReady(chat)
			tip := "发送"
			if btwOpen {
				tip = "追问旁白"
			}
			if note != "" {
				tip = tip + "（" + note + "）"
			}
			if !ready {
				// A disabled button's own tooltip stays hidden, so this
				// quiet glyph carries the reason the send cannot leave.
				ui.Icon(c, iconLock).FontSize(10).TextColor(t.TextMuted).
					Label("send unavailable").Tooltip(tip)
			}
			disabled := !ready || (strings.TrimSpace(a.draft) == "" && (btwOpen || len(a.draftImages) == 0))
			if a.workbenchShell {
				b := ui.ButtonBase(c).Size(26, 26).Radius(13).Center().Label("send").Tooltip(tip).
					Disabled(disabled)
				b.Children(func() {
					color := t.Background
					ui.Icon(c, iconSend).FontSize(12).TextColor(color)
				})
				if disabled {
					b.Background(t.Text)
				} else {
					b.Background(t.Text)
					if b.Hovered() {
						b.Background(t.AccentHover)
					}
				}
				if !disabled && b.Clicked() {
					a.send(a.draft)
				}
			} else {
				primaryIconButton(c, iconSend, "send", tip, disabled, func() { a.send(a.draft) })
			}
		})
	})
}

// composerInputPadY is the input's own vertical inset inside its 36 DIP
// field. A text area lays its first line out from the content's top, so this
// inset plus half a line is the field's middle; a symmetric inset also keeps
// the field growing by exactly one line per line of a draft.
const composerInputPadY float32 = 10

// composerInput is the one text field both composers share. Enter sends,
// Shift+Enter breaks the line, a paste carrying a picture attaches it, and
// the command palettes float above the composer it belongs to.
func (a *App) composerInput(c *ui.Context, chat *chatState, box ui.Element, minHeight float32) ui.Element {
	// The design keeps the hint at the tertiary ink, a step lighter than a
	// sentence: it says what the field is for without competing with the
	// composer's own text.
	// The vertical inset is what centres one line in the field's height, and
	// its own horizontal inset is zero: the metadata row under the field sets
	// the one edge both of them start on.
	placeholder := "输入消息，Enter 发送，Shift+Enter 换行"
	if chat != nil && chat.btw.open {
		placeholder = "继续追问当前旁白，Enter 追问，Esc 退出"
	}
	in := ui.TextArea(c, &a.draft).Lines(1, 6).MinHeight(minHeight).Grow(1).
		Padding(composerInputPadY, 0).BorderWidth(0).Background(ui.Transparent).FontSize(textSize(textBody, 0)).
		Placeholder(placeholder).PlaceholderColor(inkTertiaryColor(c.Theme())).
		Label("message").AutoFocus()
	if chat != nil {
		focusComposer(in, &chat.composer, a.draft)
	}
	// Closing the find bar returns the keyboard here, where a person goes
	// back to typing their turn.
	if a.chatSearch.restoreComposer || a.terminals.restoreComposer {
		in.Focus()
		a.chatSearch.restoreComposer = false
		a.terminals.restoreComposer = false
	}
	// A paste carrying a picture attaches it instead of typing it.
	// OnPaste is the hook Cmd+V reaches on every platform: macOS's Edit
	// menu takes Cmd+V as an edit command before OnTextKey or the window
	// sees it. Text that comes with no picture goes on to the normal paste
	// path.
	in.OnPaste(a.pasteDraftImage)
	composing := in.Composing()
	in.OnTextKey(func(k ui.TextKey) bool {
		if composing && k.Mods == 0 {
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
	a.composerDiscoveryView(c, chat, in, box)
	return in
}

// workerCountLine is the one quiet line snug above the composer: how many
// jijm workers this chat owns. The Runs section left the sidebar for it; the
// line reports the chat's own count and leaves naming the workers to its
// tooltip, while each chat keeps its workers visible as cards in the
// transcript. It rides the composer's own column and horizontal padding, so
// it reads as part of that block rather than a status bar at the window's
// bottom edge, and it stays off entirely when no worker runs.
func (a *App) workerCountLine(c *ui.Context) {
	runs := a.chatRuns()
	if len(runs) == 0 {
		return
	}
	t := c.Theme()
	ordered := sidebarRuns(runs)
	lines := make([]string, 0, len(ordered))
	for _, r := range ordered {
		line := r.Title() + " · " + runStatusLabel(r.Status)
		if r.Terminal != "" {
			line += " · " + r.Terminal
		}
		lines = append(lines, line)
	}
	ui.Row(c).Width(a.chatColumnWidth(c)).Margin(a.chatColumnMargin(c, 4)...).Shrink(0).
		Padding(0, 8).Gap(5).AlignItems(ui.Center).Label("worker line").Children(func() {
		ui.Icon(c, iconTerminal).FontSize(11).TextColor(t.TextMuted)
		ui.Text(c, fmt.Sprintf("%d 个 worker", len(runs))).FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).SingleLine().Tooltip(strings.Join(lines, "\n"))
	})
}

// chatRuns returns the workers the active chat owns. A worker belongs to the
// chat whose id its jijm.chat label carries; unlabelled workers belong to no
// chat and stay off this line.
func (a *App) chatRuns() []Run {
	runs := make([]Run, 0, len(a.runs))
	for _, r := range a.runs {
		if r.ChatID != "" && r.ChatID == a.activeChatID {
			runs = append(runs, r)
		}
	}
	return runs
}

// orchIcon draws the orchestrator's state: a lock or question when the
// active chat waits for an answer, a spinner while it starts or works, a
// warning when it cannot talk, a quiet dot when it is ready. A host-bound
// chat has no local sidecar; its glyph follows the chat's own host status.
func (a *App) orchIcon(c *ui.Context) {
	t := c.Theme()
	if item, ok := firstPendingPrompt(a.active()); ok {
		// A waiting prompt outranks the working spinner: the turn cannot
		// move until a person answers, so the header must say that.
		icon := iconLock
		if len(item.Questions) > 0 {
			icon = iconHelp
		}
		ui.Icon(c, icon).FontSize(12).TextColor(t.Warning).
			Label("orch needs you").Tooltip("等待你回答")
		return
	}
	switch {
	case a.chatIsRemote(a.active()):
		health := a.remoteChatHealth()
		switch {
		case a.remoteChatWorking(a.active()):
			// A running host turn spins like a local working sidecar. The
			// signal needs an open link, so a stale projection never draws
			// over the offline warning.
			a.spinner(c, "orch", t.Accent).
				Label("orch host working").Tooltip("host 正在运行")
		case health.Online():
			ui.Icon(c, iconDot).FontSize(7).TextColor(t.Success).
				Label("orch host online").Tooltip("host 已连接")
		case health.Connecting():
			a.spinner(c, "orch", t.TextMuted).
				Label("orch host connecting").Tooltip(health.Tip())
		default:
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).
				Label("orch host offline").Tooltip(health.Tip())
		}
	case a.orchStarting:
		a.spinner(c, "orch", t.TextMuted)
	case a.orch == nil && a.orchErr != "":
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Tooltip(a.orchErr)
	case a.orch == nil:
		// A chat at rest has no sidecar yet; sending starts it, so only a
		// failed start is a warning.
		ui.Icon(c, iconDot).FontSize(7).TextColor(t.TextMuted).
			Label("orch idle").Tooltip("编排器未启动")
	case a.orchWorking:
		a.spinner(c, "orch", t.Accent)
	default:
		ui.Icon(c, iconDot).FontSize(7).TextColor(t.Success).Tooltip("编排器已就绪")
	}
}

// runEventMark is the transcript's worker state: a turning loader while it
// works, the waiting glyph when it needs a person, a red dot when it
// failed, and a quiet dot otherwise. Success stays neutral.
func (a *App) runEventMark(c *ui.Context, r Run, key string) {
	t := c.Theme()
	color := statusColor(t, r.Status)
	switch r.Status {
	case "working":
		a.spinner(c, key, color)
	case "blocked":
		ui.Icon(c, statusIcon(r)).FontSize(12).TextColor(color).Tooltip(statusTip(r))
	default:
		ui.Icon(c, iconDot).FontSize(6).TextColor(color).Tooltip(statusTip(r))
	}
}

// statusIcon draws the run's state as an icon: a turning loader while it
// works, a lock/question/key while it waits for a person, and a check or
// alert when it is over.
func (a *App) statusIcon(c *ui.Context, r Run, key string) {
	a.statusIconWith(c, r, key, statusColor(c.Theme(), r.Status))
}

func (a *App) statusIconWith(c *ui.Context, r Run, key string, color ui.Color) {
	if r.Status == "working" {
		ic := ui.Icon(c, sbWorking.rest).FontSize(13).TextColor(color)
		if !c.Preferences().ReduceMotion {
			ic.Rotate(ic.Loop(key, sidebarWorkingPeriod, ui.Linear) * 360)
		}
		return
	}
	ui.Icon(c, statusIcon(r)).FontSize(13).TextColor(color).Tooltip(statusTip(r))
}

func (a *App) spinner(c *ui.Context, key string, color ui.Color) ui.Element {
	ic := ui.Icon(c, iconLoader).FontSize(13).TextColor(color)
	if !c.Preferences().ReduceMotion {
		ic.Rotate(ic.Loop(key, time.Second, ui.Linear) * 360)
	}
	return ic
}

// terminalChip is a run's address as a quiet mono pill, so the title keeps
// the row and the terminal reads as metadata.
func terminalChip(c *ui.Context, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(textSize(textCode, -1)).Font("monospace").TextColor(t.TextMuted).
		Padding(3, 5).Radius(4).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border).SingleLine().Shrink(0)
}

func iconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
	})
	if disabled {
		b.Opacity(0.35)
	} else {
		press := b.Animate(buttonPressKey{}, pressTarget(b), 110*time.Millisecond)
		b.Scale(1-0.06*press, 1-0.06*press)
		if b.Pressed() || b.Hovered() {
			b.Background(t.SurfaceHover)
		}
	}
	if b.Clicked() {
		fn()
	}
	return b
}

type buttonPressKey struct{}

func pressTarget(b ui.Element) float32 {
	if b.Pressed() {
		return 1
	}
	return 0
}

// primaryIconButton is the composer's one filled action. A tinted glyph
// disappears among the other controls; a filled square shows where a turn
// leaves from.
func primaryIconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(26).Height(26).Radius(7).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(t.AccentText)
	})
	if disabled {
		b.Opacity(0.35)
	} else {
		press := b.Animate(buttonPressKey{}, pressTarget(b), 110*time.Millisecond)
		b.Scale(1-0.06*press, 1-0.06*press)
		b.Background(t.Accent)
		if b.Pressed() || b.Hovered() {
			b.Background(t.AccentHover)
		}
	}
	if b.Clicked() {
		fn()
	}
}

func workbenchStopButton(c *ui.Context, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Size(26, 26).Radius(13).Center().Label("stop").Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, iconStop).FontSize(12).TextColor(t.TextMuted)
	})
	if disabled {
		b.Opacity(0.35)
	} else {
		press := b.Animate(buttonPressKey{}, pressTarget(b), 110*time.Millisecond)
		b.Scale(1-0.06*press, 1-0.06*press)
		if b.Pressed() || b.Hovered() {
			b.Background(t.SurfaceHover)
		}
	}
	if b.Clicked() {
		fn()
	}
}

// statusIcon returns the glyph for a run's state, without drawing it. The
// state word stays in the tooltip; a blocked run is the same roadblock
// whichever kind of answer it waits for.
func statusIcon(r Run) *ui.SVG {
	return sidebarRunStatusIcon(r).rest
}

// runStatusLabel is what the sidebar says for a run's state. The wire
// word stays in the tooltip, where a report can still name it.
func runStatusLabel(status string) string {
	switch status {
	case "working":
		return "运行中"
	case "blocked":
		return "阻塞"
	case "done":
		return "已完成"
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

// statusKindLabel names why a blocked run waits, in the same vocabulary.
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

// statusTip is the icon's meaning for the pointer and assistive
// technology; it is not drawn. The Chinese state leads and the original
// words follow, so the sidebar never shows bare protocol names.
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

// runDetail is the one piece of status that never fits an icon: what a
// blocked worker waits for, or why an error, lost or removed worker is
// dead, in the program's own words.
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

// statusColor only expresses the state's meaning: working, blocked, done,
// error, unknown (docs/architecture.md 10.1).
func statusColor(t *ui.Theme, status string) ui.Color {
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

func machineColor(t *ui.Theme, m Machine) ui.Color {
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

// machineUnavailableHint explains, in one line, why a row cannot do work.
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
