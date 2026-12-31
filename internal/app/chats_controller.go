package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/core"

	"jijm/internal/i18n"
)

func (a *App) mirrorActive(c *chatState) {
	if c == nil || a.activeChatID != c.meta.ID {
		return
	}
	a.chat = c.items
	a.sending = c.sending
	a.selectedProjectID = c.meta.ProjectID
}

func (a *App) stashActiveMirror() {
	c := a.chatByID(a.activeChatID)
	if c == nil {
		return
	}
	c.draft = a.draft
	c.images = a.draftImages
	c.attachments = a.draftAttachments
	c.list.FollowEnd = a.chatFollowEnd
	c.panel = chatPanelState{open: a.git.open, tab: a.inspector.tab, remembered: true}
}

func (a *App) persistActiveProject() {
	c := a.active()
	if c == nil {
		return
	}
	id, sessionID := c.meta.ProjectID, c.meta.SessionID
	queueSettings(func(s *settingsState) {
		s.SelectedProject = id
		s.SessionID = sessionID
	})
}

const maxResidentChats = 5

func (a *App) loadActiveMirror(c *chatState) {
	if c == nil {
		return
	}
	a.chatViewSeq++
	c.lastViewed = a.chatViewSeq
	switched := a.activeChatID != c.meta.ID
	prev := a.active()
	if a.activeChatID != c.meta.ID {
		a.invalidateChatFileNavigation()
	}
	a.activeChatID = c.meta.ID
	a.chat = c.items
	a.sending = c.sending
	a.draft = c.draft
	a.draftImages = c.images
	a.draftAttachments = c.attachments
	if switched {
		a.draftImageKeys = nil
		a.draftAttachmentKeys = nil
	}
	a.syncDraftImageKeys()
	a.syncDraftAttachmentKeys()
	a.selectedProjectID = c.meta.ProjectID
	a.chatFollowEnd = c.list.FollowEnd
	a.resetChatList()
	a.syncChatSelection()
	if switched {
		a.setWorkspaceOpen(false)
	}
	a.applyChatWorkspace(c)
	if switched {
		a.syncChatTerminalOnChatSwitch()
	}

	a.pruneChatRowState()
	if a.localDocs != nil {

		a.localDocs.SetActiveChatDoc(c.meta.ID)
	}
	if switched {

		a.releaseChatImageCaches()
		a.applyChatPanel(c, prev)
		a.evictInactiveChatItems()
		if a.localDocs != nil {
			a.refreshChatAuxiliaryDocs(c.meta.ID)
		}
	}

	a.syncRemoteChatLink()
}

func (a *App) canEvictChatItems(c *chatState) bool {
	if c == nil || len(c.items) == 0 || c.meta.ID == a.activeChatID || c.sending || c.placeholder || a.docRefreshBusy[c.meta.ID] || c.itemFacts().hasPending {
		return false
	}
	for _, item := range c.items {
		if item.Kind == ChatRun {
			return false
		}
	}
	return true
}

func (a *App) evictChatItems(c *chatState) {
	if c != nil && c.meta.ID == a.activeChatID && len(c.items) > 0 {
		logChatDiagWarn("chat.evict_active", map[string]any{
			"chat_id":      c.meta.ID,
			"prev_len":     len(c.items),
			"loaded_start": c.docLoadedStart,
			"doc_total":    c.docTotal,
		})
	}
	c.items = nil
	c.rowsMemo = chatRowsMemo{}
	c.facts = chatFacts{}
	c.textParts = nil
	c.streamedIDs = nil
	c.docTotal = 0
	c.docLoadedStart = 0
	c.docHasMoreBefore = false
	c.docLoadingOlder = false
	c.docPageSeq++
	c.docTurns = nil
	c.docTurnsLoaded = false
	c.docFileChanges = nil
	c.docChangesLoaded = false
	c.touchItems()
	delete(a.historyTried, c.meta.ID)
	for _, link := range a.remoteChats {
		if link != nil {
			link.noteChatRows(c.meta.ID, false)
		}
	}
}

func (a *App) evictInactiveChatItems() {
	if a.localDocs == nil {
		return
	}
	var candidates []*chatState
	for _, c := range a.chats {
		if a.canEvictChatItems(c) {
			candidates = append(candidates, c)
		}
	}
	keepInactive := maxResidentChats - 1
	if len(candidates) <= keepInactive {
		return
	}
	slices.SortFunc(candidates, func(x, y *chatState) int {
		return cmp.Compare(x.lastViewed, y.lastViewed)
	})
	for _, c := range candidates[:len(candidates)-keepInactive] {
		a.evictChatItems(c)
	}
	a.pruneChatRowState()
}

func (a *App) resetChatList() {
	a.resetChatListView(func(i int) any { return chatRowKey(a.chat, i) })
}

func (a *App) includeUnlabelledRuns(c *chatState) bool {
	return !a.chatsLoaded && c != nil && c.meta.ID == a.activeChatID
}

func (a *App) syncChats() {
	var runsByChat map[string][]Run
	if len(a.runs) > 0 {
		runsByChat = make(map[string][]Run)
		for _, r := range a.runs {
			if r.ChatID != "" {
				runsByChat[r.ChatID] = append(runsByChat[r.ChatID], r)
			}
		}
	}
	for _, c := range a.chats {
		includeUnlabelled := a.includeUnlabelledRuns(c)
		runs := runsByChat[c.meta.ID]
		if includeUnlabelled {
			runs = a.runs
		}
		items, changed := syncChatItems(c.items, runs, c.meta.ID, includeUnlabelled)
		if changed {
			c.items = items
			c.touchItems()
		}
	}
	if c := a.active(); c != nil {
		a.chat = c.items
	}
}

func (a *App) loadChats() { a.fetchChats(loadOnce) }

func (a *App) refreshChats() { a.fetchChats(loadOnChange) }

func (a *App) reloadChats() { a.fetchChats(loadAlways) }

func (a *App) fetchChats(mode docLoadMode) { a.fetchChatsThen(mode, nil) }

func (a *App) fetchChatsThen(mode docLoadMode, after func()) {
	if a.chatsLoading {
		next := mode
		if !a.chatsLoaded && next < loadOnChange {
			next = loadOnChange
		}
		if next > a.chatsLoadAgain {
			a.chatsLoadAgain = next
		}
		if after != nil {
			a.chatsLoadAfter = append(a.chatsLoadAfter, after)
		}
		return
	}
	client := a.docStore()
	if client == nil || (mode == loadOnce && a.chatsLoaded) {
		if after != nil {
			after()
		}
		return
	}
	a.chatsLoading = true
	seq := a.chatsLoadSeq + 1
	a.chatsLoadSeq = seq

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		chats, err := LoadChats(ctx, client)
		a.submit(func() {
			if a.chatsLoadSeq != seq {

				return
			}
			a.chatsLoading = false
			if a.docStore() != client {

				a.finishChatsLoad(after)
				return
			}
			if err != nil {

				if !a.chatsLoadErrShown && !errors.Is(err, errRemoteChatOffline) {
					a.chatsLoadErrShown = true
					a.notify("读取聊天列表失败："+err.Error(), true)
				}
				a.finishChatsLoad(after)
				return
			}
			a.chatsLoadErrShown = false
			if !a.chatsLoaded {
				a.applyLoadedChats(chats)
			} else if mode == loadAlways || !sameChatList(a.chats, chats) {
				a.applyReloadedChats(chats)
			}
			a.finishChatsLoad(after)
		})
	}()
}

func (a *App) finishChatsLoad(after func()) {
	if after != nil {
		a.chatsLoadAfter = append(a.chatsLoadAfter, after)
	}
	again := a.chatsLoadAgain
	a.chatsLoadAgain = loadOnce
	if again != loadOnce {
		callbacks := a.chatsLoadAfter
		a.chatsLoadAfter = nil
		a.fetchChatsThen(again, func() {
			for _, fn := range callbacks {
				fn()
			}
		})
		return
	}
	callbacks := a.chatsLoadAfter
	a.chatsLoadAfter = nil
	for _, fn := range callbacks {
		fn()
	}
}

func (a *App) resetChatDocuments() {
	a.chatsLoaded = false
	a.lastSavedChats = nil
	a.savingChatIDs = nil
	a.chatsLoading = false
	a.chatsLoadAgain = loadOnce
	a.chatsLoadAfter = nil
	a.chatsSaving = false
	a.chatsLoadErrShown = false
	a.chatsSaveRetried = false
	if a.chatsSaveTimer != nil {
		a.chatsSaveTimer.Stop()
		a.chatsSaveTimer = nil
	}

	a.chatsLoadSeq++
	a.chatsSaveSeq++
	a.historyTried = make(map[string]bool)
}

func (a *App) setSavedChat(meta Chat) {
	if a.lastSavedChats == nil {
		a.lastSavedChats = make(map[string]Chat)
	}
	a.lastSavedChats[meta.ID] = meta
}

func sameChatList(states []*chatState, remote []Chat) bool {
	j := 0
	for _, c := range states {
		if c.placeholder {
			continue
		}
		if j >= len(remote) || c.meta != remote[j] {
			return false
		}
		j++
	}
	return j == len(remote)
}

func (a *App) applyReloadedChats(remote []Chat) {
	a.stashActiveMirror()
	added := a.adoptRemoteChats(remote)
	changed := false
	if len(a.chats) == 0 {
		keep := a.freshChatState(defaultChatTitle(1), a.selectedProjectID)
		a.bindNewChatHost(keep, keep.meta.ProjectID, "")
		a.chats = []*chatState{keep}
		changed = true
	}
	if c := a.active(); c != nil {
		a.loadActiveMirror(c)

		activeID := c.meta.ID
		queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
		a.persistActiveProject()
	}
	a.syncChats()
	if active := a.active(); active != nil && slices.Contains(added, active.meta.ID) {
		a.replayChatHistory(active)
	}
	a.syncGitPanel()
	if changed {
		a.saveChats()
	}
}

func (a *App) adoptRemoteChats(remote []Chat) (added []string) {
	previous := make(map[string]*chatState, len(a.chats))
	for _, c := range a.chats {
		previous[c.meta.ID] = c
	}

	states := make([]*chatState, 0, len(remote)+1)
	seen := make(map[string]bool, len(remote))
	var modeChanged []*chatState
	var hostMoved []*chatState
	workspaceMoved := map[string]bool{}

	for _, meta := range remote {
		seen[meta.ID] = true
		a.setSavedChat(meta)
		if c := previous[meta.ID]; c != nil {
			if a.savingChatIDs[meta.ID] {
				states = append(states, c)
				continue
			}
			before := permissionModeForChat(c.meta)
			beforeHost := c.meta.HostID
			beforeRepo, beforeWorktree := c.meta.RepoPath, c.meta.WorktreePath
			c.meta = meta
			if beforeRepo != meta.RepoPath || beforeWorktree != meta.WorktreePath {
				workspaceMoved[meta.ID] = true
			}
			if a.chatHostChanged(beforeHost, c.meta.HostID) {
				hostMoved = append(hostMoved, c)
			}
			if permissionModeForChat(c.meta) != before {
				modeChanged = append(modeChanged, c)
			}
			states = append(states, c)
			continue
		}
		c := &chatState{meta: meta}
		c.list.initChatFollowViewState()
		states = append(states, c)
		added = append(added, meta.ID)
	}
	for _, c := range a.chats {
		if seen[c.meta.ID] {
			continue
		}
		if c.placeholder || a.savingChatIDs[c.meta.ID] {
			states = append(states, c)
			seen[c.meta.ID] = true
			continue
		}
		a.stopChat(c)
		a.forgetChatPanels(c)
		delete(a.historyTried, c.meta.ID)
		delete(a.lastSavedChats, c.meta.ID)
	}
	a.chats = states
	for _, c := range modeChanged {
		a.writeRemoteChatPermissionMode(c, permissionModeForChat(c.meta))
	}
	if len(hostMoved) > 0 {
		for _, c := range hostMoved {
			a.stopChat(c)
		}
		a.syncRemoteChatLink()
	}
	if active := a.active(); active != nil && workspaceMoved[active.meta.ID] {
		a.applyChatWorkspace(active)
		if a.gitReadsActive() {
			a.loadGit()
		}
		a.syncHostPanelsForActive()
		a.publishUI()
	}
	return added
}

func (a *App) applyLoadedChats(loaded []Chat) {
	a.chatsLoaded = true
	a.lastSavedChats = make(map[string]Chat, len(loaded))
	for _, meta := range loaded {
		a.lastSavedChats[meta.ID] = meta
	}

	a.stashActiveMirror()

	emptyDoc := len(loaded) == 0
	if emptyDoc {

		for _, c := range a.chats {
			loaded = append(loaded, c.meta)
		}
		if len(loaded) == 0 {
			keep := a.freshChatState(defaultChatTitle(1), a.selectedProjectID)
			a.bindNewChatHost(keep, keep.meta.ProjectID, "")
			loaded = []Chat{keep.meta}
		}
	}

	previous := make(map[string]*chatState, len(a.chats))
	for _, c := range a.chats {
		previous[c.meta.ID] = c
	}
	keepIDs := make(map[string]bool, len(loaded))
	for _, meta := range loaded {
		keepIDs[meta.ID] = true
	}

	merged := false
	for _, c := range a.chats {
		if keepIDs[c.meta.ID] {
			continue
		}
		if c.isPlaceholderChat() {
			a.stopChat(c)
			continue
		}
		loaded = append(loaded, c.meta)
		keepIDs[c.meta.ID] = true
		merged = true
	}

	states := make([]*chatState, 0, len(loaded))
	for _, meta := range loaded {
		c := previous[meta.ID]
		if c == nil {
			c = &chatState{meta: meta}
			c.list.initChatFollowViewState()
		} else {
			c.meta = meta
		}
		states = append(states, c)
	}
	a.chats = states

	if a.restoreChatID != "" {
		a.activeChatID = a.restoreChatID
		a.restoreChatID = ""
	}
	c := a.active()
	if c == nil {
		return
	}

	if chatArchived(c) {
		if next := a.newestUnarchivedChat(); next != nil {
			c = next
			a.activeChatID = next.meta.ID
		}
	}

	if !c.panel.remembered {
		a.applyChatPanel(c, nil)
	}
	a.stashActiveMirror()
	a.loadActiveMirror(c)

	a.persistActiveProject()

	a.syncChats()

	a.syncOrchestratorProject()
	activeID := c.meta.ID
	queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
	if emptyDoc || merged {
		a.saveChats()
	}
	if a.chatsDirty {
		a.chatsDirty = false
		a.saveChats()
	}
	if !a.chatIsRemote(a.active()) {
		a.syncGitPanel()
	}

	a.applyPendingReveal()
}

func (a *App) saveChats() {
	client := a.docStore()
	if !a.chatsLoaded || client == nil {
		a.chatsDirty = true
		return
	}
	if a.chatsSaving {
		a.chatsDirty = true
		return
	}
	var changed []Chat
	for _, c := range a.chats {
		if c == nil || c.placeholder {
			continue
		}
		if saved, ok := a.lastSavedChats[c.meta.ID]; !ok || saved != c.meta {
			changed = append(changed, c.meta)
		}
	}
	if len(changed) == 0 {
		a.chatsDirty = false
		return
	}
	savingIDs := make(map[string]bool, len(changed))
	for _, meta := range changed {
		savingIDs[meta.ID] = true
	}
	a.savingChatIDs = savingIDs
	a.chatsSaving = true
	a.chatsDirty = false
	seq := a.chatsSaveSeq + 1
	a.chatsSaveSeq = seq

	go func() {
		var err error
		for _, meta := range changed {
			if err = client.UpdateChatFields(meta); err != nil {
				break
			}
		}
		a.submit(func() {
			if a.chatsSaveSeq != seq {
				return
			}
			a.chatsSaving = false
			a.savingChatIDs = nil
			if a.docStore() != client {
				a.chatsDirty = true
				return
			}
			if err == nil {
				for _, meta := range changed {
					a.setSavedChat(meta)
				}
				a.chatsSaveRetried = false
				if a.chatsDirty {
					a.chatsDirty = false
					a.saveChats()
				}
				return
			}

			a.chatsDirty = true
			if a.chatsSaveRetried {
				a.chatsSaveRetried = false
				a.notify("保存聊天列表失败："+err.Error(), true)
				return
			}
			a.chatsSaveRetried = true
			if a.chatsSaveTimer != nil {
				a.chatsSaveTimer.Stop()
			}
			var timer *time.Timer
			timer = time.AfterFunc(2*time.Second, func() {
				a.submit(func() {
					if a.chatsSaveTimer == timer {
						a.chatsSaveTimer = nil
					}
					if !a.stopping && a.chatsDirty {
						a.saveChats()
					}
				})
			})
			a.chatsSaveTimer = timer
		})
	}()
}

func (a *App) selectChat(id string) {
	if a.workbenchPage == pageScreenCast {
		a.stopDesktopScreenCastSession()
	}
	c := a.chatByID(id)
	if c == nil || a.chatDeleting(id) {
		return
	}
	if ChatRoleOf(c.meta) == ChatRoleBot {
		a.settingsOpen = false
	}
	a.workbenchPage = pageChat
	a.clearActiveWebAsset()
	a.clearChatUnread(id)

	if a.archive.open {
		a.closeArchive()
	}
	if c.meta.ID == a.activeChatID {
		if a.workspace.open {
			a.setWorkspaceOpen(false)
		}
		a.publishUI()
		return
	}

	if a.botSurface.memoryOpen {
		sameBot := ChatRoleOf(c.meta) == ChatRoleBot &&
			strings.TrimSpace(c.meta.ProjectID) == a.botSurface.memoryProjectID
		if !sameBot {
			a.botSurface.memoryOpen = false
		}
	}
	a.stashActiveMirror()
	a.restoreChatID = ""
	a.adoptEngineCatalog(c)

	if a.chatIsRemote(c) {
		a.stopChat(c)
	}
	a.loadActiveMirror(c)

	if !a.mobileMode {
		c.composer.restoreFocus = true
	}
	activeID := c.meta.ID
	queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
	a.persistActiveProject()
	a.replayChatHistory(c)
	a.syncHostPanelsForActive()
	if a.uiRev != nil {
		a.publishChatRows()
	}
	a.publishUI()
}

func (a *App) newChatProjectID() string {
	if c := a.active(); c != nil && !c.placeholder {
		if project, ok := a.projectByID(c.meta.ProjectID); !ok || !project.BotHome {
			return c.meta.ProjectID
		}

		return ""
	}
	if project, ok := a.projectByID(a.selectedProjectID); ok && project.BotHome {
		return ""
	}
	return a.selectedProjectID
}

func (a *App) newChat() {
	a.newChatForProject(a.newChatProjectID())
}

func (a *App) newChatForProject(projectID string) {
	if projectID != "" {
		a.newChatWithHost(projectID, "")
		return
	}
	if a.stopping {
		return
	}
	options := a.newChatHostOptions()
	switch len(options) {
	case 0:
		a.notify("正在连接本机 host", true)
	case 1:
		a.newChatWithHost("", options[0].HostID)
	default:
		a.newChatHostPicker = true
	}
}

func (a *App) newChatHostOptions() []chatHostOption {
	return a.chatHostOptions(a.defaultChatHostID())
}

func (a *App) chatHostOptions(defaultID string) []chatHostOption {
	states := a.remoteHostStates()
	localID := a.localExecutionHostID()
	options := chatHostOptions(defaultID, localID, states)
	for i, opt := range options {
		if !opt.Local {
			continue
		}
		if localID == "" {
			return slices.Delete(options, i, i+1)
		}
		for _, state := range states {
			if state.HostID == localID {
				options[i].Online = state.Connected
				return options
			}
		}
		options[i].Online = false
	}
	return options
}

func (a *App) chooseNewChatHost(hostID string) {
	a.newChatHostPicker = false
	a.newChatWithHost("", hostID)
}

func (a *App) newChatOrDeny() {
	if chat := a.active(); chat != nil {
		if _, ok := firstPendingPermission(chat); ok {
			a.answerPendingPermission(false)
			return
		}
	}
	a.newChat()
}

func (a *App) newChatWithHost(projectID, hostID string) {
	if a.stopping {
		return
	}
	c := a.freshChatState(defaultChatTitle(len(a.chats)+1), projectID)

	if projectID != "" {
		if cur := a.active(); cur != nil && cur.meta.ProjectID == projectID && ChatRoleOf(cur.meta) != ChatRoleBot {
			c.meta.RepoPath, c.meta.WorktreePath = cur.meta.RepoPath, cur.meta.WorktreePath
		}
	}
	a.bindNewChatHost(c, projectID, hostID)
	if a.localDocs == nil || c.meta.HostID == "" {
		a.notify("等待工作区连接后再创建会话", true)
		return
	}
	a.openNewChat(c)
}

func (a *App) openNewChat(c *chatState) {
	if c.meta.ProjectID == "" {
		a.lastNewChatHostID = c.meta.HostID
	}

	if !a.mobileMode {
		c.composer.restoreFocus = true
	}
	a.sidebarFilter = ""
	a.restoreChatID = ""
	if a.localDocs != nil {
		if err := a.localDocs.CreateChatRow(c.meta); err != nil {
			a.notify("创建会话失败："+err.Error(), true)
		} else {
			a.setSavedChat(c.meta)
		}
	}
	panelOpen, panelTab := a.git.open, a.inspector.tab
	a.stashActiveMirror()
	a.chats = append(a.chats, c)
	a.adoptEngineCatalog(c)
	a.loadActiveMirror(c)
	a.followProjectPanel(panelOpen, panelTab)
	a.syncChats()
	activeID := c.meta.ID
	queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
	a.persistActiveProject()
	a.saveChats()
	a.syncHostPanelsForActive()
	a.setWorkbenchPage(pageChat)
}

func (a *App) rebindChatHost(chatID, hostID string) {
	c := a.chatByID(chatID)
	if c == nil {
		return
	}
	hostID = a.rebindHostID(hostID)
	if c.meta.HostID == hostID {
		return
	}
	if a.localDocs == nil {
		a.notify("文档服务未就绪，无法更换 host", true)
		return
	}
	if err := a.localDocs.RebindChatHost(chatID, hostID); err != nil {
		a.notify("更换 host 失败："+err.Error(), true)
		return
	}
	a.applyChatHostBinding(c, hostID)
	a.saveChats()
}

func (a *App) rebindProjectHost(projectID, hostID string) {
	hostID = a.rebindHostID(hostID)
	if a.localDocs == nil {
		a.notify("文档服务未就绪，无法更换 host", true)
		return
	}
	moved, err := a.localDocs.RebindProjectHost(projectID, hostID)
	for _, id := range moved {
		if c := a.chatByID(id); c != nil {
			a.applyChatHostBinding(c, hostID)
		}
	}
	if len(moved) > 0 {
		a.saveChats()
	}
	if err != nil {
		a.notify("更换 host 失败："+err.Error(), true)
	}
}

func (a *App) rebindHostID(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return a.localExecutionHostID()
	}
	return hostID
}

func (a *App) applyChatHostBinding(c *chatState, hostID string) {
	if c == nil {
		return
	}
	hostChanged := a.chatHostChanged(c.meta.HostID, hostID)
	c.meta.HostID = hostID
	c.meta.Host = a.hostDisplayName(hostID)
	if hostChanged {

		c.meta.Engine = ""
		c.meta.SessionID = ""
		a.stopChat(c)
	}
	if c.meta.ID != a.activeChatID {
		return
	}
	a.syncRemoteChatLink()
	a.syncHostPanelsForActive()
}

func (a *App) chatHostChanged(before, after string) bool {
	before = strings.TrimSpace(before)
	if before == "" {
		before = a.localExecutionHostID()
	}
	return before != strings.TrimSpace(after)
}

func (a *App) bindNewChatHost(c *chatState, projectID, hostID string) {
	if c == nil {
		return
	}
	var name string
	switch {
	case projectID != "":
		if a.localDocs != nil {
			hostID, name = a.localDocs.ChatHostBinding(projectID)
		}
		if hostID == "" || hostID == a.localDeviceID() {
			if a.mobileMode {
				hostID = a.mobilePrimaryHostID()
			} else {
				hostID = a.localExecutionHostID()
			}
		}
		if name == "" {
			name = a.hostDisplayName(hostID)
		}
	case hostID == "":
		hostID = a.defaultChatHostID()
		name = a.hostDisplayName(hostID)
	default:
		name = a.hostDisplayName(hostID)
	}
	c.meta.HostID, c.meta.Host = hostID, name
}

func (a *App) chatIsRemote(c *chatState) bool {
	if c == nil {
		return false
	}
	return a.chatHostID(c) != ""
}

func (a *App) localDeviceID() string {
	if a.localDocs == nil {
		return ""
	}
	return a.localDocs.DeviceID()
}

func (a *App) hostDisplayName(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == a.localDeviceID() {
		return ""
	}
	for _, state := range a.remoteHostStates() {
		if state.HostID != hostID {
			continue
		}
		if name := strings.TrimSpace(state.Name); name != "" {
			return name
		}
		break
	}
	if a.localDocs != nil {
		if name := a.localDocs.HostName(hostID); name != "" {
			return name
		}
	}
	return hostID
}

func (a *App) defaultChatHostID() string {
	var newest *chatState
	for _, c := range a.chats {
		if c.meta.HostID == "" {
			continue
		}
		if newest == nil || newerChat(c, newest) {
			newest = c
		}
	}
	if newest != nil {
		return a.chatHostID(newest)
	}
	if id := a.lastNewChatHostID; id != "" && id != a.localDeviceID() {
		return id
	}
	if a.mobileMode {
		return a.mobilePrimaryHostID()
	}
	return a.localExecutionHostID()
}

func (a *App) deleteChat(id string) {

	if st := a.deleting[id]; st != nil {
		stopChatDeleteTimer(st)
		delete(a.deleting, id)
	}
	idx := -1
	for i, c := range a.chats {
		if c.meta.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	a.setChatUnread(id, false)
	a.restoreChatID = ""
	c := a.chats[idx]
	a.closeAllChatTerminals(c)
	a.closeBtw(c)
	a.stopChat(c)
	a.forgetChatPanels(c)
	a.cleanupChatWebAssets(id)
	delete(a.historyTried, id)

	neighbour := a.liveChatNeighbour(id)
	a.chats = append(a.chats[:idx], a.chats[idx+1:]...)

	wasActive := a.activeChatID == id
	if wasActive || len(a.chats) == 0 {
		if neighbour == nil {
			a.clearActiveChat()
		} else {
			a.activeChatID = ""
			nextID := neighbour.meta.ID
			a.loadActiveMirror(neighbour)
			queueSettings(func(s *settingsState) { s.ActiveChat = nextID })
			a.persistActiveProject()
			a.syncHostPanelsForActive()
		}
	} else {
		a.mirrorActive(a.active())
	}

	a.pruneChatRowState()
	delete(a.lastSavedChats, id)

	if a.localDocs != nil {
		if err := a.localDocs.RemoveChat(id); err != nil {
			a.enqueueLocalWriteOp(localWriteQueueEntry{Op: localWriteOpRemoveChat, ChatID: id})
		}
	} else if store := a.docStore(); store != nil {
		_ = store.RemoveChat(id)
	}
}

func (a *App) stopChat(c *chatState) {
	a.detachChatUI(c)
}

func (a *App) detachChatUI(c *chatState) {
	if c == nil {
		return
	}
	c.generation++
	a.expirePermissionCardsFor(c)
	c.commands = nil
	c.models = nil
	c.commandsLoaded = false
	c.modelsLoaded = false
	c.currentModel = ""
	c.modelWriteDone = nil
	c.modelPending = false
	c.modelError = ""
	c.sending = false
	c.agentStatus.tracker.Clear()
	c.agentStatus.expanded = false
	a.mirrorActive(c)
}

func chatAssistantFiles(c *chatState, text string) []chatFileRef {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return nil
	}
	return chatTextFiles(text)
}

func (a *App) appendChatItem(c *chatState, item ChatItem) {
	if c == nil {
		return
	}
	if item.Time.IsZero() {
		item.Time = time.Now()
	}
	if item.Kind == ChatAssistant || item.Kind == ChatTool {
		item.FileOrigin = a.chatFileOriginFor(c)
		if item.Kind == ChatAssistant {
			item.Files = chatAssistantFiles(c, item.Text)
		}
	}
	item.DocID = a.persistChatItem(c, item)
	if item.Kind == ChatUser && item.DocID != "" {
		item.ID = item.DocID
	}

	if item.DocID != "" {
		for i := range item.Images {
			img := &item.Images[i]
			if img.BlobID == "" && len(img.Data) > 0 {
				img.BlobID = chatBlobID(*img, i)
			}
		}
		for i := range item.Attachments {
			att := &item.Attachments[i]
			if att.BlobID == "" && len(att.Data) > 0 {
				att.BlobID = blobstore.ID(att.Data)
			}
			if att.Size == 0 {
				att.Size = int64(len(att.Data))
			}
		}
	}
	c.items = core.InsertTurnOrderedItem(c.items, item)

	c.meta.Updated = time.Now().UnixMilli()
	c.touchItems()
	a.mirrorActive(c)
}

func (a *App) persistChatItem(c *chatState, item ChatItem) string {
	if a.localDocs == nil || c == nil {
		return ""
	}
	if item.Kind == ChatRun || strings.HasPrefix(item.ID, historyRowPrefix) {
		return ""
	}
	if item.Kind == ChatNotice && isHistoryNoticeText(item.Text) {

		return ""
	}

	if item.DocID == "" {
		item.DocID = core.NewHexID(8)
	}

	createErr := a.localDocs.CreateChatRow(c.meta)
	if createErr != nil {
		if a.enqueueFailedChatWrites(c, item, true) {
			return item.DocID
		}
		a.notify("保存会话绑定失败："+createErr.Error(), true)
		return ""
	}

	docID, err := a.localDocs.AppendChatItem(c.meta.ID, item)
	if err != nil {
		if a.enqueueFailedChatWrites(c, item, false) {
			return item.DocID
		}
		a.notify("保存聊天记录失败："+err.Error(), true)
		return ""
	}
	return docID
}

// chatTextInlineMaxBytes is the largest user text carried inline in a chat
// item. Longer text is spilled to a text-file attachment (uploaded as a blob
// and referenced by path in the prompt) instead of being rejected, so the
// composer has no practical limit below the 32 MiB blob cap. The inline
// budget stays well under the 1 MiB RPC frame limit that chat.doc_append
// must fit through on the local-host path.
const chatTextInlineMaxBytes = 512 << 10

const chatLongTextAttachmentName = "长文本.txt"

func spillLongChatText(text string, attachments []ChatAttachment) (string, []ChatAttachment) {
	if len(text) <= chatTextInlineMaxBytes {
		return text, attachments
	}
	data := []byte(text)
	att := ChatAttachment{
		Name:      chatLongTextAttachmentName,
		MediaType: "text/plain",
		Size:      int64(len(data)),
		BlobID:    blobstore.ID(data),
		Data:      data,
	}
	preview := core.TruncateRunes(text, 1000) + i18n.T("\n\n… (full text is in the attached file)", "\n\n…（全文过长，已转为附件，请读取附件文件）")
	return preview, append([]ChatAttachment{att}, attachments...)
}

func (a *App) sendRemoteTurn(c *chatState, text string, images []ChatImage, attachments []ChatAttachment) {
	if c == nil || (strings.TrimSpace(text) == "" && len(images) == 0 && len(attachments) == 0) {
		return
	}
	if c.meta.HostID == "" || c.meta.HostID == a.localDeviceID() {
		a.bindNewChatHost(c, c.meta.ProjectID, a.localExecutionHostID())
		if c.meta.HostID == "" {
			a.notify("正在连接本机 host", true)
			return
		}
	}
	c.noteUsed()
	a.clearChatUnread(c.meta.ID)
	text, attachments = spillLongChatText(text, attachments)

	if strings.TrimSpace(text) != "" {
		a.setDerivedChatTitle(c, text)
	}
	a.appendUserDocFor(c, text, images, attachments, "")
	a.mirrorActive(c)
	a.saveChats()
}

func chatUserExecLabel(item ChatItem, health remoteChatHealth) (label, tip string) {
	if item.Kind != ChatUser {
		return "", ""
	}
	if !health.Online() {
		switch item.ExecState {
		case "done", "error", "interrupted":

		default:
			if health.Connecting() {
				label = i18n.T("Connecting", "连接中")
				tip = i18n.T("Connecting… queued", "连接中，上线后送达")
				if health.Err != "" {
					tip += i18n.T("\nLast error: ", "\n上次错误：") + health.Err
				}
				return label, tip
			}
			label = "等待 host"
			tip = "绑定的 host 离线；消息会在它上线后执行"
			if health.Err != "" {
				tip += "\n" + health.Err
			}
			if item.ExecError != "" {
				tip += "\n" + item.ExecError
			}
			return label, tip
		}
	}
	switch item.ExecState {
	case "":
		label, tip = "待同步", "尚未同步到绑定的 host"
	case "queued":
		label, tip = "排队中", "host 已收到，等待执行"
	case "waiting_blob":
		label, tip = "等待附件", "等待图片或附件到达 host"
	case "running":
		label, tip = "运行中", "host 正在执行"
	case "done":
		label, tip = "完成", "host 已完成"
	case "error":
		label, tip = "失败", "host 执行失败"
	case "interrupted":
		label, tip = "已中断", "执行被中断（host 重启或崩溃）"
	default:
		label = item.ExecState
	}
	if item.ExecError != "" && item.ExecState != "error" && item.ExecState != "interrupted" {
		tip += "\n" + item.ExecError
	}
	if (item.ExecState == "error" || item.ExecState == "interrupted") && item.ExecError != "" {
		tip += "\n" + item.ExecError
	}
	return label, tip
}

func (a *App) userMessageExecLabel(item ChatItem) (label, tip string) {
	c := a.active()
	if !a.chatIsRemote(c) {
		return "", ""
	}
	return chatUserExecLabel(item, a.remoteChatHealthForChat(c))
}

func chatUserRetryable(item ChatItem) bool {
	if item.Kind != ChatUser || item.DocID == "" {
		return false
	}
	return item.ExecState == "error" || item.ExecState == "interrupted"
}

func chatUserRetryBlockedTip(health remoteChatHealth) string {
	if health.Connecting() {
		return i18n.T("Connecting…", "连接中…")
	}
	if health.Err != "" {
		return i18n.T("Host offline: ", "主机离线：") + health.Err
	}
	return i18n.T("Host offline", "主机离线")
}

func (a *App) retryRemoteUserItem(c *chatState, item ChatItem) {
	if c == nil || !a.chatIsRemote(c) || !chatUserRetryable(item) {
		return
	}
	if a.localDocs == nil {
		a.appendRemoteNotice(c, "本地文档未打开，无法重试", true)
		return
	}
	if !a.remoteChatHealthForChat(c).Online() {
		a.appendRemoteNotice(c, "host 未连接，无法重试", true)
		return
	}
	attempt, err := a.localDocs.RetryChatItem(c.meta.ID, item.DocID)
	if err != nil {
		a.appendRemoteNotice(c, "重试失败："+err.Error(), true)
		return
	}
	if attempt == 0 {
		a.appendRemoteNotice(c, "这条消息已由 host 执行；失败后请重新发送", true)
		return
	}
	for i := range c.items {
		if c.items[i].DocID != item.DocID {
			continue
		}
		c.items[i].ExecState = ""
		c.items[i].ExecError = ""
		c.items[i].Undelivered = false
	}
	c.touchItems()
	a.mirrorActive(c)
}

func (a *App) appendUser(text string) {
	c := a.active()
	if c == nil {
		return
	}
	a.appendUserFor(c, text, nil)
}

func (a *App) appendUserFor(c *chatState, text string, images []ChatImage) string {
	return a.appendUserDocFor(c, text, images, nil, "")
}

func (a *App) appendUserDocFor(c *chatState, text string, images []ChatImage, attachments []ChatAttachment, itemID string) string {
	id := itemID
	if id == "" {
		c.seq++
		id = fmt.Sprintf("msg:%d", c.seq)
	}
	item := ChatItem{
		ID:          id,
		Kind:        ChatUser,
		Text:        text,
		Images:      images,
		Attachments: attachments,

		ExecState: "queued",
	}
	if itemID != "" {
		item.DocID = itemID
	}
	a.appendChatItem(c, item)
	return id
}

func (a *App) deriveChatTitle(c *chatState, text string) {
	if a.setDerivedChatTitle(c, text) {
		a.saveChats()
	}
}

func (a *App) setDerivedChatTitle(c *chatState, text string) bool {
	if c == nil || c.meta.TitleLocked || !isDefaultChatTitle(c.meta.Title) {
		return false
	}
	for _, item := range c.items {
		if item.Kind == ChatUser {
			return false
		}
	}
	title := shortChatTitle(text)
	if title == "" {
		return false
	}
	c.meta.Title = title
	c.meta.Updated = time.Now().UnixMilli()
	return true
}

func (a *App) chatProject() (Project, bool) {
	if c := a.active(); c != nil && c.meta.ProjectID != "" {
		return a.projectByID(c.meta.ProjectID)
	}
	return a.selectedProject()
}

func chatDisclosureAngle(open bool) float32 {
	if open {
		return 0
	}
	return -90
}

func chatHeaderAge(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}

	if at.After(now) {
		at = now
	}
	return relativeTime(at.Unix(), now)
}

func chatToolDisplayName(name string) string {
	runes := []rune(strings.TrimSpace(name))
	if len(runes) == 0 {
		return "tool"
	}
	var b strings.Builder
	b.Grow(len(name) + 4)
	for i, r := range runes {
		if r < 'A' || r > 'Z' {
			b.WriteRune(r)
			continue
		}

		prev := rune(0)
		if i > 0 {
			prev = runes[i-1]
		}
		if i > 0 && ((prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') ||
			(i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z')) {
			b.WriteByte('_')
		}
		b.WriteRune(r + ('a' - 'A'))
	}
	return b.String()
}

func chatToolVerbName(item ChatItem) string {
	return chatToolDisplayName(item.ToolName)
}

func chatToolFoldLine(item ChatItem) string {
	verb := chatToolVerbName(item)
	if strings.EqualFold(verb, "Bash") {
		if command := chatOutboxFirstLine(chatToolCommand(item)); command != "" {
			return command
		}
	}
	target := chatToolTarget(item)
	if target == "" || strings.EqualFold(target, verb) {
		return verb
	}
	return verb + " · " + target
}

func chatToolRowFoldLine(item ChatItem) string {
	line := chatToolFoldLine(item)
	if duration := chatToolDuration([]ChatItem{item}); duration != "" {
		line += " · " + duration
	}
	return line
}

func chatToolGroupFoldLine(tools []ChatItem) string {
	if len(tools) == 0 {
		return ""
	}
	line := chatToolFoldLine(tools[len(tools)-1])
	if len(tools) > 1 {
		line += fmt.Sprintf(" · %d 步", len(tools))
	}
	if duration := chatToolDuration(tools); duration != "" {
		line += " · " + duration
	}
	return line
}

func chatToolCommand(item ChatItem) string {
	if command, ok := chatToolInputString(item, "command", "commandline", "cmd"); ok {
		return command
	}
	return strings.TrimSpace(item.ToolDetail)
}

func chatToolTarget(item ChatItem) string {
	if path, ok := chatToolInputString(item, "file_path", "notebook_path", "path", "absolute_path", "target_file"); ok {
		return chatToolTargetBase(path)
	}
	if value, ok := chatToolInputString(item, "pattern", "query"); ok {
		return truncate(chatOutboxFirstLine(value), 48)
	}
	if value, ok := chatToolInputString(item, "url"); ok {
		return truncate(chatToolURLTarget(value), 48)
	}
	if value, ok := chatToolInputString(item, "command", "commandline", "cmd"); ok {
		return truncate(chatOutboxFirstLine(value), 72)
	}
	if value, ok := chatToolInputString(item, "description", "subject", "prompt"); ok {
		return truncate(chatOutboxFirstLine(value), 60)
	}

	if strings.EqualFold(item.ToolName, "Bash") || strings.EqualFold(item.ToolName, "run_command") {
		return truncate(chatOutboxFirstLine(item.ToolDetail), 72)
	}
	if detail := chatOutboxFirstLine(item.ToolDetail); detail != "" && !strings.HasPrefix(detail, "{") {
		if strings.ContainsAny(detail, `/\`) {
			return chatToolTargetBase(detail)
		}
		return truncate(detail, 60)
	}
	for _, file := range item.Files {
		if file.Path != "" {
			return chatToolTargetBase(file.Path)
		}
	}
	return ""
}

func chatToolTargetBase(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	base := filepath.Base(path)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return ""
	}
	if chatToolIndexFile(base) {
		if dir := filepath.Base(filepath.Dir(path)); dir != "." && dir != string(filepath.Separator) && dir != "" {
			return truncate(chatToolTargetDir(dir), 48)
		}
	}
	return truncate(base, 48)
}

func chatToolTargetDir(dir string) string {
	const marker = "--claude-worktrees-"
	if i := strings.LastIndex(dir, marker); i >= 0 {
		if rest := strings.TrimSpace(dir[i+len(marker):]); rest != "" {
			return rest
		}
	}
	return dir
}

func chatToolIndexFile(name string) bool {
	switch strings.ToLower(name) {
	case "readme", "readme.md", "skill.md", "claude.md", "agents.md":
		return true
	}
	return false
}

func chatToolURLTarget(raw string) string {
	value := strings.TrimSpace(raw)
	if i := strings.Index(value, "://"); i >= 0 {
		value = value[i+3:]
	}
	if i := strings.IndexAny(value, "?#"); i >= 0 {
		value = value[:i]
	}
	value = strings.TrimSuffix(value, "/")
	parts := strings.Split(value, "/")
	if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
		return last
	}
	return value
}

func normalizeChatToolInput(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}

func chatToolInputObject(item ChatItem) map[string]any {
	if raw := normalizeChatToolInput(item.ToolInput); len(raw) > 0 {
		var object map[string]any
		if json.Unmarshal(raw, &object) == nil && len(object) > 0 {
			return object
		}
	}
	detail := strings.TrimSpace(item.ToolDetail)
	if strings.HasPrefix(detail, "{") {
		var object map[string]any
		if json.Unmarshal([]byte(detail), &object) == nil && len(object) > 0 {
			return object
		}
	}
	return nil
}

func chatToolInputString(item ChatItem, keys ...string) (string, bool) {
	object := chatToolInputObject(item)
	for _, key := range keys {
		for name, raw := range object {
			if !strings.EqualFold(name, key) {
				continue
			}
			if value, ok := raw.(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value), true
			}
		}
	}
	return "", false
}

func chatToolRawInput(item ChatItem) string {
	raw := normalizeChatToolInput(item.ToolInput)
	if len(raw) == 0 {
		if detail := strings.TrimSpace(item.ToolDetail); strings.HasPrefix(detail, "{") {
			raw = []byte(detail)
		}
	}
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	if json.Indent(&buf, raw, "", "  ") != nil {
		out := strings.TrimSpace(string(raw))
		if out == "null" || out == "{}" {
			return ""
		}
		return out
	}
	out := strings.TrimSpace(buf.String())
	if out == "null" || out == "{}" {
		return ""
	}
	return out
}

func chatToolExpandedInput(item ChatItem) string {
	if strings.EqualFold(item.ToolName, "Bash") || strings.EqualFold(item.ToolName, "run_command") {
		if command := strings.TrimSpace(chatToolCommand(item)); command != "" && command != "null" {
			return command
		}
	}
	if raw := chatToolRawInput(item); raw != "" {
		return raw
	}
	if detail := strings.TrimSpace(item.ToolDetail); detail != "" && detail != "null" && !strings.HasPrefix(detail, "{") {
		return detail
	}
	return ""
}

func chatToolDuration(tools []ChatItem) string {
	if len(tools) == 0 {
		return ""
	}
	for _, tool := range tools {
		if !tool.ToolDone {
			return ""
		}
	}
	start := tools[0].Time
	end := tools[len(tools)-1].ToolEnd
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return ""
	}
	return chatDurationLabel(end.Sub(start))
}

func chatDurationLabel(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	switch {
	case d < time.Second:
		ms := d.Milliseconds()
		if ms < 100 {
			ms = 100
		}
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
}

func chatToolFailureLine(tools []ChatItem) string {
	for _, tool := range tools {
		if !tool.ToolDone || tool.ToolOK {
			continue
		}
		if strings.EqualFold(tool.ToolName, "Bash") {
			if command := chatOutboxFirstLine(chatToolCommand(tool)); command != "" {
				return chatToolVerbName(tool) + " " + command
			}
		}
		if line := chatToolFoldLine(tool); line != "" {
			return line
		}
	}
	return ""
}

func chatToolFailureTime(tools []ChatItem) time.Time {
	for _, tool := range tools {
		if tool.ToolDone && !tool.ToolOK && !tool.Time.IsZero() {
			return tool.Time
		}
	}
	return time.Time{}
}

func chatLiveToolID(items []ChatItem, working bool) string {
	if !working {
		return ""
	}
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Subagent {
			continue
		}
		switch item.Kind {
		case ChatTool:
			return item.ID
		case ChatPermission:
			if item.PermissionState == permissionPending {
				return ""
			}
		case ChatUser, ChatAssistant:
			return ""
		}
	}
	return ""
}

func (a *App) liveToolID() string {
	return chatLiveToolID(a.chat, a.remoteChatWorking(a.active()))
}

func chatToolStateLabel(item ChatItem, live bool) string {
	switch {
	case !item.ToolDone && (item.ToolUnknown || !live):
		return i18n.T("Unknown", "未知")
	case !item.ToolDone:
		return i18n.T("Running", "运行中")
	case !item.ToolOK:
		return i18n.T("Failed", "失败")
	default:
		return ""
	}
}

type chatParkedEvent struct {
	Name   string
	State  string
	Active bool
	Failed bool
	Raw    string
}

func chatParkedEventOf(text string) (chatParkedEvent, bool) {
	raw := strings.TrimSpace(text)
	const prefix = "[event] parked wait "
	if !strings.HasPrefix(raw, prefix) {
		return chatParkedEvent{}, false
	}
	rest := raw[len(prefix):]
	var address, state string
	switch {
	case strings.Contains(rest, " is "):
		if i := strings.Index(rest, " is "); i > 0 {
			address = strings.TrimSpace(rest[:i])
			after := rest[i+len(" is "):]
			if j := strings.Index(after, " (turn "); j >= 0 {
				state = after[:j]
			} else if j := strings.IndexByte(after, '.'); j >= 0 {
				state = after[:j]
			}
		}
	case strings.Contains(rest, " ended turn "):
		if i := strings.Index(rest, " ended turn "); i > 0 {
			address = strings.TrimSpace(rest[:i])
			after := rest[i+len(" ended turn "):]
			if j := strings.Index(after, " ("); j >= 0 {
				state = after[j+2:]
				if k := strings.IndexByte(state, ')'); k >= 0 {
					state = state[:k]
				}
			}
		}
	default:
		if i := strings.IndexByte(rest, ' '); i > 0 {
			address = strings.TrimSpace(rest[:i])
		}
	}

	name := ""
	if i := strings.Index(rest, " Name: "); i >= 0 {
		name = rest[i+len(" Name: "):]
		if j := strings.Index(name, ". Read the resource first"); j >= 0 {
			name = name[:j]
		} else if j := strings.IndexByte(name, '.'); j >= 0 {
			name = name[:j]
		}
		name = strings.TrimSpace(name)
	}
	if name == "" {
		name = address
	}
	if name == "" {
		name = "worker"
	}
	label, failed := chatParkedStateLabel(state)
	active := false
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "blocked", "waiting", "needs_input", "working", "running":
		active = true
	}
	return chatParkedEvent{Name: name, State: label, Active: active, Failed: failed, Raw: raw}, true
}

func chatParkedStateLabel(state string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "done", "finished", "complete", "completed", "success", "succeeded", "ok":
		return "完成", false
	case "error", "failed", "failure", "interrupted":
		return i18n.T("Failed", "失败"), true
	case "lost":
		return "已丢失", true
	case "removed":
		return "已移除", true
	case "blocked", "waiting", "needs_input":
		return "等待", false
	case "working", "running":
		return i18n.T("Running", "运行中"), false
	case "":
		return "已结束", false
	default:
		return state, false
	}
}

func chatRunStateLabel(r Run) string {
	if r.Status == "blocked" {
		switch r.StatusKind {
		case "permission":
			return "等待批准"
		case "question":
			return "等待回答"
		case "auth":
			return "等待登录"
		}
		return "阻塞"
	}
	switch r.Status {
	case "working":
		return i18n.T("Running", "运行中")
	case "done":
		return "完成"
	case "finished":
		return "已结束"
	case "error":
		return i18n.T("Failed", "失败")
	case "lost":
		return "已丢失"
	case "removed":
		return "已移除"
	default:
		return "未知"
	}
}

func chatAgeTip(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.Local().Format("2006-01-02 15:04")
}

func chatToolGroupCounts(tools []ChatItem) (running, failed, unknown int) {
	for _, tool := range tools {
		switch {
		case tool.ToolDone && !tool.ToolOK:
			failed++
		case tool.ToolDone:
		case tool.ToolUnknown:
			unknown++
		default:
			running++
		}
	}
	return running, failed, unknown
}

func chatToolGroupFailureLabel(failed int) string {
	if failed <= 0 {
		return ""
	}
	return fmt.Sprintf("%d 个失败", failed)
}

func chatToolGroupFailureTip(tools []ChatItem) string {
	var lines []string
	for _, tool := range tools {
		if !tool.ToolDone || tool.ToolOK {
			continue
		}
		line := chatToolVerbName(tool)
		if detail := chatOutboxFirstLine(tool.ToolDetail); detail != "" {
			if line != "" {
				line += " "
			}
			line += detail
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func chatOutboxStatus(chat *chatState) (label, tip string) {
	if chat == nil || !chat.sending {
		return "", ""
	}
	return "发送中", "正在发送最新一条消息"
}

func chatOutboxFirstLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	r := []rune(text)
	if len(r) > 72 {
		return string(r[:72]) + "…"
	}
	return text
}
