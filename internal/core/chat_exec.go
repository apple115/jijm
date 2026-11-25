package core

import (
	"sort"
	"sync/atomic"
	"time"

	"jijm/internal/doc"
)

// ChatExecItem is the document view of one user item the executor may run.
type ChatExecItem struct {
	ItemID    string
	HLC       doc.HLC
	Author    string
	Text      string
	CreatedMS int64
	Blobs     []doc.BlobRef
	// ExecState is "" when the item was never queued, otherwise the state of
	// item.exec (queued or waiting_blob are runnable here; terminal states
	// need an item.retry first).
	ExecState string
	// Attempt is the retry attempt carried by item.exec, zero for a fresh
	// item.
	Attempt int
}

// ChatExecKey identifies one item in one chat.
type ChatExecKey struct {
	ChatID string
	ItemID string
}

// ChatExecTurn is one claimed item. The pointer is shared with the flush
// goroutine, which only flips Accepted; everything else stays on the UI
// thread.
type ChatExecTurn struct {
	ItemID   string
	Attempt  int
	Accepted atomic.Bool
}

// ChatExecRecord is the last state this process wrote for an item. It answers
// a stale retry: when LWW applies an older attempt over a newer one, the host
// writes the newer state back instead of running the old attempt again.
type ChatExecRecord struct {
	State   string
	Attempt int
	ErrText string
}

// ChatExecWait is one parked item: when it first sat in waiting_blob and
// which attempt it was. It lives only in memory; a restart re-arms the
// timeout from zero (ledger: the document carries no wait deadline).
type ChatExecWait struct {
	Since   time.Time
	Attempt int
}

// ChatExecBlobWaitTimeout is the spec's no-source window: an item waiting for
// attachment bytes longer than this becomes error/blob_missing so the phone
// can offer retry.
const ChatExecBlobWaitTimeout = 30 * time.Second

// ChatExecStore is the document half the executor needs. The service
// implements it; the executor owns ordering, ownership, waiting and settling.
type ChatExecStore interface {
	ChatExecCandidates(chatID string) ([]ChatExecItem, bool, error)
	ClaimChatExec(chatID, itemID string, wantAttempt int) (ChatExecItem, int, bool, error)
	ChatExecItem(chatID, itemID string) (ChatExecItem, bool, error)
	SetChatItemExec(chatID, itemID, state, hostID string, attempt int, errText string) error
	DeviceID() string
	HasBlob(blobID string) bool
}

// ChatExecEffects are the delivery hooks the app supplies. Begin hands a
// claimed item to the sidecar path; StateWritten mirrors a persisted state;
// BlobWanted asks the author for missing bytes; Schedule and Post are the
// clock and UI seams; Pump resumes the queue after an expiry.
type ChatExecEffects struct {
	Chat         func(chatID string) bool
	Begin        func(chatID string, item ChatExecItem, turn *ChatExecTurn)
	StateWritten func(chatID, itemID, state string, attempt int, errText string)
	Released     func(chatID string)
	BlobWanted   func(author string, blobIDs []string)
	Schedule     func(time.Duration, func())
	Post         func(func())
	Pump         func(chatID string)
	StoreError   func(error)
	Now          func() time.Time
	CanExpire    func() bool
}

// ChatExecState is the executor's UI-thread state.
type ChatExecState struct {
	store   ChatExecStore
	effects ChatExecEffects
	// Active maps a chat id to its claimed item turn.
	Active map[string]*ChatExecTurn
	// Highest is the highest attempt this process has taken for an item.
	Highest map[ChatExecKey]int
	// Last is the last state this process wrote for an item.
	Last map[ChatExecKey]ChatExecRecord
	// Waiting records items parked in waiting_blob so the blob.wanted event
	// is emitted once and the no-source deadline runs from the first wait.
	Waiting map[ChatExecKey]ChatExecWait
	// Announced dedupes blob.wanted per waiting item and id.
	Announced map[ChatExecKey]map[string]bool
}

// NewChatExecState returns an idle executor. Bind supplies the document store
// and the delivery hooks once the workspace service exists.
func NewChatExecState() ChatExecState {
	return ChatExecState{
		Active:    make(map[string]*ChatExecTurn),
		Highest:   make(map[ChatExecKey]int),
		Last:      make(map[ChatExecKey]ChatExecRecord),
		Waiting:   make(map[ChatExecKey]ChatExecWait),
		Announced: make(map[ChatExecKey]map[string]bool),
	}
}

// Bind installs the store and effects, keeping any state already reached.
func (x *ChatExecState) Bind(store ChatExecStore, effects ChatExecEffects) {
	x.store = store
	x.effects = effects
	x.ensure()
}

func (x *ChatExecState) ensure() {
	if x.Active == nil {
		x.Active = make(map[string]*ChatExecTurn)
	}
	if x.Highest == nil {
		x.Highest = make(map[ChatExecKey]int)
	}
	if x.Last == nil {
		x.Last = make(map[ChatExecKey]ChatExecRecord)
	}
	if x.Waiting == nil {
		x.Waiting = make(map[ChatExecKey]ChatExecWait)
	}
	if x.Announced == nil {
		x.Announced = make(map[ChatExecKey]map[string]bool)
	}
}

// Pump starts the next runnable item of one idle chat in document order.
func (x *ChatExecState) Pump(chatID string) {
	x.ensure()
	if x.store == nil {
		return
	}
	candidates, bound, err := x.store.ChatExecCandidates(chatID)
	if err != nil || !bound {
		return
	}
	sortChatExecCandidates(candidates)
	for _, cand := range candidates {
		key := ChatExecKey{ChatID: chatID, ItemID: cand.ItemID}
		if cand.Attempt > 0 {
			highest := x.Highest[key]
			if highest > 0 && cand.Attempt < highest {
				x.Restore(chatID, cand)
				record, ok := x.Last[key]
				if ok && (record.State == "waiting_blob" || record.State == "running") {
					return
				}
				continue
			}
			if highest > 0 && cand.Attempt == highest {
				if record, ok := x.Last[key]; ok {
					switch record.State {
					case "waiting_blob":
					case "running":
						return
					default:
						x.Restore(chatID, cand)
						continue
					}
				}
			}
			x.Highest[key] = cand.Attempt
		}
		attempt := cand.Attempt
		if attempt <= 0 {
			attempt = 1
		}
		if missing := x.MissingBlobs(cand.Blobs); len(missing) > 0 {
			x.Park(chatID, cand, attempt, missing)
			return
		}
		x.ClearWait(key)
		item, attempt, ok, err := x.store.ClaimChatExec(chatID, cand.ItemID, attempt)
		if err != nil || !ok {
			return
		}
		key = ChatExecKey{ChatID: chatID, ItemID: item.ItemID}
		if attempt > x.Highest[key] {
			x.Highest[key] = attempt
		}
		x.Last[key] = ChatExecRecord{State: "running", Attempt: attempt}
		turn := &ChatExecTurn{ItemID: item.ItemID, Attempt: attempt}
		x.Active[chatID] = turn
		if x.effects.Begin != nil {
			x.effects.Begin(chatID, item, turn)
		}
		return
	}
}

func sortChatExecCandidates(items []ChatExecItem) {
	sort.Slice(items, func(i, j int) bool {
		left, right := items[i], items[j]
		if cmp := left.HLC.Compare(right.HLC); cmp != 0 {
			return cmp < 0
		}
		if left.Author != right.Author {
			return left.Author < right.Author
		}
		return left.ItemID < right.ItemID
	})
}

// Restore writes the last state this process reached for an item when a stale
// retry overwrote it. Nothing is written when the document already shows that
// state.
func (x *ChatExecState) Restore(chatID string, cand ChatExecItem) {
	x.ensure()
	key := ChatExecKey{ChatID: chatID, ItemID: cand.ItemID}
	record, ok := x.Last[key]
	if !ok || record.State == "" || record.State == "running" {
		return
	}
	if cand.ExecState == record.State && cand.Attempt == record.Attempt {
		return
	}
	x.Write(chatID, cand.ItemID, record.State, record.Attempt, record.ErrText)
}

// Write persists one executor-owned state and records it for stale-retry
// restoration.
func (x *ChatExecState) Write(chatID, itemID, state string, attempt int, errText string) bool {
	x.ensure()
	if x.store == nil {
		return false
	}
	if err := x.store.SetChatItemExec(chatID, itemID, state, x.store.DeviceID(), attempt, errText); err != nil {
		x.storeFailed(err)
		return false
	}
	key := ChatExecKey{ChatID: chatID, ItemID: itemID}
	x.Last[key] = ChatExecRecord{State: state, Attempt: attempt, ErrText: errText}
	x.stateWritten(chatID, itemID, state, attempt, errText)
	return true
}

// Settle writes the terminal state of one claimed item and releases the
// chat's active slot.
func (x *ChatExecState) Settle(chatID string, turn *ChatExecTurn, state, errText string) bool {
	x.ensure()
	if turn == nil || x.Active[chatID] != turn {
		return false
	}
	delete(x.Active, chatID)
	key := ChatExecKey{ChatID: chatID, ItemID: turn.ItemID}
	x.Last[key] = ChatExecRecord{State: state, Attempt: turn.Attempt, ErrText: errText}
	if x.store != nil {
		if err := x.store.SetChatItemExec(chatID, turn.ItemID, state, x.store.DeviceID(), turn.Attempt, errText); err != nil {
			x.storeFailed(err)
		}
	}
	x.stateWritten(chatID, turn.ItemID, state, turn.Attempt, errText)
	return true
}

// Release frees the chat's active slot without writing a state.
func (x *ChatExecState) Release(chatID string, turn *ChatExecTurn) bool {
	x.ensure()
	if turn == nil || x.Active[chatID] != turn {
		return false
	}
	delete(x.Active, chatID)
	if x.effects.Released != nil {
		x.effects.Released(chatID)
	}
	return true
}

// MissingBlobs returns the distinct blob ids one item references that the
// local store lacks, in document order. An invalid id names no stored blob
// and counts as absent.
func (x *ChatExecState) MissingBlobs(blobs []doc.BlobRef) []string {
	if len(blobs) == 0 || x.store == nil {
		return nil
	}
	var missing []string
	seen := make(map[string]bool, len(blobs))
	for _, blob := range blobs {
		if seen[blob.BlobID] {
			continue
		}
		seen[blob.BlobID] = true
		if !x.store.HasBlob(blob.BlobID) {
			missing = append(missing, blob.BlobID)
		}
	}
	return missing
}

// Park records a waiting item, announces the missing ids to the author's
// device once, arms the no-source deadline on the first wait for this
// attempt, and mirrors waiting_blob into the document.
func (x *ChatExecState) Park(chatID string, cand ChatExecItem, attempt int, missing []string) {
	x.ensure()
	key := ChatExecKey{ChatID: chatID, ItemID: cand.ItemID}
	wait, waiting := x.Waiting[key]
	if !waiting || wait.Attempt != attempt {
		x.Waiting[key] = ChatExecWait{Since: x.now(), Attempt: attempt}
		delete(x.Announced, key)
		x.announce(key, cand.Author, missing)
		x.arm(key, attempt)
	}
	if cand.ExecState != "waiting_blob" || cand.Attempt != attempt {
		x.Write(chatID, cand.ItemID, "waiting_blob", attempt, "")
	}
}

func (x *ChatExecState) announce(key ChatExecKey, author string, missing []string) {
	seen := x.Announced[key]
	if seen == nil {
		seen = make(map[string]bool, len(missing))
		x.Announced[key] = seen
	}
	fresh := make([]string, 0, len(missing))
	for _, id := range missing {
		if seen[id] {
			continue
		}
		seen[id] = true
		fresh = append(fresh, id)
	}
	if len(fresh) > 0 && x.effects.BlobWanted != nil {
		x.effects.BlobWanted(author, fresh)
	}
}

func (x *ChatExecState) arm(key ChatExecKey, attempt int) {
	schedule := x.effects.Schedule
	if schedule == nil {
		schedule = func(d time.Duration, fn func()) { time.AfterFunc(d, fn) }
	}
	schedule(ChatExecBlobWaitTimeout, func() {
		if x.effects.Post != nil {
			x.effects.Post(func() { x.Expire(key, attempt) })
			return
		}
		x.Expire(key, attempt)
	})
}

// Expire turns one overdue wait into error/blob_missing. If the bytes arrived
// but the rescan has not run yet, it pumps instead of failing; a wait for
// another attempt or a row that left waiting_blob is left alone.
func (x *ChatExecState) Expire(key ChatExecKey, attempt int) {
	x.ensure()
	if x.effects.CanExpire != nil && !x.effects.CanExpire() {
		return
	}
	wait, waiting := x.Waiting[key]
	if !waiting || wait.Attempt != attempt || x.store == nil {
		return
	}
	delete(x.Waiting, key)
	delete(x.Announced, key)
	cand, ok, err := x.store.ChatExecItem(key.ChatID, key.ItemID)
	if err != nil || !ok {
		return
	}
	if len(x.MissingBlobs(cand.Blobs)) == 0 {
		if x.effects.Pump != nil {
			x.effects.Pump(key.ChatID)
		}
		return
	}
	if cand.ExecState != "waiting_blob" || cand.Attempt != attempt {
		return
	}
	if x.effects.Chat != nil && !x.effects.Chat(key.ChatID) {
		return
	}
	x.Write(key.ChatID, key.ItemID, "error", attempt, "blob_missing")
}

// ClearWait forgets a parked item once its bytes are present or it leaves the
// queue, so a later wait starts a fresh deadline and event.
func (x *ChatExecState) ClearWait(key ChatExecKey) {
	delete(x.Waiting, key)
	delete(x.Announced, key)
}

func (x *ChatExecState) now() time.Time {
	if x.effects.Now != nil {
		return x.effects.Now()
	}
	return time.Now()
}

func (x *ChatExecState) stateWritten(chatID, itemID, state string, attempt int, errText string) {
	if x.effects.StateWritten != nil {
		x.effects.StateWritten(chatID, itemID, state, attempt, errText)
	}
}

func (x *ChatExecState) storeFailed(err error) {
	if x.effects.StoreError != nil {
		x.effects.StoreError(err)
	}
}
