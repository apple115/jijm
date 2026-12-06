package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/maingroup"
)

// whiteboardUIState is the whiteboard root's UI-thread state. Project-owned
// state lives in whiteboardProjectState; this value only carries the active
// project, the current popovers and the top composer's transient command
// state.
type whiteboardUIState struct {
	active    bool
	projectID string

	projects      map[string]*whiteboardProjectState
	projectPicker bool
	menuOpen      bool
	restoreFocus  bool

	commandError      string
	commandErrorDraft string
	palette           whiteboardPaletteState
	caretEnd          bool
	// ignoreChat is an active chat from another project left in place by an
	// explicit project switch. It must not pull the whiteboard back.
	ignoreChat string
}

func (a *App) initWhiteboard() {
	if a.whiteboard.projects == nil {
		a.whiteboard.projects = make(map[string]*whiteboardProjectState)
	}
	a.whiteboardProject()
}

// openWhiteboard returns to the native whiteboard from the rail shell.
func (a *App) openWhiteboard() {
	a.initWhiteboard()
	a.whiteboard.active = true
	a.closeArchive()
	a.ensureWhiteboardProject()
	a.whiteboard.restoreFocus = true
}

// openWorkbench shows the legacy rail shell without losing any project's
// layers, draft or scroll anchor.
func (a *App) openWorkbench() {
	a.whiteboard.active = false
	a.whiteboard.menuOpen = false
	a.whiteboard.projectPicker = false
}

func (a *App) stopWhiteboard() {
	for _, state := range a.whiteboard.projects {
		state.tools.closeAll(state.layout.openTools())
	}
}

func (a *App) whiteboardRootView(c *ui.Context) {
	a.initWhiteboard()
	a.ensureWhiteboardProject()
	a.syncWhiteboardActiveChat()
	a.registerWhiteboardShortcuts(c)
	if a.settingsOpen {
		t := c.Theme()
		ui.Column(c).Fill().Background(t.Background).Label("whiteboard settings").Children(func() {
			ui.Row(c).Fill().Children(func() {
				a.settingsRail(c, t)
				a.settingsFrame(c)
			})
		})
		return
	}
	if a.archive.open {
		t := c.Theme()
		ui.Column(c).Fill().Background(t.Background).Label("whiteboard archive").Children(func() {
			a.archiveFrame(c)
		})
		return
	}
	state := a.whiteboardProject()
	whiteboardView(c, &state.layout, whiteboardContent{
		Leading:    a.whiteboardProjectChip,
		Composer:   a.whiteboardComposer,
		Sync:       a.whiteboardTopActions,
		Chat:       a.whiteboardChatBody,
		ChatTitle:  a.whiteboardChatTitle,
		ChatDetail: a.whiteboardChatDetail,
		Tool:       state.tools.view,
		OnBack:     a.whiteboardEscapeKey,
		OnCloseTool: func(tool whiteboardTool) {
			a.closeWhiteboardTool(tool)
		},
		FullTool: a.whiteboardFullPage,
	})
}

// syncWhiteboardActiveChat follows explicit navigation. A project switch is
// always visible in the top row before its task opens.
func (a *App) syncWhiteboardActiveChat() {
	chat := a.active()
	if chat == nil {
		return
	}
	if a.whiteboard.ignoreChat == chat.meta.ID {
		return
	}
	a.whiteboard.ignoreChat = ""
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	state := a.whiteboardProject()
	if projectID != "" && projectID != a.whiteboardProjectID() {
		target := chat.meta.ID
		if a.switchWhiteboardProject(projectID) {
			a.openWhiteboardVisit(target, "")
		}
		return
	}
	if !state.layout.inVisit() {
		return
	}
	if state.layout.chatID() == chat.meta.ID {
		return
	}
	if projectID != "" && projectID != a.whiteboardProjectID() {
		a.closeWhiteboardVisitState()
		return
	}
	state.tools.closeAll(state.layout.openTools())
	state.layout.openVisit(chat.meta.ID)
	a.whiteboard.restoreFocus = true
}

func (a *App) whiteboardChatTitle(chatID string) string {
	chat := a.chatByID(chatID)
	if chat == nil {
		return ""
	}
	title := sidebarChatTitle(chat.meta.Title)
	if title == "" {
		return chatID
	}
	if chatArchived(chat) {
		title += " · 已归档"
	}
	return title
}

func (a *App) whiteboardChatDetail(chatID string) string {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		return ""
	}
	if chatID == "" {
		detail := project.Name
		if n := len(a.mainGroupItemsFor(project.ID)); n > 0 {
			detail += " · " + strconv.Itoa(n) + " 条"
		}
		return detail
	}
	chat := a.chatByID(chatID)
	if chat == nil {
		return project.Name
	}
	return project.Name + " · " + a.whiteboardChatTarget(chat)
}

func (a *App) whiteboardChatBody(c *ui.Context, chatID string, fill bool, available float32) {
	if chatID == "" {
		a.whiteboardMainGroupBody(c, fill, available)
		return
	}
	chat := a.chatByID(chatID)
	if chat == nil {
		whiteboardUnavailableState(c, "找不到这个对话，返回主群后重试")
		return
	}
	if a.activeChatID != chatID {
		whiteboardUnavailableState(c, "对话已切换，返回主群后重新打开")
		return
	}
	a.conversationThreadBody(c)
	a.conversationStrips(c)
}

func whiteboardUnavailableState(c *ui.Context, text string) {
	t := c.Theme()
	ui.Column(c).FillWidth().FillHeight().Center().Gap(8).Children(func() {
		ui.Icon(c, iconAlert).FontSize(22).TextColor(t.TextMuted).Label("whiteboard unavailable")
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

// whiteboardMainGroupBody is the active project's group feed. The card always
// fills the board's height; a short or empty feed leaves that white space
// inside the card instead of shrinking it, and only the message list scrolls.
func (a *App) whiteboardMainGroupBody(c *ui.Context, fill bool, available float32) {
	a.ensureMainGroupLoaded()
	t := c.Theme()
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		ui.Column(c).FillWidth().FillHeight().Center().Gap(10).Children(func() {
			ui.Icon(c, iconProjects).FontSize(26).TextColor(t.TextMuted)
			ui.Text(c, "还没有项目").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			if ui.Button(c, "打开项目设置").Label("whiteboard open projects").Clicked() {
				a.openSettingsProjects()
			}
		})
		return
	}
	state := a.whiteboardProject()
	items := a.mainGroupItemsFor(project.ID)
	if a.group.err != "" {
		ui.Row(c).FillWidth().Shrink(0).Padding(6, 2).Gap(6).AlignItems(ui.Center).
			Label("whiteboard main error").Children(func() {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger).Shrink(0)
			ui.Text(c, a.group.err).FontSize(textSize(textInterface, -1.5)).TextColor(t.Danger).
				SingleLine().Grow(1).MinWidth(0).Tooltip(a.group.err)
			refresh := ui.ButtonBase(c).Label("whiteboard refresh group").Padding(2, 6).Radius(5)
			refresh.Children(func() {
				ui.Text(c, "重试").FontSize(textSize(textInterface, -1.5)).TextColor(t.Text)
			})
			if refresh.Clicked() {
				a.onMainGroupDocumentChanged()
			}
		})
	}
	scroll := ui.Scroll(c).Key("whiteboard-main-feed:"+project.ID).
		TrackScroll(&state.scroll).Label("whiteboard main feed").
		FillWidth().Grow(1).MinHeight(0).Padding(2, 20, 18, 20)
	scroll.Children(func() {
		if len(items) == 0 {
			ui.Column(c).FillWidth().FillHeight().Center().Gap(8).Children(func() {
				ui.Icon(c, iconGroup).FontSize(26).TextColor(t.TextMuted).Label("empty main group")
				ui.Text(c, "还没有消息。输入内容，或 @Bot 开始。").
					FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
			return
		}
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			for _, item := range items {
				anchor := item.ID == state.anchorItem
				row := ui.Column(c).FillWidth()
				row.Children(func() {
					a.whiteboardThreadRow(c, item)
				})
				if anchor {
					row.ScrollIntoView()
					state.anchorItem = ""
				}
			}
		})
	})
}

// whiteboardTopActions is the top bar's right slot: the real hc connection
// mark, the local host's project-feed state and the menu that keeps the
// workbench, settings, projects and archive reachable.
func (a *App) whiteboardTopActions(c *ui.Context) {
	ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
		a.whiteboardHostDot(c)
		a.connDot(c)
		b := ui.ButtonBase(c).Size(24, 24).Radius(6).Center().
			Label("whiteboard menu").Tooltip("工作台、设置、项目与归档")
		b.Children(func() {
			ui.Icon(c, iconMore).FontSize(14).TextColor(c.Theme().TextMuted)
		})
		if b.Hovered() || a.whiteboard.menuOpen {
			b.Background(c.Theme().SurfaceHover)
		}
		if b.Clicked() {
			a.whiteboard.menuOpen = !a.whiteboard.menuOpen
		}
		workbenchPopover(c, b, &a.whiteboard.menuOpen, func() { a.whiteboardMenu(c) })
	})
}

// whiteboardHostDot advertises the host that actually serves this project's
// feed. A local in-process launch has no separate host to show.
func (a *App) whiteboardHostDot(c *ui.Context) {
	if !a.guiClient {
		return
	}
	t := c.Theme()
	projectID := a.whiteboardProjectID()
	color, tip := inkTertiaryColor(t), "主群组尚未同步"
	switch {
	case a.group.hostDown[projectID]:
		color, tip = t.Danger, "本机 host 未连接，主群组不可用"
	case a.group.refreshing[projectID]:
		color, tip = t.Warning, "正在从本机 host 同步主群组"
	case !a.group.lastRefresh[projectID].IsZero():
		color, tip = t.TextMuted, "主群组来自本机 host"
	}
	ui.Box(c).Size(6, 6).Radius(3).Background(color).Tooltip(tip).Label("whiteboard host status")
}

func (a *App) whiteboardMenu(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Width(224).Padding(6).Gap(1).Label("whiteboard menu panel").Children(func() {
		item := func(label string, ic *ui.SVG, text, tip string, fn func()) {
			b := ui.ButtonBase(c).Key("whiteboard menu "+label).FillWidth().Height(32).
				Radius(6).Padding(0, 8).Gap(8).AlignItems(ui.Center).
				Label("whiteboard menu item " + label).Tooltip(tip)
			b.Children(func() {
				ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine()
			})
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				a.whiteboard.menuOpen = false
				fn()
			}
		}
		item("workbench", iconPanelLeft, "打开工作台", "保留白板状态，进入带侧栏的工作台",
			a.openWorkbench)
		item("settings", iconGear, "设置…", "应用外观、通知、主机与配对", a.openSettings)
		item("projects", iconProjects, "项目…", "管理项目、路径与 Bot", a.openSettingsProjects)
		item("archive", iconArchive, "归档…", "查看已归档的对话", a.openArchive)
		item("refresh", iconRefresh, "刷新主群组", "重新读取当前项目的主群组", a.onMainGroupDocumentChanged)
	})
}

// --- layer actions ---------------------------------------------------------

func (a *App) closeWhiteboardTool(tool whiteboardTool) {
	state := a.whiteboardProject()
	state.tools.close(tool)
	state.layout.closeTool(tool)
	a.whiteboard.restoreFocus = true
}

// openWhiteboardVisit opens a conversation in the current project's visit
// layer. A conversation from another project is refused; the caller must
// switch projects first.
func (a *App) openWhiteboardVisit(chatID, itemID string) bool {
	chatID = strings.TrimSpace(chatID)
	chat := a.chatByID(chatID)
	if chat == nil || a.chatDeleting(chatID) {
		return false
	}
	if pid := strings.TrimSpace(chat.meta.ProjectID); pid != "" && pid != a.whiteboardProjectID() {
		return false
	}
	a.initWhiteboard()
	state := a.whiteboardProject()
	state.tools.closeAll(state.layout.openTools())
	a.whiteboard.palette = whiteboardPaletteState{}
	a.whiteboard.commandError = ""
	a.selectChat(chatID)
	if a.activeChatID != chatID {
		return false
	}
	state.layout.openVisit(chatID)
	a.whiteboard.ignoreChat = ""
	if itemID != "" {
		a.chatRefScroll = &chatRefScroll{Chat: chatID, Item: itemID, Tries: chatRefScrollTries}
		a.applyPendingChatRefScroll()
	} else {
		a.chatRefScroll = nil
	}
	a.whiteboard.restoreFocus = true
	return true
}

func (a *App) closeWhiteboardVisitState() {
	state := a.whiteboardProject()
	state.tools.closeAll(state.layout.openTools())
	state.layout.closeVisit()
	a.whiteboard.palette = whiteboardPaletteState{}
	a.whiteboard.commandError = ""
	a.whiteboard.restoreFocus = true
	a.refresh()
}

// registerWhiteboardShortcuts owns Escape only while no overlay does. A
// visible terminal keeps plain Escape for its PTY; Cmd+Esc closes that card.
func (a *App) registerWhiteboardShortcuts(c *ui.Context) {
	if a.whiteboardOverlayOpen() {
		return
	}
	if tool, ok := a.whiteboardProject().layout.visibleTool(); ok && tool.Kind == whiteboardToolTerminal {
		c.OnShortcut(ui.Cmd, ui.KeyEscape, a.whiteboardEscapeKey)
		return
	}
	c.OnShortcut(0, ui.KeyEscape, a.whiteboardEscapeKey)
	c.OnShortcut(ui.Cmd, ui.KeyEscape, a.whiteboardEscapeKey)
}

func (a *App) whiteboardOverlayOpen() bool {
	if a.settingsOpen || a.archive.open || a.imagePreview.open || a.diagramModal.open ||
		a.pathPicker.open || a.renameDialog.open || a.newBotDialog.open ||
		a.confirmDialog.open || a.newWorkerOpen || a.templateModalOpen ||
		a.mobilePairing.open || a.chatSearch.open || a.whiteboard.menuOpen ||
		a.whiteboard.projectPicker {
		return true
	}
	return a.schedules != nil && a.schedules.open
}

func (a *App) whiteboardEscapeKey() {
	if a.whiteboard.palette.open {
		a.dismissWhiteboardPalette()
		return
	}
	if a.whiteboard.commandError != "" {
		a.clearWhiteboardCommandError()
		return
	}
	if a.whiteboardOverlayOpen() {
		return
	}
	a.whiteboardEscapeLayer()
}

// whiteboardEscapeLayer closes exactly one visible layer: the newest visible
// tool, then the visit, then nothing.
func (a *App) whiteboardEscapeLayer() bool {
	state := a.whiteboardProject()
	tool, hasTool := state.layout.visibleTool()
	switch state.layout.escape() {
	case whiteboardEscapeTool:
		if hasTool {
			state.tools.close(tool)
		}
		a.whiteboard.restoreFocus = true
		return true
	case whiteboardEscapeVisit:
		a.closeWhiteboardVisitState()
		return true
	}
	return false
}

// --- full-featured pages ---------------------------------------------------

// whiteboardFullPage opens the existing full workbench page for a captured
// tool target. The embedded Git and Files cards are deliberately read-only;
// this is the explicit way to their complete surfaces.
func (a *App) whiteboardFullPage(tool whiteboardTool) {
	state := a.whiteboardToolOwner(tool)
	if state == nil {
		return
	}
	switch tool.Kind {
	case whiteboardToolGit:
		entry := state.tools.git[tool.Target]
		if entry == nil {
			return
		}
		if pid := strings.TrimSpace(entry.target.ProjectID); pid != "" {
			a.switchWhiteboardProject(pid)
			a.selectedProjectID = pid
		}
		a.openWorkbench()
		a.showWorkbenchPage(pageGit)
	case whiteboardToolFiles:
		entry := state.tools.files[tool.Target]
		if entry == nil {
			return
		}
		target := entry.target
		if pid := strings.TrimSpace(target.ProjectID); pid != "" {
			a.switchWhiteboardProject(pid)
			a.selectedProjectID = pid
		}
		base, ok := a.whiteboardFilesFullTarget(target)
		if !ok {
			a.setWhiteboardCommandError("完整文件页只跟随当前选择；目标已变化，请重新打开")
			return
		}
		a.beginFilesNavigation(filesRequest{
			target: base, file: target.Path, line: target.Line,
		})
		a.openWorkbench()
		a.showWorkbenchPage(pageFiles)
	case whiteboardToolTerminal:
		entry := state.tools.term[tool.Target]
		if entry == nil || entry.target.Item == nil {
			return
		}
		if state.id != "" {
			a.switchWhiteboardProject(state.id)
		}
		a.openWorkbench()
		a.selectTerminal(entry.target.Item)
	}
}

// whiteboardToolOwner finds the project whose layout opened a tool. The
// visible layout is normally the current project, but a full-page action
// racing a project switch still opens the tool's captured project.
func (a *App) whiteboardToolOwner(tool whiteboardTool) *whiteboardProjectState {
	for _, state := range a.whiteboard.projects {
		switch tool.Kind {
		case whiteboardToolGit:
			if state.tools.git[tool.Target] != nil {
				return state
			}
		case whiteboardToolFiles:
			if state.tools.files[tool.Target] != nil {
				return state
			}
		case whiteboardToolTerminal:
			if state.tools.term[tool.Target] != nil {
				return state
			}
		}
	}
	return nil
}

// showWorkbenchPage runs a page's load side effects even when it is already
// the selected page behind the whiteboard.
func (a *App) showWorkbenchPage(p workbenchPage) {
	if a.workbenchPage == p {
		a.workbenchPage = pageChat
	}
	a.setWorkbenchPage(p)
}

// whiteboardFilesFullTarget finds the full Files page's own target identity
// for a captured root. The page derives its target from the live selection,
// so the captured root is only usable when that selection still names it.
func (a *App) whiteboardFilesFullTarget(target whiteboardFilesTarget) (filesTarget, bool) {
	match := func(base filesTarget) bool {
		return base.Root != "" && samePath(base.Root, target.Root) &&
			strings.TrimSpace(base.On) == strings.TrimSpace(target.On)
	}
	if base, ok := a.filesTarget(); ok && match(base) {
		return base, true
	}
	return filesTarget{}, false
}

// --- command error ---------------------------------------------------------

func (a *App) setWhiteboardCommandError(text string) {
	a.whiteboard.commandError = strings.TrimSpace(text)
	a.whiteboard.commandErrorDraft = a.whiteboardDraftValue()
}

func (a *App) clearWhiteboardCommandError() {
	a.whiteboard.commandError = ""
	a.whiteboard.commandErrorDraft = ""
}

// --- sending --------------------------------------------------------------

// sendWhiteboardMainGroup records one message in the active project. A
// single project Bot mention addresses it; no mention leaves it a plain
// project message. The project key is captured before the request starts, so
// a later switch cannot move the message to another feed.
func (a *App) sendWhiteboardMainGroup() {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		a.setWhiteboardCommandError("请先选择一个项目")
		return
	}
	projectID := strings.TrimSpace(project.ID)
	state := a.whiteboardProject()
	text := strings.TrimSpace(state.draft)
	if text == "" {
		return
	}
	target, err := a.whiteboardMentionTarget(project, text)
	if err != nil {
		a.setWhiteboardCommandError(err.Error())
		return
	}
	var pointer *maingroup.Target
	if target.Valid() {
		copied := target
		pointer = &copied
	}
	var itemID string
	if a.guiClient {
		itemID = a.sendMainGroupRemote(projectID, text, pointer)
		if itemID == "" {
			return
		}
	} else {
		svc := a.mainGroupServiceFor(projectID)
		if svc == nil {
			a.setWhiteboardCommandError("主群组不可用：" + a.group.err)
			return
		}
		item, err := svc.Submit(text, pointer)
		if err != nil {
			a.setWhiteboardCommandError("主群组发送失败：" + err.Error())
			return
		}
		itemID = item.ID
		a.group.projectID = projectID
		a.group.svc = svc
		a.group.items = svc.Items()
		a.pumpMainGroup()
	}
	state.draft = ""
	a.group.drafts[projectID] = ""
	state.target = target
	state.anchorItem = itemID
	a.refresh()
	a.whiteboard.restoreFocus = true
}
