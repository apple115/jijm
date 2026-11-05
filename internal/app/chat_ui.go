package app

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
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
	a.orch = c.orch
	a.orchErr = c.orchErr
	a.orchStarting = c.orchStarting
	a.orchWorking = c.orchWorking
	a.orchActing = c.orchActing
	a.orchQueued = c.orchQueued
	a.sending = c.sending
	a.sessionID = c.meta.SessionID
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
	c.list = a.chatList
}

// persistActiveProject mirrors the active chat's project into the legacy
// settings field. A chat without a project writes "", so a restart cannot
// revive the project of the chat that was active before it.
func (a *App) persistActiveProject() {
	c := a.active()
	if c == nil {
		return
	}
	id := c.meta.ProjectID
	queueSettings(func(s *settingsState) { s.SelectedProject = id })
}

// loadActiveMirror installs a chat as the active one, including its draft
// and its list position.
func (a *App) loadActiveMirror(c *chatState) {
	if c == nil {
		return
	}
	a.activeChatID = c.meta.ID
	a.chat = c.items
	a.orch = c.orch
	a.orchErr = c.orchErr
	a.orchStarting = c.orchStarting
	a.orchWorking = c.orchWorking
	a.orchActing = c.orchActing
	a.orchQueued = c.orchQueued
	a.sending = c.sending
	a.draft = c.draft
	a.draftImages = c.images
	a.sessionID = c.meta.SessionID
	a.selectedProjectID = c.meta.ProjectID
	a.chatList = c.list
	a.resetChatList()
	// Switching chat may leave open states for rows that no longer exist.
	a.pruneToolGroups()
}

// resetChatList points the conversation list at the active chat's items
// while keeping its scroll position.
func (a *App) resetChatList() {
	a.chatList.Key = func(i int) any { return chatRowKey(a.chat, i) }
	a.chatList.FollowEnd = true
	a.chatList.FollowAnimation = &ui.Smooth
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

// reloadChats re-reads after a reconnect even when the version is
// unchanged, then merges the result with the local list.
func (a *App) reloadChats() { a.fetchChats(loadAlways) }

// fetchChats reads jijm.chats in the background. mode decides whether an
// already loaded list is read again and whether an unchanged version is
// installed anyway.
func (a *App) fetchChats(mode docLoadMode) {
	if a.chatsLoading {
		return
	}
	client := a.docStore()
	if client == nil || (mode == loadOnce && a.chatsLoaded) {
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
				// loading flag and the document state.
				return
			}
			a.chatsLoading = false
			if a.docStore() != client {
				// The hc client changed while the read ran. This document
				// and its version belong to the old server; installing
				// them would make the next write target the new server
				// with old state.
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
				return
			}
			a.chatsLoadErrShown = false
			switch {
			case !a.chatsLoaded:
				a.applyLoadedChats(chats, version)
			case mode == loadAlways || version != a.chatsVersion:
				a.applyReloadedChats(chats, version)
			}
		})
	}()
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
	local := a.chatMetas()
	merged, conflicts := mergeDocList(a.chatsBaseline, local, remote, chatID)
	added := a.adoptChatMetas(merged, local)
	a.chatsVersion = version
	a.chatsBaseline = cloneChats(remote)

	for _, id := range added {
		if c := a.chatByID(id); c != nil {
			a.replayChatHistory(c)
		}
	}
	changed := !sameDocList(merged, remote, chatID)
	if len(a.chats) == 0 {
		a.chats = []*chatState{
			a.freshChatState(defaultChatTitle(1), a.selectedProjectID),
		}
		changed = true
	}
	if c := a.active(); c != nil {
		a.loadActiveMirror(c)
		a.startChatOrchestrator(c)
		// The writer goroutine only receives plain data: c.meta may be
		// replaced by a reconcile while the patch is still queued.
		activeID := c.meta.ID
		queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
		a.persistActiveProject()
	}
	a.syncChats()
	a.syncOrchestratorProject()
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
	for _, meta := range merged {
		seen[meta.ID] = true
		if c := previous[meta.ID]; c != nil {
			// A local edit made after the merge snapshot is not part of
			// it. Keep it; the dirty flag queues another save.
			if sentMeta, ok := sentByID[meta.ID]; ok && c.meta != sentMeta {
				states = append(states, c)
				continue
			}
			c.meta = meta
			states = append(states, c)
			continue
		}
		c := &chatState{meta: meta}
		c.list.FollowEnd = true
		c.list.FollowAnimation = &ui.Smooth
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
	// selectedProjectID may hold the legacy settings value (or a project
	// chosen before the document arrived); loadActiveMirror overwrites it
	// with the chat's own binding.
	legacyProject := a.selectedProjectID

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
			c.list.FollowEnd = true
			c.list.FollowAnimation = &ui.Smooth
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
	a.stashActiveMirror()
	a.loadActiveMirror(c)

	// Upgrade from the single-chat settings: only the default chat made
	// from an empty document inherits selected_project. A chat already in
	// the document keeps its own (possibly empty) binding.
	if emptyDoc && c.meta.ProjectID == "" && legacyProject != "" {
		c.meta.ProjectID = legacyProject
		a.selectedProjectID = legacyProject
		a.saveChats()
	}
	// The same rule for the session id: the legacy value seeds the first
	// chat, then lives on that chat.
	if emptyDoc && c.meta.SessionID == "" && a.restoreSessionID != "" {
		c.meta.SessionID = a.restoreSessionID
		a.sessionID = c.meta.SessionID
		a.saveChats()
	}
	a.restoreSessionID = ""
	a.persistActiveProject()

	a.syncChats()
	a.startChatOrchestrator(c)
	// Replay each restored chat's Claude transcript in the background. A
	// chat whose project document has not arrived yet retries on
	// selection.
	for _, chat := range a.chats {
		a.replayChatHistory(chat)
	}
	// Drop a chat project the document no longer lists, then make an idle
	// sidecar carry the project that survived.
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
	a.syncGitPanel()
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
	chats := a.chatMetas()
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
				if !sameDocList(result.Items, chats, chatID) {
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
						a.startChatOrchestrator(c)
						activeID := c.meta.ID
						queueSettings(func(s *settingsState) {
							s.ActiveChat = activeID
						})
						a.persistActiveProject()
					}
					a.syncChats()
					a.syncOrchestratorProject()
					a.syncGitPanel()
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
	if c == nil || c.meta.ID == a.activeChatID {
		return
	}
	a.stashActiveMirror()
	a.restoreChatID = ""

	a.loadActiveMirror(c)
	activeID := c.meta.ID
	queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
	a.persistActiveProject()
	a.startChatOrchestrator(c)
	a.replayChatHistory(c)
	// The chat may have been in the background while its project was
	// deleted or changed. Replace an idle sidecar before the person types
	// into a conversation still bound to the old cwd.
	a.syncChatOrchestratorProject(c)
	a.syncGitPanel()
}

// newChat appends a chat that inherits the active project and activates
// it.
func (a *App) newChat() {
	projectID := a.selectedProjectID
	if c := a.active(); c != nil {
		projectID = c.meta.ProjectID
	}
	c := a.freshChatState(defaultChatTitle(len(a.chats)+1), projectID)
	a.restoreChatID = ""
	a.stashActiveMirror()
	a.chats = append(a.chats, c)
	a.loadActiveMirror(c)
	a.syncChats()
	activeID := c.meta.ID
	queueSettings(func(s *settingsState) { s.ActiveChat = activeID })
	a.persistActiveProject()
	a.saveChats()
	a.startChatOrchestrator(c)
	a.syncGitPanel()
}

// deleteChat closes one chat's sidecar and removes its metadata. Workers
// stay alive in hc. Deleting the active chat selects a neighbour, and an
// empty list grows a fresh default chat.
func (a *App) deleteChat(id string) {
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
	a.restoreChatID = ""
	c := a.chats[idx]
	a.stopChat(c)
	a.forgetChatPanels(c)
	delete(a.historyTried, id)
	a.chats = append(a.chats[:idx], a.chats[idx+1:]...)

	wasActive := a.activeChatID == id
	if len(a.chats) == 0 {
		a.chats = []*chatState{a.freshChatState(defaultChatTitle(1), a.selectedProjectID)}
		wasActive = true
	}
	if wasActive {
		next := idx
		if next >= len(a.chats) {
			next = len(a.chats) - 1
		}
		if next < 0 {
			next = 0
		}
		a.activeChatID = ""
		nextChat := a.chats[next]
		nextID := nextChat.meta.ID
		a.loadActiveMirror(nextChat)
		queueSettings(func(s *settingsState) { s.ActiveChat = nextID })
		a.persistActiveProject()
		a.startChatOrchestrator(nextChat)
		a.syncGitPanel()
	} else {
		a.mirrorActive(a.active())
	}
	a.pruneToolGroups()
	a.saveChats()
}

// stopChat closes a chat's sidecar without touching its workers. The
// generation bump makes the closing session's late callbacks harmless.
func (a *App) stopChat(c *chatState) {
	if c == nil {
		return
	}
	c.generation++
	c.commands = nil
	c.models = nil
	c.commandsLoaded = false
	c.modelsLoaded = false
	c.currentModel = ""
	c.modelWriteDone = nil
	old := c.orch
	c.orch = nil
	c.orchStarting = false
	c.orchWorking = false
	c.orchActing = false
	c.sending = false
	c.sendingGen = 0
	c.pending = nil
	c.orchQueued = 0
	c.orchProjectID = ""
	a.mirrorActive(c)
	if old != nil {
		go func() { _ = old.Close() }()
	}
}

// appendChatItem appends one row and mirrors an active chat.
func (a *App) appendChatItem(c *chatState, item ChatItem) {
	if c == nil {
		return
	}
	c.items = append(c.items, item)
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

func (a *App) appendUserFor(c *chatState, text string, images []ChatImage) string {
	c.seq++
	id := fmt.Sprintf("msg:%d", c.seq)
	a.appendChatItem(c, ChatItem{
		ID:     id,
		Kind:   ChatUser,
		Text:   text,
		Images: images,
	})
	return id
}

// deriveChatTitle replaces a default "chat N" with the first message. It
// is called before the message is appended, and only when this is the
// chat's first person message.
func (a *App) deriveChatTitle(c *chatState, text string) {
	if c == nil || !isDefaultChatTitle(c.meta.Title) {
		return
	}
	for _, item := range c.items {
		if item.Kind == ChatUser {
			return
		}
	}
	title := shortChatTitle(text)
	if title == "" {
		return
	}
	c.meta.Title = title
	a.saveChats()
}

// chatsBar is the tab row above the chat header. Each tab is its title
// (data) plus a close glyph; the right side adds a chat.
func (a *App) chatsBar(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(2).Padding(4, 8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		for _, chat := range a.chats {
			a.chatTab(c, chat)
		}
		ui.Spacer(c)
		iconButton(c, iconPlus, "new chat", "新建聊天", false, a.newChat)
	})
}

func (a *App) chatTab(c *ui.Context, chat *chatState) {
	t := c.Theme()
	active := chat.meta.ID == a.activeChatID
	color := t.TextMuted
	if active {
		color = t.Accent
	}

	ui.Row(c).Gap(0).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c).Padding(4, 8).Radius(6).Gap(6).
			Label("chat tab " + chat.meta.Title).
			Tooltip(chat.meta.Title).Children(func() {
			ui.Text(c, chat.meta.Title).FontSize(11).TextColor(color).SingleLine()
		})
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("重命名").Chosen() {
				a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
			}
			m.Separator()
			if m.Item("删除").Chosen() {
				a.requestDeleteChat(chat.meta.ID)
			}
		})
		if active {
			b.Background(t.Surface)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.DoubleClicked() {
			a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		} else if b.Clicked() {
			a.selectChat(chat.meta.ID)
		}
		// A background chat's sidecar can be gone or failed; the tab must
		// say so without the title having to carry an error message.
		if tip, lost := chatOrchAlert(chat); lost {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Danger).
				Label("chat error " + chat.meta.Title).Tooltip(tip)
		}
		iconButton(c, iconEsc, "close chat "+chat.meta.Title, "关闭聊天",
			false, func() { a.requestDeleteChat(chat.meta.ID) })
	})
}

// chatOrchAlert reports whether a chat's sidecar is missing or failed, and
// the tooltip that explains it. A chat that never started anything has no
// error to show.
func chatOrchAlert(c *chatState) (string, bool) {
	if c == nil || c.orch != nil || c.orchStarting {
		return "", false
	}
	if c.orchErr != "" {
		return c.orchErr, true
	}
	if len(c.items) > 0 || len(c.pending) > 0 {
		return "Claude 编排器未运行", true
	}
	return "", false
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
