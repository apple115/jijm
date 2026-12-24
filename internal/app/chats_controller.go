package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/core"

	"jijm/internal/i18n"
)

// mirrorActive copies one chat's runtime into the App-level fields the
// view and old single-chat call sites read. The active chat is the only
// one whose state is mirrored; a background chat keeps its own.
//
// draft is intentionally not mirrored: the composer writes into a.draft
// between frames, and a streaming event must not overwrite what the
// person is typing.
func (a *App) mirrorActive(c *chatState) {
	if c == nil || a.activeChatID != c.meta.ID {
		return
	}
	a.chat = c.items
	a.sending = c.sending
	a.selectedProjectID = c.meta.ProjectID
}

// stashActiveMirror saves the live composer draft and list position into
// the chat currently shown. Every path that swaps the mirror calls it
// first, so switching back finds the text the person was typing.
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

// persistActiveProject mirrors the active chat's project into the legacy
// settings field. A chat without a project writes "", so a restart cannot
// revive the project of the chat that was active before it.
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

// loadActiveMirror installs a chat as the active one, including its draft
// and its list position.
func (a *App) loadActiveMirror(c *chatState) {
	if c == nil {
		return
	}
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
	// Switching chat may leave open states for rows that no longer exist.
	a.pruneChatRowState()
	if a.localDocs != nil {
		// Pin the shown chat's document against LRU eviction; a remote chat
		// id simply never matches a resident document. Not gated on switched:
		// the restored startup chat is installed by assigning activeChatID
		// first, so its first loadActiveMirror sees switched=false.
		a.localDocs.SetActiveChatDoc(c.meta.ID)
	}
	if switched {
		// Pictures belong to the chat that showed them; give the previous
		// chat's decoded bytes back now rather than at the next eviction.
		a.releaseChatImageCaches()
		a.applyChatPanel(c, prev)
	}
	// The live link follows the active chat: a remote chat opens one, any
	// other chat closes the previous chat's link.
	a.syncRemoteChatLink()
}

// resetChatList points the conversation list at the active chat's items
// while keeping its scroll position.
func (a *App) resetChatList() {
	a.resetChatListView(func(i int) any { return chatRowKey(a.chat, i) })
}

// includeUnlabelledRuns is the pre-load compatibility rule: until
// jijm.chats answers, the active chat also owns runs without jijm.chat,
// matching the original single-conversation view. Once the document is
// loaded, routing is strictly by label.
func (a *App) includeUnlabelledRuns(c *chatState) bool {
	return !a.chatsLoaded && c != nil && c.meta.ID == a.activeChatID
}

// syncChats rebuilds every chat's run cards from the global run list. It
// never removes messages.
func (a *App) syncChats() {
	for _, c := range a.chats {
		items, changed := syncChatItems(c.items, a.runs, c.meta.ID, a.includeUnlabelledRuns(c))
		if changed {
			c.items = items
			c.touchItems()
		}
	}
	if c := a.active(); c != nil {
		a.chat = c.items
	}
}

// loadChats reads jijm.chats in the background once a connection is up.
func (a *App) loadChats() { a.fetchChats(loadOnce) }

// refreshChats is the 30s reconcile path: it always reads the document and
// installs it only when the version moved, so a write from another
// instance shows up without overriding local state every tick.
func (a *App) refreshChats() { a.fetchChats(loadOnChange) }

// refreshChatsThen reads the document like refreshChats and runs after on
// the UI thread once the newest read has been installed. A workspace change
// uses it so a queued executor turn starts under the mode the document just
// brought, not the old one.
func (a *App) refreshChatsThen(after func()) { a.fetchChatsThen(loadOnChange, after) }

// reloadChats re-reads after a reconnect even when the version is
// unchanged, then merges the result with the local list.
func (a *App) reloadChats() { a.fetchChats(loadAlways) }

// fetchChats reads jijm.chats in the background. mode decides whether an
// already loaded list is read again and whether an unchanged version is
// installed anyway.
func (a *App) fetchChats(mode docLoadMode) { a.fetchChatsThen(mode, nil) }

// fetchChatsThen is fetchChats with a completion hook. A call that arrives
// while a read is in flight is coalesced into one follow-up read, so a
// document change during a load is not lost; after waits for that follow-up
// too. All callbacks run on the UI thread.
func (a *App) fetchChatsThen(mode docLoadMode, after func()) {
	if a.chatsLoading {
		if mode > a.chatsLoadAgain {
			a.chatsLoadAgain = mode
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
		chats, version, err := LoadChats(ctx, client)
		a.submit(func() {
			if a.chatsLoadSeq != seq {
				// A reconnect started a newer read; that read owns the
				// loading flag and the document state. Its completion runs
				// the callbacks queued here.
				return
			}
			a.chatsLoading = false
			if a.docStore() != client {
				// The hc client changed while the read ran. This document
				// and its version belong to the old server; installing
				// them would make the next write target the new server
				// with old state.
				a.finishChatsLoad(after)
				return
			}
			if err != nil {
				// One notice per failure streak; the next connect or
				// reconcile calls loadChats again because chatsLoaded stays
				// false.
				if !a.chatsLoadErrShown {
					a.chatsLoadErrShown = true
					a.notify("读取聊天列表失败："+err.Error(), true)
				}
				a.finishChatsLoad(after)
				return
			}
			a.chatsLoadErrShown = false
			switch {
			case !a.chatsLoaded:
				a.applyLoadedChats(chats, version)
			case mode == loadAlways || version != a.chatsVersion:
				a.applyReloadedChats(chats, version)
			}
			a.finishChatsLoad(after)
		})
	}()
}

// finishChatsLoad runs this read's completion hooks after any coalesced
// follow-up read. The follow-up inherits the callbacks, so a workspace change
// during a load still pumps only after its mode has been installed.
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

// resetChatDocuments forgets what was read from the previous document
// server. A path change points hc at a different server with its own
// jijm.chats; keeping chatsLoaded or the old version and merge base would
// let a write carry old-server chats and a stale CAS token into it.
func (a *App) resetChatDocuments() {
	a.chatsLoaded = false
	a.chatsVersion = 0
	a.chatsBaseline = nil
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
	// In-flight reads and writes from the old client are superseded: the
	// epoch makes their callbacks stop without touching the new state.
	a.chatsLoadSeq++
	a.chatsSaveSeq++
	a.historyTried = make(map[string]bool)
}

// applyReloadedChats installs a document read after a reconnect or a
// version change. Local chats and edits made since the last load survive
// through the same three-way merge the write path uses: both sides'
// additions stay, and a same-id change on both sides resolves to the
// remote copy.
func (a *App) applyReloadedChats(remote []Chat, version uint64) {
	a.stashActiveMirror()
	local := a.ChatMetas()
	merged, conflicts := core.MergeChats(a.chatsBaseline, local, remote)
	added := a.adoptChatMetas(merged, local)
	a.chatsVersion = version
	a.chatsBaseline = cloneChats(remote)

	for _, id := range added {
		if c := a.chatByID(id); c != nil {
			a.replayChatHistory(c)
		}
	}
	changed := !core.SameDocList(merged, remote, chatID, sameChat)
	if len(a.chats) == 0 {
		keep := a.freshChatState(defaultChatTitle(1), a.selectedProjectID)
		a.bindNewChatHost(keep, keep.meta.ProjectID, "")
		a.chats = []*chatState{keep}
		changed = true
	}
	if c := a.active(); c != nil {
		a.loadActiveMirror(c)
		// The writer goroutine only receives plain data: c.meta may be
		// replaced by a reconcile while the patch is still queued.
		activeID := c.meta.ID
		queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
		a.persistActiveProject()
	}
	a.syncChats()
	a.syncGitPanel()
	if conflicts > 0 {
		a.notify("聊天列表已与远端合并，冲突项以远端为准", false)
	}
	if changed {
		a.saveChats()
	}
}

// adoptChatMetas installs merged metadata while preserving each chat's
// runtime state (sidecar, messages, draft). A chat absent from merged but
// present in sent was removed by the merge; a chat made after sent was
// captured is not part of this merge and stays.
func (a *App) adoptChatMetas(merged, sent []Chat) (added []string) {
	sentByID := make(map[string]Chat, len(sent))
	for _, m := range sent {
		sentByID[m.ID] = m
	}
	previous := make(map[string]*chatState, len(a.chats))
	for _, c := range a.chats {
		previous[c.meta.ID] = c
	}

	states := make([]*chatState, 0, len(merged)+1)
	seen := make(map[string]bool, len(merged))
	// A mode change that arrives only through the document (a replica's
	// write, or a chip change whose live link was down) must still reach a
	// running sidecar. Runtime chip changes take the direct path; this is
	// the reconcile fallback.
	var modeChanged []*chatState
	// A synced row can move a chat to another host. The runtime has to
	// follow after the install: a local sidecar cannot run remote work, and
	// the active chat's live link has to point at the new host.
	var hostMoved []*chatState
	workspaceMoved := map[string]bool{}
	for _, meta := range merged {
		seen[meta.ID] = true
		if c := previous[meta.ID]; c != nil {
			// A local edit made after the merge snapshot is not part of
			// it. Keep it; the dirty flag queues another save.
			if sentMeta, ok := sentByID[meta.ID]; ok && c.meta != sentMeta {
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
		if _, wasSent := sentByID[c.meta.ID]; wasSent {
			// The merge removed this chat. Stop its sidecar and drop the
			// view state bound to it; a removed chat must not keep
			// running a worker turn or an attached terminal panel.
			a.stopChat(c)
			a.forgetChatPanels(c)
			delete(a.historyTried, c.meta.ID)
			continue
		}
		states = append(states, c)
		seen[c.meta.ID] = true
	}
	a.chats = states
	for _, c := range modeChanged {
		a.writeRemoteChatPermissionMode(c, permissionModeForChat(c.meta))
	}
	if len(hostMoved) > 0 {
		for _, c := range hostMoved {
			// The row moved this chat to another host: the runtime state
			// bound to the previous one cannot answer for it.
			a.stopChat(c)
		}
		// applyReloadedChats starts the active chat right after this, so the
		// live link must already name the new host. The session is not
		// cleared here: RepairChatSessionHosts may be moving the row back to
		// the host that owns its session.
		a.syncRemoteChatLink()
	}
	if active := a.active(); active != nil && workspaceMoved[active.meta.ID] {
		// A workspace change arriving through the document (a replica's
		// write) moves the same panels a local picker change does.
		a.applyChatWorkspace(active)
		if a.gitReadsActive() {
			a.loadGit()
		}
		a.syncHostPanelsForActive()
		a.publishUI()
	}
	return added
}

// applyLoadedChats installs the document's chats. An empty document keeps
// the in-memory default and writes it, so the first run has something to
// resume later.
func (a *App) applyLoadedChats(loaded []Chat, version uint64) {
	a.chatsLoaded = true
	a.chatsVersion = version
	// The document as read is the merge base for a later conflict; the
	// in-memory chats appended below are local additions, not baseline.
	a.chatsBaseline = cloneChats(loaded)

	// The composer draft lives in a.draft until a swap stashes it; capture
	// it now so a startup placeholder the person typed into counts as used
	// and is merged rather than dropped.
	a.stashActiveMirror()

	emptyDoc := len(loaded) == 0
	if emptyDoc {
		// There is no document to restore, so the chats in memory are the
		// only copy. Keep every one of them, not only the active tab.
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

	// A chat made or messaged before the document arrived has no entry in
	// it yet. Keep the chat and its sidecar (stopping it would orphan the
	// workers labelled with its id) and merge it into the list; the save
	// below writes it into the document. The untouched startup placeholder
	// is the exception: on a document with chats of its own it would
	// otherwise reappear on every launch.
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
	// A saved active chat that was archived while jijm was away opens onto
	// the visible list instead; the archive page can still open it.
	if chatArchived(c) {
		if next := a.newestUnarchivedChat(); next != nil {
			c = next
			a.activeChatID = next.meta.ID
		}
	}
	// The restored chat was already the active id before load, so the
	// switch path did not run. Apply the card once with the same rule
	// selectChat uses: a bot chat opens on its board, and any other chat
	// starts folded. A chat whose panel was already remembered (a later
	// document reload) keeps what the person left. This runs before the
	// stash, which would otherwise mark the fresh panel as remembered.
	if !c.panel.remembered {
		a.applyChatPanel(c, nil)
	}
	a.stashActiveMirror()
	a.loadActiveMirror(c)

	a.persistActiveProject()

	a.syncChats()
	// Replay each restored chat's Claude transcript in the background. A
	// chat whose project document has not arrived yet retries on
	// selection.
	for _, chat := range a.chats {
		a.replayChatHistory(chat)
	}
	// Drop a chat project the document no longer lists.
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
	// A notification click that arrived before the document could not find
	// its chat; now that the chats are installed it can switch to it.
	a.applyPendingReveal()
}

// saveChats serializes the metadata to jijm.chats in the background. One
// save runs at a time; a change made meanwhile marks the list dirty and is
// written by the next save.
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
	chats := a.ChatMetas()
	// The untouched startup chat stays out of the workspace document: a
	// started sidecar or its failure notice is not the person using the
	// chat. noteUsed clears the placeholder when they type, rename or
	// configure it, so a message sent before the document arrives is never
	// lost.
	held := false
	kept := chats[:0]
	for _, meta := range chats {
		if c := a.chatByID(meta.ID); c != nil && c.placeholder {
			held = true
			continue
		}
		kept = append(kept, meta)
	}
	chats = kept
	if held && len(chats) == 0 && len(a.chatsBaseline) == 0 {
		return
	}
	version := a.chatsVersion
	baseline := cloneChats(a.chatsBaseline)
	a.chatsSaving = true
	a.chatsDirty = false
	seq := a.chatsSaveSeq + 1
	a.chatsSaveSeq = seq

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		result, err := SaveChats(ctx, client, chats, version, baseline)
		a.submit(func() {
			if a.chatsSaveSeq != seq {
				// A reconnect or a newer save owns the state now; this
				// result must not clear or overwrite it.
				return
			}
			a.chatsSaving = false
			if a.docStore() != client {
				// The hc client changed under the write. Its version and
				// items belong to the old server; keep the local change
				// dirty for the new document instead of adopting them.
				a.chatsDirty = true
				return
			}
			if err == nil {
				a.chatsVersion = result.Version
				a.chatsBaseline = cloneChats(result.Items)
				if !core.SameDocList(result.Items, chats, chatID, sameChat) {
					activeID := a.activeChatID
					added := a.adoptChatMetas(result.Items, chats)
					for _, id := range added {
						if c := a.chatByID(id); c != nil {
							a.replayChatHistory(c)
						}
					}
					if c := a.active(); c != nil {
						if activeID == c.meta.ID {
							// Same chat: keep the live composer draft.
							a.mirrorActive(c)
						} else {
							a.loadActiveMirror(c)
						}
						activeID := c.meta.ID
						queueSettings(func(s *settingsState) {
							s.ActiveChat = activeID
						})
						a.persistActiveProject()
					}
					a.syncChats()
					a.syncOrchestratorProject()
					if !a.chatIsRemote(a.active()) {
						a.syncGitPanel()
					}
				}
				if result.Conflicts > 0 {
					a.notify("聊天列表已与远端合并，冲突项以远端为准", false)
				}
				a.chatsSaveRetried = false
				if a.chatsDirty {
					a.chatsDirty = false
					a.saveChats()
				}
				return
			}
			// The change is still unsaved. Retry once after a short delay;
			// a second failure stays dirty and tells the person.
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
					// Only clear the handle this callback owns: a superseded
					// timer must not orphan its replacement.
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

// selectChat makes one chat active. Other chats' sidecars keep running;
// only the view switches. A chat whose sidecar never started gets one now.
func (a *App) selectChat(id string) {
	c := a.chatByID(id)
	if c == nil || a.chatDeleting(id) {
		return
	}
	if ChatRoleOf(c.meta) == ChatRoleBot {
		a.settingsOpen = false
	}
	a.workbenchPage = pageChat
	a.clearChatUnread(id)
	// Choosing a conversation from the live sidebar leaves the archive page,
	// the same way it returns from any other page into the conversation.
	if a.archive.open {
		a.closeArchive()
	}
	if c.meta.ID == a.activeChatID {
		if a.workspace.open {
			a.setWorkspaceOpen(false)
			a.publishUI()
		}
		return
	}
	// The Memory page belongs to the bot chat it was opened from. Leaving
	// that chat closes the page rather than reopening it later behind a
	// different conversation.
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

	// A remote chat never runs here. A sidecar still attached from before
	// the binding arrived is closed before the view switches to it.
	if a.chatIsRemote(c) {
		a.stopChat(c)
	}
	a.loadActiveMirror(c)
	// A switch is how a person arrives to type: the composer takes the
	// keyboard on the next frame rather than leaving it nowhere.
	if !a.mobileMode {
		c.composer.restoreFocus = true
	}
	activeID := c.meta.ID
	queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
	a.persistActiveProject()
	a.replayChatHistory(c)
	a.syncHostPanelsForActive()
}

func (a *App) newChatProjectID() string {
	if c := a.active(); c != nil && !c.placeholder {
		if project, ok := a.projectByID(c.meta.ProjectID); !ok || !project.BotHome {
			return c.meta.ProjectID
		}
		// A standalone bot's home is storage for its own conversation, not
		// a place for the person's new chats.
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

// Create directly without switching projects first. General chats have no
// project host to inherit, so ask only when there is more than one host.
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

// newChatHostOptions is the picker's list: the default host first, then
// this machine, then every paired host.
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

// chooseNewChatHost creates the projectless chat on the chosen host. An
// offline host is a valid choice: the chat and its messages are local
// writes and queue until that host returns.
func (a *App) chooseNewChatHost(hostID string) {
	a.newChatHostPicker = false
	a.newChatWithHost("", hostID)
}

// newChatOrDeny keeps Cmd+N's prompt meaning while an approval waits and
// starts a conversation in the active project otherwise. The project comes
// from the active chat, so the new conversation stays where the person is
// working.
func (a *App) newChatOrDeny() {
	if chat := a.active(); chat != nil {
		if _, ok := firstPendingPermission(chat); ok {
			a.answerPendingPermission(false)
			return
		}
	}
	a.newChat()
}

// newChatWithHost creates a chat bound to hostID. A chat with a project
// always inherits the project's host (spec 5); hostID decides only a
// projectless chat. The workspace row, host binding included, is written
// before the chat can receive its first document item, so the first sync
// already routes that document to the chosen host.
func (a *App) newChatWithHost(projectID, hostID string) {
	if a.stopping {
		return
	}
	c := a.freshChatState(defaultChatTitle(len(a.chats)+1), projectID)
	// A new chat in the same project starts in the workspace the person is
	// already looking at, so a multi-repo Work project does not drop back to
	// its container root on every New chat.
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
	// A new chat exists to be typed into; hand it the keyboard directly.
	if !a.mobileMode {
		c.composer.restoreFocus = true
	}
	a.sidebarFilter = ""
	a.restoreChatID = ""
	if a.localDocs != nil {
		if err := a.localDocs.CreateChatRow(c.meta); err != nil {
			a.notify("创建会话失败："+err.Error(), true)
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

// rebindChatHost moves one chat to another host. The workspace row is
// written before the in-memory binding changes, so a sync session started by
// the write already routes the chat to its new host. The active chat's live
// link follows: a remote binding closes any local sidecar and opens the
// link, a local binding closes the link and starts the sidecar.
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

// rebindProjectHost moves a project and the chats that follow it to another
// host. Chats bound to a different host stay where their work lives.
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

// rebindHostID resolves an empty choice to this machine, the only host an
// empty binding can mean.
func (a *App) rebindHostID(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return a.localExecutionHostID()
	}
	return hostID
}

// applyChatHostBinding updates one chat after its row moved and makes the
// runtime follow. A chat executed on another host never keeps a local
// sidecar; the active chat's live link is pointed at the new host's chat, or
// released while its connection stays alive.
func (a *App) applyChatHostBinding(c *chatState, hostID string) {
	if c == nil {
		return
	}
	hostChanged := a.chatHostChanged(c.meta.HostID, hostID)
	c.meta.HostID = hostID
	c.meta.Host = a.hostDisplayName(hostID)
	if hostChanged {
		// A saved SDK session belongs to the host the chat leaves and v1 has
		// no session migration; the next start there must be fresh. The
		// workspace document carries that clear (RebindChatHost wrote it), so
		// only the in-memory copy is dropped here. Engine selection does not
		// migrate either: a host runs Claude, so the chat comes back as a
		// Claude chat.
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

// chatHostChanged reports whether a binding change really moves a chat. An
// empty binding is this device for rows written before chat bindings
// existed, so an explicit "local" choice on such a row is not a move.
func (a *App) chatHostChanged(before, after string) bool {
	before = strings.TrimSpace(before)
	if before == "" {
		before = a.localExecutionHostID()
	}
	return before != strings.TrimSpace(after)
}

// bindNewChatHost fills a fresh chat's initial host binding. A project
// chat follows its project; a projectless chat follows the explicit choice
// or the last used host. The local host's display name stays empty. A later
// explicit rebind is the only thing that changes it.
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

// chatIsRemote reports that c runs on a host link rather than in this process.
// The shell never executes a chat itself, so this is true whenever a host is
// known for the chat; before a workspace and a host endpoint are open there is
// no link to route through and callers read what this process can see itself.
func (a *App) chatIsRemote(c *chatState) bool {
	if c == nil {
		return false
	}
	return a.chatHostID(c) != ""
}

// localDeviceID is this install's host id; empty when the document service
// has not opened (the chat then stays local).
func (a *App) localDeviceID() string {
	if a.localDocs == nil {
		return ""
	}
	return a.localDocs.DeviceID()
}

// hostDisplayName names one host for the UI: empty for this device, the
// workspace host row's name when it has synced, the pairing name otherwise,
// and the raw id as the last resort.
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

// defaultChatHostID is the last used host: the newest live chat carries an
// explicit binding now, so its host id is exactly that. Without one the
// local device is the default.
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

// deleteChat closes one chat's sidecar and removes its metadata. Workers
// stay alive in hc. Deleting the active chat selects a neighbour, and an
// empty list grows a fresh default chat.
func (a *App) deleteChat(id string) {
	// A direct call (a merge removed the chat, a test, or the tick that
	// applies a confirmed delete) owns the removal; pending state for this
	// id must not outlive it.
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
	delete(a.historyTried, id)
	// The landing chat is picked while the deleted row still sits in its
	// sidebar group, so the choice stays in that group; the flat list
	// index is storage order, and its neighbour can belong to an unrelated
	// project (see liveChatNeighbour).
	neighbour := a.liveChatNeighbour(id)
	a.chats = append(a.chats[:idx], a.chats[idx+1:]...)

	wasActive := a.activeChatID == id
	if wasActive || len(a.chats) == 0 {
		nextChat := neighbour
		if nextChat == nil {
			// Its group (or the whole list) is gone: a fresh default in
			// the deleted chat's project keeps the composer where the
			// person was, instead of teleporting into another project's
			// first chat. selectedProjectID still mirrors the deleted
			// active chat here.
			nextChat = a.freshChatState(defaultChatTitle(1), a.selectedProjectID)
			a.bindNewChatHost(nextChat, nextChat.meta.ProjectID, "")
			a.chats = append(a.chats, nextChat)
		}
		a.activeChatID = ""
		nextID := nextChat.meta.ID
		a.loadActiveMirror(nextChat)
		queueSettings(func(s *settingsState) { s.ActiveChat = nextID })
		a.persistActiveProject()
		a.syncHostPanelsForActive()
	} else {
		a.mirrorActive(a.active())
	}
	// The person's terminals belong to the sidebar, not to a chat: deleting a
	// conversation never ends one.
	a.pruneChatRowState()
	a.saveChats()
	// The tombstone lives in the document library: saveChats' DocSet
	// already writes chat.delete ops for the removed row when the
	// local host answers, and RemoveChat writes the same op directly.
	// When the local host is unreachable the durable local write
	// queue replays it on recovery; sync then carries the tombstone
	// to the bound host like any workspace op.
	if a.localDocs != nil {
		if err := a.localDocs.RemoveChat(id); err != nil {
			a.enqueueLocalWriteOp(localWriteQueueEntry{Op: localWriteOpRemoveChat, ChatID: id})
		}
	}
}

// stopChat forgets a chat's runtime: its live controls, permission cards and
// agent status. The generation bump makes the host's late answers harmless.
func (a *App) stopChat(c *chatState) {
	a.detachChatUI(c)
}

// detachChatUI makes a chat's runtime state harmless and detaches it from the
// view. A stopped chat can never answer an approval or question card.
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

// chatAssistantFiles is the file chips an assistant row derives from its
// own words. A bot chat derives none: its conversation is the bot talking,
// and a token like origin/master or /Applications/jijm.app in inline code is
// a name, not a document. Only the person's own chat and the work chats mine
// their assistant prose for references.
func chatAssistantFiles(c *chatState, text string) []chatFileRef {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return nil
	}
	return chatTextFiles(text)
}

// appendChatItem appends one row and mirrors an active chat. The row is
// written to the chat document first so the id it returns is durable; a
// persistence failure is reported but never drops the row from the screen.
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
	// A persisted attachment now has a durable copy in the document's blob
	// store. Its content address is what the view resolves once the UI-thread
	// decode is gone; the live row keeps Data too, for the turn and for
	// chat.image. An unpersisted row (no document layer, or a failed write)
	// has no address the store can answer.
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
	// The chat list orders by last activity, including mobile snapshots.
	c.meta.Updated = time.Now().UnixMilli()
	c.touchItems()
	a.mirrorActive(c)
}

// persistChatItem writes one new row to its chat document and returns the
// document item id. Run cards are rebuilt from the live run list, and
// transcript rows belong to a replay, so neither is conversation content.
func (a *App) persistChatItem(c *chatState, item ChatItem) string {
	if a.localDocs == nil || c == nil {
		return ""
	}
	if item.Kind == ChatRun || strings.HasPrefix(item.ID, historyRowPrefix) {
		return ""
	}
	if item.Kind == ChatNotice && isHistoryNoticeText(item.Text) {
		// A replay failure notice (history-not-loaded or not-synced)
		// describes a read, not the conversation; writing it would
		// make it outlive the failure it reports.
		return ""
	}
	// Assign the durable document id before the first write attempt:
	// when the local host is unreachable the write is queued with this
	// id (local_write_queue.go) and the replay applies the same id, so
	// the row lands exactly once instead of being lost or duplicated.
	if item.DocID == "" {
		item.DocID = core.NewHexID(8)
	}
	// The workspace row, host binding included, must land before the first
	// document item: a sync session routes the chat document by that
	// binding (spec 5/7). This covers the implicit creation paths (startup
	// placeholder, delete default) that do not go through newChatWithHost.
	createErr := a.localDocs.CreateChatRow(c.meta)
	if createErr != nil {
		if a.enqueueFailedChatWrites(c, item, true) {
			return item.DocID
		}
		a.notify("保存会话绑定失败："+createErr.Error(), true)
		return ""
	}
	// Keep the chats-save baseline in lockstep with rows this path
	// persists directly: without the entry, the first saveChats merge
	// sees the chat as created on both sides and a remote-wins
	// resolution can drop local field edits made since (the
	// auto-title derived on the first send).
	if a.chatsLoaded {
		inBaseline := false
		for _, base := range a.chatsBaseline {
			if base.ID == c.meta.ID {
				inBaseline = true
				break
			}
		}
		if !inBaseline {
			if meta, ok := a.localDocs.ChatMeta(c.meta.ID); ok {
				a.chatsBaseline = append(cloneChats(a.chatsBaseline), meta)
			}
		}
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

// sendRemoteTurn appends the person's row to the chat document and stops.
// The bound host claims the row once the document syncs; nothing executes
// or queues on this machine.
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
	// A new turn never un-archives a chat (spec 2026-12-24 §5.1): an
	// archived conversation stays archived, with its activity only
	// marked in the archive view. Restoring is an explicit un-archive.
	if strings.TrimSpace(text) != "" {
		a.setDerivedChatTitle(c, text)
	}
	a.appendUserDocFor(c, text, images, attachments, "")
	a.mirrorActive(c)
	a.saveChats()
}

// chatUserExecLabel is one person's row state in a remote chat: the
// document's exec state (spec 9), or the host status while the row has no
// recorded result yet. The same remote-chat status the panels draw decides
// whether the row waits for an offline host or for a link still connecting.
// A failure or interruption keeps the host's error in the tooltip.
func chatUserExecLabel(item ChatItem, health remoteChatHealth) (label, tip string) {
	if item.Kind != ChatUser {
		return "", ""
	}
	if !health.Online() {
		switch item.ExecState {
		case "done", "error", "interrupted":
			// A recorded result stays true even while the host is away.
		default:
			if health.Connecting() {
				label = i18n.T("Connecting", "连接中")
				tip = i18n.T("Connecting to host; messages deliver once connected", "正在连接 host，连接后消息会送到")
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

// userMessageExecLabel is the state line a person's row draws. Only a
// remote chat shows one: a local turn's progress is already the sidecar's
// spinner and its undelivered mark.
func (a *App) userMessageExecLabel(item ChatItem) (label, tip string) {
	c := a.active()
	if !a.chatIsRemote(c) {
		return "", ""
	}
	return chatUserExecLabel(item, a.remoteChatHealthForChat(c))
}

// chatUserRetryable reports whether one row is a person's message that the
// bound host reported as failed or interrupted, and that a manual retry can
// queue again (spec 9). Only a row with a chat-document id can be retried:
// the retry is an item.retry document op, not a live call, so a row that
// exists only in a live projection has nothing to write it to.
func chatUserRetryable(item ChatItem) bool {
	if item.Kind != ChatUser || item.DocID == "" {
		return false
	}
	return item.ExecState == "error" || item.ExecState == "interrupted"
}

// chatUserRetryBlockedTip says why the retry control waits: a connecting host
// is not offline, and an offline one carries its last error when it has one.
func chatUserRetryBlockedTip(health remoteChatHealth) string {
	if health.Connecting() {
		return i18n.T("Connecting to host; retry once connected", "正在连接 host，连上后才能重试")
	}
	if health.Err != "" {
		return i18n.T("Host offline; cannot retry: ", "host 离线，无法重试：") + health.Err
	}
	return i18n.T("Host offline; cannot retry", "host 离线，无法重试")
}

// retryRemoteUserItem queues one failed or interrupted row again by writing
// item.retry into the chat document; the bound host consumes it and runs the
// same item with an incremented attempt, so the message is never copied. The
// retry needs the host: an offline link leaves the row alone and says so,
// exactly like an approval the desktop cannot deliver.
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

// appendUser adds the person's message to the active conversation.
func (a *App) appendUser(text string) {
	c := a.active()
	if c == nil {
		return
	}
	a.appendUserFor(c, text, nil)
}

// appendUserFor appends one person's row typed on this desktop.
func (a *App) appendUserFor(c *chatState, text string, images []ChatImage) string {
	return a.appendUserDocFor(c, text, images, nil, "")
}

// appendUserDocFor appends one person's row. itemID, when set, is the phone's
// document item id and becomes both the row id and its document id, so a
// re-sent queued message maps to the row the host already holds.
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
		// A send is a deposit for the bound host's executor: stamp it
		// queued at the source (the one sending semantics — the store
		// writes it into the append batch, the bound host claims it
		// after sync). History/replay rows never come through here.
		ExecState: "queued",
	}
	if itemID != "" {
		item.DocID = itemID
	}
	a.appendChatItem(c, item)
	return id
}

// deriveChatTitle replaces a default "chat N" with the first message. It
// is called before the message is appended, and only when this is the
// chat's first person message.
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

// chatProject returns the active chat's project, tolerating the legacy
// selected_project mirror an old settings file may have restored before
// the chat document arrives.
func (a *App) chatProject() (Project, bool) {
	if c := a.active(); c != nil && c.meta.ProjectID != "" {
		return a.projectByID(c.meta.ProjectID)
	}
	return a.selectedProject()
}

// chatDisclosureAngle turns the down chevron into the chat's one
// disclosure arrow: right while closed, down while open. A collapsible row
// that draws its own arrow passes iconDown and this angle, so expanding
// rotates the same glyph instead of swapping it and the arrow keeps one
// position in the row.
func chatDisclosureAngle(open bool) float32 {
	if open {
		return 0
	}
	return -90
}

// chatHeaderAge is the one relative format a transcript timestamp uses:
// now, 5m, 3h, 2d, 4w, 6mo, 1y. The absolute time stays in chatAgeTip, so
// a tooltip can still name the exact moment. A zero time means the row
// recorded none.
func chatHeaderAge(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	// A clock that jumped backwards must not read as a negative age; the
	// row is still "now".
	if at.After(now) {
		at = now
	}
	return relativeTime(at.Unix(), now)
}

// chatToolDisplayName is a tool name as the UI reads it. Engines disagree on
// case and shape — Claude sends Read and WebFetch, agy read_file and
// run_command — so every name shows in one shape: lower case words joined by
// "_".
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
		// Read keeps no word break, WebFetch and NotebookEdit gain one, and an
		// acronym such as MCPFetch breaks before the word after it.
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

// chatToolVerbName is the tool name as the expanded row's heading shows it.
// It is a name, not a sentence.
func chatToolVerbName(item ChatItem) string {
	return chatToolDisplayName(item.ToolName)
}

// chatToolFoldLine is one tool call's collapsed line: the verb and a short
// target. Bash speaks its command; every other tool names what it acted on.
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

// chatToolRowFoldLine is a lone call's line with its own duration.
func chatToolRowFoldLine(item ChatItem) string {
	line := chatToolFoldLine(item)
	if duration := chatToolDuration([]ChatItem{item}); duration != "" {
		line += " · " + duration
	}
	return line
}

// chatToolGroupFoldLine is a folded run's line: the last call says what the
// run was doing, the count says how many steps it took, and the span says
// how long it ran. A run with no final duration simply omits it.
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

// chatToolCommand is the Bash command itself. The raw input keeps the whole
// command even when the stored detail line was shortened for the document.
func chatToolCommand(item ChatItem) string {
	if command, ok := chatToolInputString(item, "command", "commandline", "cmd"); ok {
		return command
	}
	return strings.TrimSpace(item.ToolDetail)
}

// chatToolTarget is the short object of a non-Bash call: a basename, a
// pattern, a description, or the first file the row already tracked. Raw
// JSON never becomes the target.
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
	// A shell's detail is its command, not a path, so it never loses its head
	// to the basename below.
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

// chatToolTargetBase names a file by its basename. An index or instruction
// file is better named by its folder: reading a worktree's README is about
// the worktree, not the word README.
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

// chatToolTargetDir shortens a Claude worktree folder to the worktree's own
// name: ...--claude-worktrees-ipad-sketch-works reads as ipad-sketch-works.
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

// chatToolURLTarget keeps the last path segment of a URL, which is the part
// a person recognizes; a bare host stays whole.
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

// normalizeChatToolInput drops the JSON null a cached projection wrote for a
// row whose input was absent. Unmarshal of a stored null into RawMessage
// yields the literal bytes "null", which must never be drawn as input.
func normalizeChatToolInput(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}

// chatToolInputObject parses the call's input. The raw input is complete;
// the detail line is the fallback for an older row.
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

// chatToolInputString reads the first string argument among keys. Keys match
// case-insensitively because engines disagree: Claude writes file_path, agy
// writes Path and CommandLine.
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

// chatToolRawInput is the complete input as indented JSON, for the expanded
// row only.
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

// chatToolExpandedInput is the readable body of an expanded tool row: the
// full command for a shell, otherwise the full input as indented JSON.
// ToolDetail is the fallback for older rows that never kept raw input.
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

// chatToolDuration is the span a call or a folded run took. A run with a
// call still working, or a row whose result recorded no finish time, has no
// final duration and draws none rather than guessing one.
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

// chatDurationLabel is the compact duration a fold line shows: 0.4s, 12s,
// 13m, 2h, 3d. It never invents a unit it does not have.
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

// chatToolFailureLine is the one command a failure card names: Bash keeps
// its command word, every other tool its verb and target.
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

// chatToolFailureTime is the first failed call's start, so the card's age
// matches the failure it names.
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
		return i18n.T("Unknown status", "状态未知")
	case !item.ToolDone:
		return i18n.T("Running", "运行中")
	case !item.ToolOK:
		return i18n.T("Failed", "失败")
	default:
		return ""
	}
}

// chatParkedEvent is a raw [event] parked wait turn translated into the
// words the transcript shows. Raw stays available for the tooltip.
type chatParkedEvent struct {
	Name   string
	State  string
	Failed bool
	Raw    string
}

// chatParkedEventOf recognizes the supervisor's parked-wait turn. The
// generated text is the contract with park_wake.go; a line with the prefix
// but an unexpected shape is still a machine event, never person prose.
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
	return chatParkedEvent{Name: name, State: label, Failed: failed, Raw: raw}, true
}

// chatParkedStateLabel maps the supervisor's state word onto the product's.
// A turn that reports no state still says it ended.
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

// chatRunStateLabel names a worker's state in the transcript's vocabulary.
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

// chatAgeTip is the hover text behind chatHeaderAge: the absolute local
// time with its year, so the relative label is never the only copy.
func chatAgeTip(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.Local().Format("2006-01-02 15:04")
}

// chatToolGroupCounts counts what a folded tool group's header has to say
// without opening it: calls that failed, are still running, or were
// replayed with no recorded result. chat_rows.go's boolean status cannot
// answer "2 个失败", and a collapse must not hide how many calls failed.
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

// chatToolGroupFailureLabel names a collapsed group's failures, or "" when
// every call succeeded. The number is the point: one failure and five do
// not deserve the same glyph.
func chatToolGroupFailureLabel(failed int) string {
	if failed <= 0 {
		return ""
	}
	return fmt.Sprintf("%d 个失败", failed)
}

// chatToolGroupFailureTip lists the failed calls, one per line, so the
// pointer can tell which ones they were without opening the group. Each
// line is the tool and its command, the same pair its opened row shows.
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

// chatOutboxStatus is what the composer's outbox chip says: 发送中 while a
// worker launch from this composer is still being handed to hc. A remote
// chat's own turns are the host's business, so its queue never shows here.
func chatOutboxStatus(chat *chatState) (label, tip string) {
	if chat == nil || !chat.sending {
		return "", ""
	}
	return "发送中", "正在发送最新一条消息"
}

// chatOutboxFirstLine is the one line a queue tooltip shows for a message:
// its first non-empty line, with runs of spaces folded and a long line cut
// at 72 runes so the tooltip stays readable.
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
