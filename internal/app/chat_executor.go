package app

import (
	"fmt"
	"sort"
	"time"

	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/doc"
)

// The host document executor (spec 8.4/9). It turns user items that reached a
// chat document into ordinary turns of that chat's sidecar: one turn at a
// time per chat, in document (HLC) order. All state here is UI-thread only.
//
// The document is the queue. A trigger only asks "what can run now"; before a
// turn starts the item is re-read, its host binding and exec state are checked
// again, and item.exec=running is written under the document service's lock.
// That claim is what makes a concurrent chat.send for the same item id safe.

type chatExecState = core.ChatExecState
type chatExecTurn = core.ChatExecTurn

var newChatExecState = core.NewChatExecState

const chatExecBlobWaitTimeout = core.ChatExecBlobWaitTimeout

// chatExecNow and chatExecBlobTimer are the clock seams for the blob timeout.
// Tests replace the timer with one they fire by hand, so the suite never
// sleeps for the real window.
var (
	chatExecNow       = time.Now
	chatExecBlobTimer = func(d time.Duration, fn func()) { time.AfterFunc(d, fn) }
)

// installChatExecutor connects the document service to this executor and
// pumps every chat this host owns. Sync apply, snapshot import and a stored
// picture call back later; nothing polls the filesystem. The list comes from
// the workspace rows, so it never loads a chat document by itself.
func (a *App) installChatExecutor(svc *localDocsService) {
	if svc == nil {
		return
	}
	a.installChatExecutorAtStart(svc, svc.ExecChatIDs())
}

// installChatExecutorAtStart connects the document service and pumps the
// chats a startup scan already found runnable, so opening the workspace costs
// one document walk instead of a second full scan. Candidates are
// deduplicated and pumped in chat-id order.
func (a *App) installChatExecutorAtStart(svc *localDocsService, candidates []string) {
	if svc == nil {
		return
	}
	a.bindChatExec(svc)
	svc.SetDocumentChangeHook(a.onLocalDocumentChanged)
	svc.SetChatPrunedHook(a.onRemoteChatDeleted)
	ids := append([]string(nil), candidates...)
	sort.Strings(ids)
	a.submit(func() {
		if a.localDocs == nil || a.stopping {
			return
		}
		seen := make(map[string]bool, len(ids))
		for _, chatID := range ids {
			if seen[chatID] {
				continue
			}
			seen[chatID] = true
			a.pumpChatExec(chatID)
		}
	})
}

func (a *App) bindChatExec(svc *localDocsService) {
	a.chatExec.Bind(svc, core.ChatExecEffects{
		Chat: func(chatID string) bool {
			return a.execChatState(chatID) != nil
		},
		Begin: func(chatID string, item ChatExecItem, turn *chatExecTurn) {
			c := a.chatByID(chatID)
			if c == nil {
				c = a.execChatState(chatID)
			}
			if c == nil {
				a.chatExec.Settle(chatID, turn, "error", "chat_not_loaded")
				return
			}
			a.beginChatExecTurn(c, item, turn)
		},
		StateWritten: func(chatID, itemID, state string, attempt int, errText string) {
			c := a.chatByID(chatID)
			if c == nil {
				return
			}
			a.updateChatExecRow(c, itemID, state, attempt, errText)
			a.mirrorActive(c)
		},
		Released: func(chatID string) {
			if c := a.chatByID(chatID); c != nil {
				a.mirrorActive(c)
			}
		},
		BlobWanted: a.announceBlobWanted,
		Schedule: func(d time.Duration, fn func()) {
			chatExecBlobTimer(d, fn)
		},
		Post: a.submit,
		Pump: a.pumpChatExec,
		StoreError: func(err error) {
			a.notify("保存执行状态失败："+err.Error(), true)
		},
		Now: func() time.Time { return chatExecNow() },
		CanExpire: func() bool {
			return a.localDocs != nil && !a.stopping
		},
	})
}

// onRemoteChatDeleted stops a chat a peer tombstoned. The local delete path
// stops the sidecar before it writes the tombstone; this is the counterpart
// for a delete that arrived through sync, so the deleted chat cannot keep
// running a turn until the chat-list reconcile (spec 8.3/9). It runs on the UI
// thread, and only a chat with a live sidecar or a claimed executor turn has
// anything to stop.
func (a *App) onRemoteChatDeleted(chatID string) {
	a.submit(func() {
		c := a.chatByID(chatID)
		if c == nil {
			return
		}
		if c.orch == nil && a.chatExec.Active[chatID] == nil {
			return
		}
		a.stopChat(c)
	})
}

// onLocalDocumentChanged schedules one executor scan. A workspace change or
// the open-time call scans every locally bound chat; a chat document scans
// just that chat.
func (a *App) onLocalDocumentChanged(docID string) {
	if docID != "" {
		if chatID, ok := syncChatID(docID); ok && isMainGroupChatID(chatID) {
			a.submit(func() { a.onMainGroupDocumentChanged() })
			return
		}
	}
	a.submit(func() {
		if a.localDocs == nil || a.stopping {
			return
		}
		if a.guiClient {
			if docID == "" || docID == syncWorkspaceDoc {
				a.refreshProjects()
				a.refreshChats()
			} else if chatID, ok := syncChatID(docID); ok {
				a.refreshChatDocProjection(chatID)
			}
			return
		}
		a.mobileStateChanged()
		if docID == "" || docID == syncWorkspaceDoc {
			// A synced row may carry a host binding a replica invented while it
			// lacked the row. Move such a chat back to its session's owner
			// before any executor claim, so a remote transcript is never
			// resumed here. The scan is a no-op once every row matches, and the
			// open-time call already reported the count, so a sync stays quiet.
			if _, err := a.localDocs.RepairChatSessionHosts(); err != nil {
				a.notify("恢复会话的 host 归属失败："+err.Error(), true)
			}
			// A synced mode or host binding is chat metadata, not only exec
			// state. Install the document's list before pumping so a queued
			// turn cannot start under the previous permission mode. The read
			// is coalesced with any load already in flight, and a sync batch
			// triggers at most one.
			a.refreshChatsThen(a.pumpAllChatExec)
			return
		}
		if chatID, ok := syncChatID(docID); ok {
			// A synced row and its exec state live in the document. Refresh an
			// open projection before the executor scan so the person sees the
			// host's reply without switching chats or restarting.
			a.refreshChatDocProjection(chatID)
			a.pumpChatExec(chatID)
		}
	})
}

func (a *App) pumpAllChatExec() {
	if a.localDocs == nil {
		return
	}
	for _, chatID := range a.localDocs.ExecChatIDs() {
		a.pumpChatExec(chatID)
	}
}

// pumpChatExec starts the next runnable item of one chat, if the chat is
// idle. Later items stay in the document queue: only one turn is active per
// chat, and the next pump comes from turn_end or another document change.
func (a *App) pumpChatExec(chatID string) {
	if a.guiClient || a.localDocs == nil || a.stopping || a.runCtx == nil {
		return
	}
	if a.chatExec.Active[chatID] != nil {
		return
	}
	c := a.execChatState(chatID)
	if c == nil {
		return
	}
	// A live chat.send turn owns the sidecar; finishFlushFor or the send
	// callback pumps again when it releases.
	if c.sending || c.flushing || c.orchStarting || a.chatTurnInFlight(c) {
		return
	}
	a.chatExec.Pump(chatID)
}

// beginChatExecTurn queues the claimed item as the chat's next turn through
// the same pending/flush path chat.send uses, so streaming output, tools,
// approvals and hc workers behave identically.
func (a *App) beginChatExecTurn(c *chatState, item ChatExecItem, turn *chatExecTurn) {
	images, err := a.loadChatExecImages(item.Blobs)
	if err != nil {
		a.settleChatExecTurn(c, turn, "error", err.Error())
		return
	}
	a.ensureChatExecRow(c, item, turn.Attempt)
	// A queued phone turn is a continuation: an archived chat must become
	// visible again before the item runs, so work is never hidden.
	a.unarchiveChatForTurn(c)
	c.resultErrorShown = false
	c.orchWorking = true
	c.orchErr = ""
	c.sending = true
	c.sendingGen = c.generation
	c.pending = append(c.pending, pendingTurn{
		text: item.Text, images: images, id: item.ItemID, exec: turn,
	})
	a.mirrorActive(c)
	if c.orch != nil {
		a.flushChatPending(c, c.orch, c.generation)
		return
	}
	a.startChatOrchestrator(c)
	// startChatOrchestrator bumps the generation; the flush that delivers
	// this turn runs under the new one.
	c.sendingGen = c.generation
}

// loadChatExecImages reads the bytes of an item's attachments. The blob gate
// ran before the claim, so a failure here is a race with a damaged store and
// becomes an error the person can retry.
func (a *App) loadChatExecImages(blobs []doc.BlobRef) ([]ChatImage, error) {
	if len(blobs) == 0 {
		return nil, nil
	}
	out := make([]ChatImage, 0, len(blobs))
	for _, blob := range blobs {
		data, err := a.localDocs.Blob(blob.BlobID)
		if err != nil {
			return nil, fmt.Errorf("读取附件失败：%w", err)
		}
		out = append(out, ChatImage{
			Name: blob.Name, MediaType: blob.MediaType, Data: data, BlobID: blob.BlobID,
		})
	}
	return out, nil
}

// execChatState finds the chat's runtime, creating one from the workspace row
// for a chat that arrived through sync after this process started.
func (a *App) execChatState(chatID string) *chatState {
	if c := a.chatByID(chatID); c != nil {
		return c
	}
	meta, ok := a.localDocs.ChatMeta(chatID)
	if !ok {
		return nil
	}
	c := &chatState{meta: meta}
	c.touch = a.mobileStateChanged
	c.list.FollowEnd = true
	c.initChatViewState()
	a.chats = append(a.chats, c)
	// The projection catches up in the background; the turn does not wait
	// for history to be drawn.
	a.replayChatDocHistory(c)
	return c
}

// ensureChatExecRow puts the claimed item in the conversation projection so
// the host's own window shows the message and the streamed reply. A restored
// projection may already hold the row under its document id.
func (a *App) ensureChatExecRow(c *chatState, item ChatExecItem, attempt int) {
	for i := range c.items {
		if c.items[i].DocID == item.ItemID || c.items[i].ID == item.ItemID {
			if c.items[i].DocID == "" {
				c.items[i].DocID = item.ItemID
			}
			c.items[i].ExecState = "running"
			c.items[i].ExecAttempt = attempt
			c.items[i].ExecError = ""
			c.touchItems()
			return
		}
	}
	row := ChatItem{
		ID: item.ItemID, DocID: item.ItemID, Kind: ChatUser, Text: item.Text,
		ExecState: "running", ExecAttempt: attempt,
	}
	if item.CreatedMS != 0 {
		row.Time = time.UnixMilli(item.CreatedMS)
	}
	for _, blob := range item.Blobs {
		row.Images = append(row.Images, ChatImage{
			Name: blob.Name, MediaType: blob.MediaType, Placeholder: true, BlobID: blob.BlobID,
		})
	}
	c.items = append(c.items, row)
	c.touchItems()
}

// finishChatExecTurn settles the active item when its turn_end arrives. A
// claim that never reached the sidecar waits for the write-failure path
// instead: its turn_end cannot exist yet.
func (a *App) finishChatExecTurn(c *chatState, m claude.Message) {
	turn := a.chatExec.Active[c.meta.ID]
	if turn == nil || !turn.Accepted.Load() {
		return
	}
	state, errText := "done", ""
	if m.IsError {
		state = "error"
		errText = sdkErrorText(chatEngineID(c.meta), m.Subtype, "", m.Errors)
	}
	if state == "error" && turn.Attempt <= 1 && resumeFailure(c.meta.SessionID, errText) {
		// The session id came from another machine (a migrated chat) and
		// cannot be resumed here. The item runs once more on a fresh session;
		// only the first attempt is retried automatically.
		a.recoverChatExecSession(c, turn)
		return
	}
	a.settleChatExecTurn(c, turn, state, errText)
}

// recoverChatExecSession requeues one claimed item after the chat's saved
// SDK session could not be resumed on this host. It forgets the id in every
// place a restart could read it (workspace document, chat state, settings),
// writes item.exec=queued for the next attempt, releases the executor slot
// and replaces the sidecar that carried the stale session. The caller bounds
// this to the first attempt.
func (a *App) recoverChatExecSession(c *chatState, turn *chatExecTurn) {
	if c == nil || turn == nil || a.chatExec.Active[c.meta.ID] != turn {
		return
	}
	a.chatExec.Release(c.meta.ID, turn)
	a.forgetChatSession(c)
	if a.localDocs != nil {
		if err := a.localDocs.ClearChatSession(c.meta.ID); err != nil {
			a.notify("清除会话失败："+err.Error(), true)
		}
	}
	// Item.exec=queued makes the normal pump claim the next attempt. The
	// highest-attempt record stays at the failed attempt so the scan treats
	// this as a fresh attempt rather than a stale retry to restore.
	a.writeChatExec(c, turn.ItemID, "queued", turn.Attempt+1, "")
	dropPendingExecTurn(c, turn)
	a.mirrorActive(c)
	if c.orch != nil || c.orchStarting {
		// A sidecar that carried the stale id cannot run the retry.
		a.forceRestartChatOrchestrator(c)
	}
	a.pumpChatExec(c.meta.ID)
}

// dropPendingExecTurn removes one claimed executor turn from the pending
// queue so a retry cannot deliver the same message twice.
func dropPendingExecTurn(c *chatState, turn *chatExecTurn) {
	if c == nil || turn == nil {
		return
	}
	kept := c.pending[:0]
	for _, pending := range c.pending {
		if pending.exec == turn {
			continue
		}
		kept = append(kept, pending)
	}
	c.pending = kept
}

// settleChatExecTurn writes the terminal state of one claimed item and
// releases the chat's active slot.
func (a *App) settleChatExecTurn(c *chatState, turn *chatExecTurn, state, errText string) {
	if c == nil {
		return
	}
	a.chatExec.Settle(c.meta.ID, turn, state, errText)
	a.projectMainGroupTurn(c, turn, state, errText)
}

// writeChatExec persists one executor-owned state and records it so a stale
// retry can be restored.
func (a *App) writeChatExec(c *chatState, itemID, state string, attempt int, errText string) {
	if c == nil || a.localDocs == nil {
		return
	}
	a.chatExec.Write(c.meta.ID, itemID, state, attempt, errText)
}

// updateChatExecRow mirrors a document state onto a row the projection holds.
func (a *App) updateChatExecRow(c *chatState, itemID, state string, attempt int, errText string) {
	for i := range c.items {
		row := &c.items[i]
		if row.DocID != itemID && row.ID != itemID {
			continue
		}
		if row.ExecState == state && row.ExecAttempt == attempt && row.ExecError == errText {
			return
		}
		row.ExecState = state
		row.ExecAttempt = attempt
		row.ExecError = errText
		c.touchItems()
		return
	}
}

// failPendingChatExec resolves the active item of a chat whose sidecar could
// not start or went away. Even a turn the sidecar took is an error: its
// turn_end will never arrive, so the item did not finish and the phone must
// be able to retry it. The claim leaves the pending queue, so a restart does
// not deliver the same item twice.
func (a *App) failPendingChatExec(c *chatState, closeErr string) {
	turn := a.chatExec.Active[c.meta.ID]
	if turn == nil {
		return
	}
	if closeErr == "" {
		closeErr = "Claude 编排器已退出"
	}
	a.settleChatExecTurn(c, turn, "error", closeErr)
	dropPendingExecTurn(c, turn)
	a.notifyTurnCompleted(c, true, closeErr, "")
}

// chatTurnInFlight reports whether the notification tracker believes a turn
// is executing. It stays true from the first assistant/result frame until
// turn_end, closing the gap between result (which clears orchWorking) and
// turn_end. That gap must not start the next queued item.
func (a *App) chatTurnInFlight(c *chatState) bool {
	turn, ok := a.notifications.turns[c.meta.ID]
	return ok && turn.generation == c.generation && turn.active
}
