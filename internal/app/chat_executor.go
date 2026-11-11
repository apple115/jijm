package app

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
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

// chatExecKey identifies one item in one chat.
type chatExecKey struct {
	chatID string
	itemID string
}

// chatExecTurn is one claimed item. The pointer is shared with the flush
// goroutine, which only flips accepted; everything else stays on the UI
// thread.
type chatExecTurn struct {
	itemID   string
	attempt  int
	accepted atomic.Bool
}

// chatExecRecord is the last state this process wrote for an item. It answers
// a stale retry: when LWW applies an older attempt over a newer one, the host
// writes the newer state back instead of running the old attempt again.
type chatExecRecord struct {
	state   string
	attempt int
	errText string
}

// chatExecState is the executor's UI-thread state.
type chatExecState struct {
	// active maps a chat id to its claimed item turn.
	active map[string]*chatExecTurn
	// highest is the highest attempt this process has taken for an item.
	highest map[chatExecKey]int
	// last is the last state this process wrote for an item.
	last map[chatExecKey]chatExecRecord
}

func newChatExecState() chatExecState {
	return chatExecState{
		active:  make(map[string]*chatExecTurn),
		highest: make(map[chatExecKey]int),
		last:    make(map[chatExecKey]chatExecRecord),
	}
}

// installChatExecutor connects the document service to this executor and
// scans every chat this host owns. Sync apply, snapshot import and a stored
// picture call back later; nothing polls the filesystem.
func (a *App) installChatExecutor(svc *localDocsService) {
	if svc == nil {
		return
	}
	svc.setDocumentChangeHook(a.onLocalDocumentChanged)
	a.onLocalDocumentChanged("")
}

// onLocalDocumentChanged schedules one executor scan. A workspace change or
// the open-time call scans every locally bound chat; a chat document scans
// just that chat.
func (a *App) onLocalDocumentChanged(docID string) {
	a.submit(func() {
		if a.localDocs == nil || a.stopping {
			return
		}
		if docID == "" || docID == syncWorkspaceDoc {
			a.pumpAllChatExec()
			return
		}
		if chatID, ok := syncChatID(docID); ok {
			a.pumpChatExec(chatID)
		}
	})
}

func (a *App) pumpAllChatExec() {
	if a.localDocs == nil {
		return
	}
	for _, chatID := range a.localDocs.execChatIDs() {
		a.pumpChatExec(chatID)
	}
}

// pumpChatExec starts the next runnable item of one chat, if the chat is
// idle. Later items stay in the document queue: only one turn is active per
// chat, and the next pump comes from turn_end or another document change.
func (a *App) pumpChatExec(chatID string) {
	if a.localDocs == nil || a.stopping || a.runCtx == nil {
		return
	}
	if a.chatExec.active[chatID] != nil {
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
	candidates, bound, err := a.localDocs.chatExecCandidates(chatID)
	if err != nil || !bound {
		return
	}
	for _, cand := range candidates {
		key := chatExecKey{chatID: chatID, itemID: cand.ItemID}
		if cand.Attempt > 0 {
			highest := a.chatExec.highest[key]
			if highest > 0 && cand.Attempt <= highest {
				// A racing retry applied over a newer attempt. Only the
				// highest attempt may run; put the state we already reached
				// back so the phone does not show a stale queue entry.
				a.restoreChatExecRecord(c, cand)
				record, ok := a.chatExec.last[key]
				if ok && (record.state == "waiting_blob" || record.state == "running") {
					return
				}
				continue
			}
			a.chatExec.highest[key] = cand.Attempt
		}
		attempt := cand.Attempt
		if attempt <= 0 {
			attempt = 1
		}
		if a.chatExecBlobMissing(cand.Blobs) {
			// An item with missing bytes blocks the chat's queue: turns run
			// in document order, and the state diagram waits for the blob.
			if cand.ExecState != "waiting_blob" || cand.Attempt != attempt {
				a.writeChatExec(c, cand.ItemID, "waiting_blob", attempt, "")
			}
			return
		}
		item, attempt, ok, err := a.localDocs.claimChatExec(chatID, cand.ItemID, attempt)
		if err != nil || !ok {
			// The document changed under the scan (a competing send or a
			// retry); the next trigger rescans.
			return
		}
		key = chatExecKey{chatID: chatID, itemID: item.ItemID}
		if attempt > a.chatExec.highest[key] {
			a.chatExec.highest[key] = attempt
		}
		a.chatExec.last[key] = chatExecRecord{state: "running", attempt: attempt}
		turn := &chatExecTurn{itemID: item.ItemID, attempt: attempt}
		a.chatExec.active[chatID] = turn
		a.beginChatExecTurn(c, item, turn)
		return
	}
}

// restoreChatExecRecord writes the last state this process reached for an
// item when a stale retry overwrote it. Nothing is written when the document
// already shows that state.
func (a *App) restoreChatExecRecord(c *chatState, cand chatExecItem) {
	key := chatExecKey{chatID: c.meta.ID, itemID: cand.ItemID}
	record, ok := a.chatExec.last[key]
	if !ok || record.state == "" || record.state == "running" {
		return
	}
	if cand.ExecState == record.state && cand.Attempt == record.attempt {
		return
	}
	a.writeChatExec(c, cand.ItemID, record.state, record.attempt, record.errText)
}

// beginChatExecTurn queues the claimed item as the chat's next turn through
// the same pending/flush path chat.send uses, so streaming output, tools,
// approvals and hc workers behave identically.
func (a *App) beginChatExecTurn(c *chatState, item chatExecItem, turn *chatExecTurn) {
	images, err := a.loadChatExecImages(item.Blobs)
	if err != nil {
		a.settleChatExecTurn(c, turn, "error", err.Error())
		return
	}
	a.ensureChatExecRow(c, item, turn.attempt)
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

// chatExecBlobMissing reports whether one referenced blob is absent from the
// local store. An invalid id names no stored blob and counts as absent.
func (a *App) chatExecBlobMissing(blobs []doc.BlobRef) bool {
	for _, blob := range blobs {
		if !a.localDocs.hasBlob(blob.BlobID) {
			return true
		}
	}
	return false
}

// execChatState finds the chat's runtime, creating one from the workspace row
// for a chat that arrived through sync after this process started.
func (a *App) execChatState(chatID string) *chatState {
	if c := a.chatByID(chatID); c != nil {
		return c
	}
	meta, ok := a.localDocs.chatMeta(chatID)
	if !ok {
		return nil
	}
	c := &chatState{meta: meta}
	c.list.FollowEnd = true
	c.list.FollowAnimation = &ui.Smooth
	a.chats = append(a.chats, c)
	// The projection catches up in the background; the turn does not wait
	// for history to be drawn.
	a.replayChatDocHistory(c)
	return c
}

// ensureChatExecRow puts the claimed item in the conversation projection so
// the host's own window shows the message and the streamed reply. A restored
// projection may already hold the row under its document id.
func (a *App) ensureChatExecRow(c *chatState, item chatExecItem, attempt int) {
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
	turn := a.chatExec.active[c.meta.ID]
	if turn == nil || !turn.accepted.Load() {
		return
	}
	state, errText := "done", ""
	if m.IsError {
		state = "error"
		errText = sdkErrorText(m.Subtype, "", m.Errors)
	}
	a.settleChatExecTurn(c, turn, state, errText)
}

// settleChatExecTurn writes the terminal state of one claimed item and
// releases the chat's active slot.
func (a *App) settleChatExecTurn(c *chatState, turn *chatExecTurn, state, errText string) {
	if c == nil || turn == nil || a.chatExec.active[c.meta.ID] != turn {
		return
	}
	delete(a.chatExec.active, c.meta.ID)
	key := chatExecKey{chatID: c.meta.ID, itemID: turn.itemID}
	a.chatExec.last[key] = chatExecRecord{state: state, attempt: turn.attempt, errText: errText}
	if a.localDocs != nil {
		if err := a.localDocs.SetChatItemExec(c.meta.ID, turn.itemID, state,
			a.localDocs.DeviceID(), turn.attempt, errText); err != nil {
			a.notify("保存执行状态失败："+err.Error(), true)
		}
	}
	a.updateChatExecRow(c, turn.itemID, state, turn.attempt, errText)
	a.mirrorActive(c)
}

// writeChatExec persists one executor-owned state and mirrors it onto the
// projection row when that row is visible.
func (a *App) writeChatExec(c *chatState, itemID, state string, attempt int, errText string) {
	if c == nil || a.localDocs == nil {
		return
	}
	if err := a.localDocs.SetChatItemExec(c.meta.ID, itemID, state,
		a.localDocs.DeviceID(), attempt, errText); err != nil {
		a.notify("保存执行状态失败："+err.Error(), true)
		return
	}
	key := chatExecKey{chatID: c.meta.ID, itemID: itemID}
	a.chatExec.last[key] = chatExecRecord{state: state, attempt: attempt, errText: errText}
	a.updateChatExecRow(c, itemID, state, attempt, errText)
	a.mirrorActive(c)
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
// not start or went away. A turn the sidecar accepted is done, matching the
// live path; one it never took becomes an error and leaves the pending queue,
// so it only runs again when the person retries.
func (a *App) failPendingChatExec(c *chatState, closeErr string) {
	turn := a.chatExec.active[c.meta.ID]
	if turn == nil {
		return
	}
	state, errText := "error", closeErr
	if turn.accepted.Load() {
		state, errText = "done", ""
	}
	a.settleChatExecTurn(c, turn, state, errText)
	kept := c.pending[:0]
	for _, pending := range c.pending {
		if pending.exec == turn {
			continue
		}
		kept = append(kept, pending)
	}
	c.pending = kept
}

// chatTurnInFlight reports whether the notification tracker believes a turn
// is executing. It stays true from the first assistant/result frame until
// turn_end, closing the gap between result (which clears orchWorking) and
// turn_end. That gap must not start the next queued item.
func (a *App) chatTurnInFlight(c *chatState) bool {
	turn, ok := a.notifications.turns[c.meta.ID]
	return ok && turn.generation == c.generation && turn.active
}
