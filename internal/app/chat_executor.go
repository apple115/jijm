package app

import (
	"fmt"
	"sort"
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

// chatExecBlobWait is one parked item: when it first sat in waiting_blob and
// which attempt it was. It lives only in memory; a restart re-arms the
// timeout from zero (ledger: the document carries no wait deadline).
type chatExecBlobWait struct {
	since   time.Time
	attempt int
}

// chatExecState is the executor's UI-thread state.
type chatExecState struct {
	// active maps a chat id to its claimed item turn.
	active map[string]*chatExecTurn
	// highest is the highest attempt this process has taken for an item.
	highest map[chatExecKey]int
	// last is the last state this process wrote for an item.
	last map[chatExecKey]chatExecRecord
	// waiting records items parked in waiting_blob so the blob.wanted event
	// is emitted once and the no-source deadline runs from the first wait.
	waiting map[chatExecKey]chatExecBlobWait
	// announced dedupes blob.wanted per waiting item and id.
	announced map[chatExecKey]map[string]bool
}

func newChatExecState() chatExecState {
	return chatExecState{
		active:    make(map[string]*chatExecTurn),
		highest:   make(map[chatExecKey]int),
		last:      make(map[chatExecKey]chatExecRecord),
		waiting:   make(map[chatExecKey]chatExecBlobWait),
		announced: make(map[chatExecKey]map[string]bool),
	}
}

// chatExecBlobWaitTimeout is the spec's no-source window: an item waiting for
// attachment bytes longer than this becomes error/blob_missing so the phone
// can offer 重试.
const chatExecBlobWaitTimeout = 30 * time.Second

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
	a.installChatExecutorAtStart(svc, svc.execChatIDs())
}

// installChatExecutorAtStart connects the document service and pumps the
// chats a startup scan already found runnable, so opening the workspace costs
// one document walk instead of a second full scan. Candidates are
// deduplicated and pumped in chat-id order.
func (a *App) installChatExecutorAtStart(svc *localDocsService, candidates []string) {
	if svc == nil {
		return
	}
	svc.setDocumentChangeHook(a.onLocalDocumentChanged)
	svc.setChatPrunedHook(a.onRemoteChatDeleted)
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
		if c.orch == nil && a.chatExec.active[chatID] == nil {
			return
		}
		a.stopChat(c)
	})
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
			if highest > 0 && cand.Attempt < highest {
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
			if highest > 0 && cand.Attempt == highest {
				// The same attempt scanned again. A waiting row must fall
				// through: the bytes may have arrived since it parked. Any
				// state this process already settled is rewritten, not run.
				if record, ok := a.chatExec.last[key]; ok {
					switch record.state {
					case "waiting_blob":
					case "running":
						return
					default:
						a.restoreChatExecRecord(c, cand)
						continue
					}
				}
			}
			a.chatExec.highest[key] = cand.Attempt
		}
		attempt := cand.Attempt
		if attempt <= 0 {
			attempt = 1
		}
		if missing := a.chatExecMissingBlobs(cand.Blobs); len(missing) > 0 {
			// An item with missing bytes blocks the chat's queue: turns run
			// in document order, and the state diagram waits for the blob.
			a.parkChatExecForBlob(c, cand, attempt, missing)
			return
		}
		a.clearChatExecWait(key)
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

// chatExecMissingBlobs returns the distinct blob ids one item references that
// the local store lacks, in document order. An invalid id names no stored
// blob and counts as absent.
func (a *App) chatExecMissingBlobs(blobs []doc.BlobRef) []string {
	if len(blobs) == 0 || a.localDocs == nil {
		return nil
	}
	var missing []string
	seen := make(map[string]bool, len(blobs))
	for _, blob := range blobs {
		if seen[blob.BlobID] {
			continue
		}
		seen[blob.BlobID] = true
		if !a.localDocs.hasBlob(blob.BlobID) {
			missing = append(missing, blob.BlobID)
		}
	}
	return missing
}

// parkChatExecForBlob records a waiting item, announces the missing ids to
// the author's device once, arms the no-source deadline on the first wait for
// this attempt, and mirrors waiting_blob into the document.
func (a *App) parkChatExecForBlob(c *chatState, cand chatExecItem, attempt int, missing []string) {
	key := chatExecKey{chatID: c.meta.ID, itemID: cand.ItemID}
	wait, waiting := a.chatExec.waiting[key]
	if !waiting || wait.attempt != attempt {
		a.chatExec.waiting[key] = chatExecBlobWait{since: chatExecNow(), attempt: attempt}
		delete(a.chatExec.announced, key)
		a.announceChatExecBlobWanted(key, cand.Author, missing)
		a.armChatExecBlobTimeout(key, attempt)
	}
	if cand.ExecState != "waiting_blob" || cand.Attempt != attempt {
		a.writeChatExec(c, cand.ItemID, "waiting_blob", attempt, "")
	}
}

// announceChatExecBlobWanted emits one blob.wanted carrying only the ids this
// waiting item has not announced yet, so a rescan or a second missing file
// never repeats an id.
func (a *App) announceChatExecBlobWanted(key chatExecKey, author string, missing []string) {
	seen := a.chatExec.announced[key]
	if seen == nil {
		seen = make(map[string]bool, len(missing))
		a.chatExec.announced[key] = seen
	}
	fresh := make([]string, 0, len(missing))
	for _, id := range missing {
		if seen[id] {
			continue
		}
		seen[id] = true
		fresh = append(fresh, id)
	}
	if len(fresh) > 0 {
		a.announceBlobWanted(author, fresh)
	}
}

// armChatExecBlobTimeout schedules the spec's 30 s deadline. The callback
// re-checks the document on the UI thread: the item may have run, been
// retried, or the blob may have arrived after the deadline was set.
func (a *App) armChatExecBlobTimeout(key chatExecKey, attempt int) {
	chatExecBlobTimer(chatExecBlobWaitTimeout, func() {
		a.submit(func() { a.expireChatExecBlobWait(key, attempt) })
	})
}

// expireChatExecBlobWait turns one overdue wait into error/blob_missing. If
// the bytes arrived but the rescan has not run yet, it pumps instead of
// failing; a wait for another attempt or a row that left waiting_blob is left
// alone.
func (a *App) expireChatExecBlobWait(key chatExecKey, attempt int) {
	if a.localDocs == nil || a.stopping {
		return
	}
	wait, waiting := a.chatExec.waiting[key]
	if !waiting || wait.attempt != attempt {
		return
	}
	delete(a.chatExec.waiting, key)
	delete(a.chatExec.announced, key)
	cand, ok, err := a.localDocs.chatExecItem(key.chatID, key.itemID)
	if err != nil || !ok {
		return
	}
	if len(a.chatExecMissingBlobs(cand.Blobs)) == 0 {
		a.pumpChatExec(key.chatID)
		return
	}
	if cand.ExecState != "waiting_blob" || cand.Attempt != attempt {
		return
	}
	c := a.execChatState(key.chatID)
	if c == nil {
		return
	}
	a.writeChatExec(c, key.itemID, "error", attempt, "blob_missing")
}

// clearChatExecWait forgets a parked item once its bytes are present or it
// leaves the queue, so a later wait starts a fresh deadline and event.
func (a *App) clearChatExecWait(key chatExecKey) {
	delete(a.chatExec.waiting, key)
	delete(a.chatExec.announced, key)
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
	if state == "error" && turn.attempt <= 1 && resumeFailure(c.meta.SessionID, errText) {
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
	if c == nil || turn == nil || a.chatExec.active[c.meta.ID] != turn {
		return
	}
	delete(a.chatExec.active, c.meta.ID)
	a.forgetChatSession(c)
	if a.localDocs != nil {
		if err := a.localDocs.ClearChatSession(c.meta.ID); err != nil {
			a.notify("清除会话失败："+err.Error(), true)
		}
	}
	// Item.exec=queued makes the normal pump claim the next attempt. The
	// highest-attempt record stays at the failed attempt so the scan treats
	// this as a fresh attempt rather than a stale retry to restore.
	a.writeChatExec(c, turn.itemID, "queued", turn.attempt+1, "")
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
// not start or went away. Even a turn the sidecar took is an error: its
// turn_end will never arrive, so the item did not finish and the phone must
// be able to retry it. The claim leaves the pending queue, so a restart does
// not deliver the same item twice.
func (a *App) failPendingChatExec(c *chatState, closeErr string) {
	turn := a.chatExec.active[c.meta.ID]
	if turn == nil {
		return
	}
	if closeErr == "" {
		closeErr = "Claude 编排器已退出"
	}
	a.settleChatExecTurn(c, turn, "error", closeErr)
	dropPendingExecTurn(c, turn)
}

// chatTurnInFlight reports whether the notification tracker believes a turn
// is executing. It stays true from the first assistant/result frame until
// turn_end, closing the gap between result (which clears orchWorking) and
// turn_end. That gap must not start the next queued item.
func (a *App) chatTurnInFlight(c *chatState) bool {
	turn, ok := a.notifications.turns[c.meta.ID]
	return ok && turn.generation == c.generation && turn.active
}
