package core

import (
	"sort"
	"sync/atomic"
	"time"

	"jijm/internal/doc"
)

type ChatExecItem struct {
	ItemID    string
	HLC       doc.HLC
	Author    string
	Text      string
	CreatedMS int64
	Blobs     []doc.BlobRef

	ExecState string

	Attempt int
}

type ChatExecKey struct {
	ChatID string
	ItemID string
}

type ChatExecTurn struct {
	ItemID   string
	Attempt  int
	Accepted atomic.Bool
}

type ChatExecRecord struct {
	State   string
	Attempt int
	ErrText string
}

type ChatExecWait struct {
	Since   time.Time
	Attempt int
}

const ChatExecBlobWaitTimeout = 30 * time.Second

type ChatExecStore interface {
	ChatExecCandidates(chatID string) ([]ChatExecItem, bool, error)
	ClaimChatExec(chatID, itemID string, wantAttempt int) (ChatExecItem, int, bool, error)
	ChatExecItem(chatID, itemID string) (ChatExecItem, bool, error)
	SetChatItemExec(chatID, itemID, state string, attempt int, errText string) error
	DeviceID() string
	HasBlob(blobID string) bool
}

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

type ChatExecState struct {
	store   ChatExecStore
	effects ChatExecEffects

	Active map[string]*ChatExecTurn

	Highest map[ChatExecKey]int

	Last map[ChatExecKey]ChatExecRecord

	Waiting map[ChatExecKey]ChatExecWait

	Announced map[ChatExecKey]map[string]bool
}

func NewChatExecState() ChatExecState {
	return ChatExecState{
		Active:    make(map[string]*ChatExecTurn),
		Highest:   make(map[ChatExecKey]int),
		Last:      make(map[ChatExecKey]ChatExecRecord),
		Waiting:   make(map[ChatExecKey]ChatExecWait),
		Announced: make(map[ChatExecKey]map[string]bool),
	}
}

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

func (x *ChatExecState) Write(chatID, itemID, state string, attempt int, errText string) bool {
	x.ensure()
	if x.store == nil {
		return false
	}
	if err := x.store.SetChatItemExec(chatID, itemID, state, attempt, errText); err != nil {
		x.storeFailed(err)
		return false
	}
	key := ChatExecKey{ChatID: chatID, ItemID: itemID}
	x.Last[key] = ChatExecRecord{State: state, Attempt: attempt, ErrText: errText}
	x.stateWritten(chatID, itemID, state, attempt, errText)
	return true
}

func (x *ChatExecState) Settle(chatID string, turn *ChatExecTurn, state, errText string) bool {
	x.ensure()
	if turn == nil || x.Active[chatID] != turn {
		return false
	}
	delete(x.Active, chatID)
	key := ChatExecKey{ChatID: chatID, ItemID: turn.ItemID}
	x.Last[key] = ChatExecRecord{State: state, Attempt: turn.Attempt, ErrText: errText}
	if x.store != nil {
		if err := x.store.SetChatItemExec(chatID, turn.ItemID, state, turn.Attempt, errText); err != nil {
			x.storeFailed(err)
		}
	}
	x.stateWritten(chatID, turn.ItemID, state, turn.Attempt, errText)
	return true
}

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
