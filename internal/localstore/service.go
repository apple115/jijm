package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/doc"
	"jijm/internal/migrate"
)

// The desktop's private document directory. The workspace document is the
// source of project and chat metadata; the hc documents named by
// ProjectsDoc / ChatsDoc are only read by the one-time legacy migration
// (docs/ryugi/specs/2026-11-10-local-first-sync-design.md 7, 10).
const (
	// localDocsDeviceFile holds this install's stable 16-hex device id.
	localDocsDeviceFile = "device"
	// localDocsMigrationMarker is written by the legacy migration. Its
	// absence means the hc documents have not been imported yet.
	localDocsMigrationMarker = "migration.done"
	// localDocsCompactBytes and localDocsCompactOps bound one op log before
	// its snapshot is rewritten and the applied ops are dropped.
	localDocsCompactBytes = 4 << 20
	localDocsCompactOps   = 4096
	// localRepairScanBytes bounds the workspace history the project binding
	// repair reads at open. Compaction keeps the log near localDocsCompactBytes,
	// so this covers a full log with room to spare.
	localRepairScanBytes = 8 << 20
	// localHostTouchEvery bounds how often the sync path rewrites this
	// host's own row. The phone sends one sync batch per document, so a
	// refresh per batch wrote one identical host.upsert per document per
	// round; in the reference workspace log 2293 of 2461 ops were host
	// rows. last_seen_ms is informational (the host list's liveness comes
	// from the live connection), so a five-minute floor costs nothing.
	localHostTouchEvery = 5 * time.Minute
	// maxLoadedChatDocs bounds the chat documents resident at once: the
	// shown chat plus the two most recently touched. The op log is the
	// authority, so an evicted document reloads on demand
	// (docs/ryugi/specs/2026-11-13-memory-lazy-docs-design.md 5.1).
	maxLoadedChatDocs = 3
	// BlobOrphanGrace keeps a just-written blob alive after its put returns.
	// A client uploads bytes (blob.put) before the sync batch carrying the
	// item.blob op, so the reference can arrive seconds later; a sweep in
	// that gap must not treat the blob as an orphan. Ten minutes is far
	// longer than one sync round and costs only delayed cleanup.
	BlobOrphanGrace = 10 * time.Minute
)

// ErrClosed is returned by a method called after Close.
var ErrClosed = errors.New("app: local docs service is closed")

// ErrLocked means another jijm process already owns this docs
// directory. Sharing one device id and op log would drop both processes'
// writes, so the second opener is refused.
// ErrLocked is defined in internal/model; aliased here.
var ErrLocked = model.ErrLocked

// Service owns the desktop's workspace document and every loaded
// chat document. It is the single writer: UI code submits through DocGet and
// DocSet, and every method is safe for concurrent use. It never talks to hc.
type Service struct {
	mu          sync.Mutex
	store       *doc.Store
	dir         string
	deviceID    string
	replica     bool
	replicaHost string
	workspace   *doc.Workspace
	// joinedWorkspace reports that the current workspace id was adopted from
	// a peer (spec 7.2). A joined host never adopts another id, even while
	// its document still has no project or chat rows.
	joinedWorkspace bool
	// lastHostTouchMS is when this process last wrote its own host row,
	// through either RefreshLocalHost or TouchLocalHost. The sync path uses
	// it to coalesce repeated refreshes; zero means the next touch is due.
	lastHostTouchMS int64
	chats           map[string]*doc.ChatDoc
	// docUse and docUseSeq order the resident chat documents for the lazy
	// load's LRU eviction; activeChat (the shown chat) is never evicted.
	docUse     map[string]uint64
	docUseSeq  uint64
	activeChat string
	// blobWaiters maps one blob id to the chats whose waiting_blob items
	// name it. Unlike s.chats it survives eviction, so a blob that lands
	// can still wake a chat whose document is not resident (design 5.5).
	blobWaiters map[string]map[string]bool
	// blobWrites counts in-flight PutBlob calls by content address. A blob
	// is written before the document op that references it, so the orphan
	// sweep must not delete bytes in that window. The counter is under s.mu;
	// the file write itself happens outside it, beside store.Put's lock.
	blobWrites map[string]int
	// blobPruneLogf writes one orphan-sweep outcome. It is optional so a
	// bare service (tests, tooling) stays quiet.
	BlobPruneLogf func(format string, args ...any)
	// revisions are the CAS tokens DocGet hands out for the two document
	// names the UI still uses. They are process-local because the UI reads
	// before it writes on every start.
	revisions map[string]uint64
	// hlc is the local hybrid logical clock. It starts above every HLC in
	// the loaded snapshots and op logs, so a wall-clock rollback cannot
	// make a new op lose an LWW comparison.
	hlc doc.HLC
	// workspaceOps/workspaceBytes and the per-chat maps track the op log
	// size that triggers compaction.
	workspaceOps   int
	workspaceBytes int64
	chatOps        map[string]int
	chatBytes      map[string]int64
	// lock is held for the service's lifetime. It keeps a second process
	// from sharing this device id and writing the same op logs.
	lock *os.File
	// blobs holds the durable bytes of pictures this machine is the host
	// for. The document keeps only content addresses, so the store and the
	// docs directory must travel together.
	blobs *blobstore.Store
	// loadWarning names chat documents that could not be read. The rest of
	// the local layer stays usable and the damaged document keeps failing
	// on access instead of being replaced by an empty one.
	loadWarning error
	// docChangeHook is the App's executor trigger. It runs without the
	// service lock after a sync apply, snapshot import or stored picture.
	docChangeHook func(docID string)
	// chatPrunedHook is the App's remote-deletion trigger. It runs without
	// the service lock after a workspace apply removed a tombstoned chat's
	// document, so the App can stop that chat's turn promptly (spec 8.3/9).
	// Local list writes prune too but never fire it: the local delete path
	// stopped the sidecar before writing its tombstone.
	chatPrunedHook func(chatID string)
	// BlobStoredHook is the App's picture-arrival trigger. It runs without
	// the service lock after PutBlob stores bytes the store did not hold.
	BlobStoredHook     func(blobID string)
	writeErrHook       func(error)
	writer             *OpWriter
	index              *ChatIndex
	wsView             *WorkspaceView
	chatItemCache      func(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error
	chatItemsCommitted func()
	cacheJobs          chan chatItemsCacheJob
	cacheStop          chan struct{}
	cacheDone          chan struct{}
	cacheWake          chan struct{}
	pendingClears      map[string]struct{}
	indexSaveScheduled atomic.Bool
	cacheMu            sync.Mutex
	closed             bool
}

type chatItemsCacheJob struct {
	chatID string
	items  []core.ChatItem
	vv     doc.VV
	gen    uint64
	done   chan struct{}
}

// OpenService opens (creating on first use) the document directory, loads
// the workspace, and makes sure this device is in the host list. Chat
// documents load on demand; StartupChatExecScan touches each of them once
// for startup recovery.
func OpenService(dir string) (*Service, error) { return openService(dir, false) }

func OpenReplica(dir string) (*Service, error) { return openService(dir, true) }

func openService(dir string, replica bool) (*Service, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("app: empty local docs directory")
	}
	store, err := doc.OpenStore(dir)
	if err != nil {
		return nil, err
	}
	lock, err := lockLocalDocs(dir)
	if err != nil {
		return nil, err
	}
	deviceID, err := loadOrCreateDeviceID(dir)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	blobs, err := blobstore.Open(filepath.Join(dir, "blobs"), 0)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	s := &Service{
		store:       store,
		dir:         dir,
		deviceID:    deviceID,
		replica:     replica,
		blobs:       blobs,
		chats:       make(map[string]*doc.ChatDoc),
		docUse:      make(map[string]uint64),
		blobWaiters: make(map[string]map[string]bool),
		blobWrites:  make(map[string]int),
		revisions:   map[string]uint64{core.ProjectsDoc: 1, core.ChatsDoc: 1},
		chatOps:     make(map[string]int),
		chatBytes:   make(map[string]int64),
		lock:        lock,
		writer:      NewOpWriter(store, 0),
		index:       LoadChatIndex(dir),
		wsView:      NewWorkspaceView(),
	}
	s.writer.SetErrorHandler(s.handleWriteError)
	s.writer.SetFlushedHandler(s.handleFlushedChats)
	if err := s.load(); err != nil {
		_ = s.writer.Close(context.Background())
		if s.index != nil {
			_ = s.index.Close()
		}
		_ = lock.Close()
		return nil, err
	}
	s.startChatItemCache()
	if !s.replica {
		_, _ = s.RepairLostBotNames()
		if _, err := s.RepairClientHostBindings(); err != nil {
			log.Printf("jijm host bindings: %v", err)
		}
	}
	_ = s.Flush(context.Background())
	return s, nil
}

func (s *Service) startChatItemCache() {
	if s.index == nil {
		return
	}
	s.chatItemCache = s.storeChatItemCache
	s.cacheJobs = make(chan chatItemsCacheJob, 64)
	s.cacheStop = make(chan struct{})
	s.cacheDone = make(chan struct{})
	s.cacheWake = make(chan struct{}, 1)
	s.pendingClears = make(map[string]struct{})
	go s.chatItemCacheLoop()
}

func (s *Service) invalidateChatItemsLocked(chatID string) {
	if s.index == nil || chatID == "" {
		return
	}
	if !s.index.MarkChatItemsInvalid(chatID) {
		return
	}
	s.enqueueChatItemClear(chatID)
}

func (s *Service) enqueueChatItemClear(chatID string) {
	s.cacheMu.Lock()
	if s.cacheJobs == nil {
		s.cacheMu.Unlock()
		_ = s.index.clearChatItems(chatID)
		return
	}
	if s.pendingClears == nil {
		s.pendingClears = make(map[string]struct{})
	}
	s.pendingClears[chatID] = struct{}{}
	wake := s.cacheWake
	s.cacheMu.Unlock()
	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (s *Service) drainPendingClears() {
	if s.index == nil {
		return
	}
	s.cacheMu.Lock()
	if len(s.pendingClears) == 0 {
		s.cacheMu.Unlock()
		return
	}
	ids := make([]string, 0, len(s.pendingClears))
	for id := range s.pendingClears {
		ids = append(ids, id)
		delete(s.pendingClears, id)
	}
	s.cacheMu.Unlock()
	for _, id := range ids {
		_ = s.index.clearChatItems(id)
	}
}

func (s *Service) scheduleIndexSave() {
	if s.index == nil || !s.index.Dirty() {
		return
	}
	if !s.indexSaveScheduled.CompareAndSwap(false, true) {
		return
	}
	s.mu.Lock()
	closed := s.closed
	writer := s.writer
	index := s.index
	s.mu.Unlock()
	if closed || index == nil {
		s.indexSaveScheduled.Store(false)
		return
	}
	if writer != nil {
		writer.EnqueueTask(false, func() error {
			s.indexSaveScheduled.Store(false)
			return index.Save()
		})
		return
	}
	s.indexSaveScheduled.Store(false)
	_ = index.Save()
}

func (s *Service) chatItemCacheLoop() {
	defer close(s.cacheDone)
	stop, jobs, wake := s.cacheStop, s.cacheJobs, s.cacheWake
	for {
		select {
		case <-stop:
			return
		default:
		}
		s.drainPendingClears()
		select {
		case <-stop:
			return
		case <-wake:
			s.drainPendingClears()
		case job, ok := <-jobs:
			if !ok {
				return
			}
			s.drainPendingClears()
			if job.done == nil {
				s.mu.Lock()
				store := s.chatItemCache
				s.mu.Unlock()
				if store != nil {
					_ = store(job.chatID, job.items, job.vv, job.gen)
				}
			}
			s.drainPendingClears()
			if job.done != nil {
				close(job.done)
			}
		}
	}
}

func (s *Service) storeChatItemCache(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error {
	if s.index.ChatItemsGeneration(chatID) != gen {
		return nil
	}
	err := s.index.StoreChatItems(chatID, items, vv)
	s.mu.Lock()
	committed := s.chatItemsCommitted
	s.mu.Unlock()
	if committed != nil {
		committed()
	}
	if s.index.ChatItemsGeneration(chatID) != gen {
		_ = s.index.clearChatItems(chatID)
	}
	return err
}

func (s *Service) queueChatItemCache(chatID string, items []core.ChatItem, vv doc.VV) {
	if s.cacheJobs == nil || s.closed || chatID == "" || len(items) == 0 {
		return
	}
	s.cacheMu.Lock()
	select {
	case s.cacheJobs <- chatItemsCacheJob{chatID: chatID, items: cloneChatItems(items), vv: cloneSyncVV(vv), gen: s.index.ChatItemsGeneration(chatID)}:
	default:
	}
	s.cacheMu.Unlock()
}

func cloneChatItems(items []core.ChatItem) []core.ChatItem {
	out := make([]core.ChatItem, len(items))
	copy(out, items)
	for i := range out {
		if len(out[i].Images) > 0 {
			out[i].Images = append([]core.ChatImage(nil), out[i].Images...)
			for j := range out[i].Images {
				out[i].Images[j].Data = append([]byte(nil), out[i].Images[j].Data...)
			}
		}
		if len(out[i].Files) > 0 {
			out[i].Files = append([]core.ChatFileRef(nil), out[i].Files...)
		}
		if len(out[i].ToolInput) > 0 {
			out[i].ToolInput = append(json.RawMessage(nil), out[i].ToolInput...)
		}
		if len(out[i].Questions) > 0 {
			questions := make([]core.ChatQuestion, len(out[i].Questions))
			copy(questions, out[i].Questions)
			for j := range questions {
				if len(questions[j].Options) > 0 {
					questions[j].Options = append([]core.ChatQuestionOption(nil), questions[j].Options...)
				}
			}
			out[i].Questions = questions
		}
		if draft := &out[i].QuestionDraft; len(draft.Selected) > 0 || len(draft.Other) > 0 {
			selected := make([][]string, len(draft.Selected))
			for j := range draft.Selected {
				selected[j] = append([]string(nil), draft.Selected[j]...)
			}
			draft.Selected = selected
			draft.Other = append([]string(nil), draft.Other...)
		}
		if len(out[i].QuestionAnswers) > 0 {
			answers := make(map[string]string, len(out[i].QuestionAnswers))
			for key, value := range out[i].QuestionAnswers {
				answers[key] = value
			}
			out[i].QuestionAnswers = answers
		}
	}
	return out
}

func (s *Service) flushChatItemCache() {
	s.mu.Lock()
	jobs, done := s.cacheJobs, s.cacheDone
	closed := s.closed
	s.mu.Unlock()
	if jobs == nil || closed {
		return
	}
	ticket := make(chan struct{})
	select {
	case jobs <- chatItemsCacheJob{done: ticket}:
		select {
		case <-ticket:
		case <-done:
		}
	case <-done:
	}
}

func (s *Service) stopChatItemCache() {
	s.mu.Lock()
	jobs, stop, done := s.cacheJobs, s.cacheStop, s.cacheDone
	s.mu.Unlock()
	if jobs == nil {
		return
	}
	s.cacheMu.Lock()
	close(stop)
	s.cacheMu.Unlock()
	<-done
	s.drainPendingClears()
}

// lockLocalDocs takes an exclusive advisory lock for the process lifetime.
// The lock file itself is not data; it only keeps two jijm processes from
// minting the same (device, seq) pairs into one op log.
func lockLocalDocs(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("app: open docs lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("app: lock local docs: %w", err)
	}
	return f, nil
}

// load reads the workspace document and initialises the clock and the
// workspace compaction counters from it. Chat documents stay on disk until an
// access asks for one; StartupChatExecScan loads each once for startup
// recovery without keeping them resident.
func (s *Service) load() error {
	workspace, err := s.store.LoadWorkspace()
	if err != nil {
		return fmt.Errorf("app: load workspace: %w", err)
	}
	newWorkspace := workspace.WorkspaceID == ""
	if newWorkspace {
		// First open, or a crash before the first snapshot. Keep any ops
		// that were replayed and give the document its identity now.
		workspace.WorkspaceID = NewLocalHexID()
		if workspace.CreatedAt == 0 {
			workspace.CreatedAt = time.Now().UnixMilli()
		}
	}
	s.workspace = workspace
	s.observeWorkspace(workspace)
	s.refreshWorkspaceViewLocked()
	if err := s.loadJoinedWorkspace(); err != nil {
		return err
	}

	workspaceOps, err := s.store.ReadWorkspaceOps()
	if err != nil {
		return fmt.Errorf("app: read workspace ops: %w", err)
	}
	s.workspaceOps = len(workspaceOps)
	s.workspaceBytes = localOpsBytes(workspaceOps)
	for _, op := range workspaceOps {
		s.observeHLC(op.HLC)
	}

	chatIDs, err := localChatDocIDs(s.dir)
	if err != nil {
		return err
	}
	for _, id := range chatIDs {
		if meta := s.workspace.Chats[id]; meta != nil && meta.Deleted {
			// A deleted chat's document is history the person asked to
			// remove. An orphan without a workspace row is kept: it may be a
			// chat written just before a crash and still waiting for its
			// metadata row.
			if s.index != nil {
				s.index.Delete(id)
			}
			_ = s.store.DeleteChat(id)
		}
	}

	// Refresh, not just insert: the machine name, host kind and last-seen
	// time are this host's own row, and a start is a chance to correct them
	// after an OS upgrade or rename.
	if !s.replica {
		if err := s.RefreshLocalHost(); err != nil {
			return fmt.Errorf("app: record local host: %w", err)
		}
	}
	if newWorkspace {
		// Persist the identity now, not only at Close: a crash before the
		// first clean quit must not make the next open mint a new
		// workspace id.
		if err := s.store.SaveWorkspace(s.workspace); err != nil {
			return fmt.Errorf("app: save new workspace: %w", err)
		}
	}
	return nil
}

// localChatDocIDs lists the chat documents present in dir. Both files of a
// document are considered so an ops-only document (a crash before its first
// snapshot) is not skipped.
func localChatDocIDs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("app: list docs directory: %w", err)
	}
	ids := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "chat-") {
			continue
		}
		for _, suffix := range []string{".snapshot.json", ".ops.jsonl"} {
			if id, ok := strings.CutSuffix(name, suffix); ok {
				ids[strings.TrimPrefix(id, "chat-")] = true
				break
			}
		}
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// Close saves the workspace and every loaded chat snapshot. It is
// idempotent.
func (s *Service) refreshWorkspaceViewLocked() {
	if s.wsView != nil {
		s.wsView.Update(s.workspace)
	}
}

func (s *Service) SweepOrphanBlobsAsync(grace time.Duration, onError func(error)) {
	sweep := func() error {
		if _, err := s.PruneOrphanBlobs(grace); err != nil {
			onError(err)
		}
		return nil
	}
	if s.writer != nil {
		s.writer.EnqueueTask(false, sweep)
		return
	}
	_ = sweep()
}

func (s *Service) SetBlobStore(b *blobstore.Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs = b
}

func (s *Service) SetWriteErrorHook(fn func(error)) {
	s.mu.Lock()
	s.writeErrHook = fn
	s.mu.Unlock()
}

func (s *Service) handleWriteError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	fn := s.writeErrHook
	s.mu.Unlock()
	if fn != nil {
		fn(err)
	}
}

func (s *Service) handleFlushedChats(touchedChats, deletedChats []string) {
	if s.index != nil {
		for _, id := range deletedChats {
			s.index.Delete(id)
		}
		if len(touchedChats) > 0 {
			snaps := make(map[string]*doc.ChatDoc, len(touchedChats))
			s.mu.Lock()
			closed := s.closed
			for _, id := range touchedChats {
				if s.writer != nil && s.writer.HasPendingChat(id) {
					continue
				}
				if ch := s.chats[id]; ch != nil {
					snaps[id] = ch.CloneSnapshot()
				}
			}
			s.mu.Unlock()
			if !closed {
				for id, snap := range snaps {
					if s.writer != nil && s.writer.HasPendingChat(id) {
						continue
					}
					s.index.UpdateFromDoc(s.store, id, snap)
				}
			}
		}
		if s.writer == nil || !s.writer.HasAnyPending() {
			_ = s.index.Save()
		}
	}
	s.mu.Lock()
	s.evictChatDocsLocked("")
	s.mu.Unlock()
}

func (s *Service) Flush(ctx context.Context) error {
	if s == nil || s.writer == nil {
		return nil
	}
	return s.writer.Flush(ctx)
}

func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	writer := s.writer
	s.mu.Unlock()

	var firstErr error
	if writer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := writer.Close(ctx)
		cancel()
		if err != nil {
			firstErr = err
		}
	}
	s.stopChatItemCache()

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.SaveWorkspace(s.workspace); err != nil && firstErr == nil {
		firstErr = fmt.Errorf("app: save workspace: %w", err)
	}
	ids := make([]string, 0, len(s.chats))
	for id := range s.chats {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := s.store.SaveChat(s.chats[id]); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("app: save chat %s: %w", id, err)
			}
			continue
		}
		if s.index != nil {
			s.index.UpdateFromDoc(s.store, id, s.chats[id])
		}
	}
	if s.index != nil {
		_ = s.index.Save()
		_ = s.index.Close()
	}
	if s.lock != nil {
		_ = s.lock.Close()
		s.lock = nil
	}
	return firstErr
}

// DocGet returns the materialized project or chat list and its CAS version.
// A "chat-"+id name returns that chat document's snapshot JSON (the
// read-only full-history read the desktop proxy's LoadChatItems rides
// since the mirror RPC retired), with the version vector's total as its
// version; an unknown or workspace-deleted chat is not_found like any
// other missing document. An unknown name is hc's not_found so the
// existing loaders keep treating a missing document as empty.
func (s *Service) DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, 0, ErrClosed
	}
	var value any
	switch name {
	case core.ProjectsDoc:
		// The read shape carries the workspace host binding; the write shape
		// (projectsDoc) never does, so an ordinary save cannot invent one.
		value = core.ProjectsWireDoc{Projects: core.ProjectWireList(s.projectListLocked())}
	case core.ChatsDoc:
		value = core.ChatsDocValue{Chats: s.chatListLocked()}
	default:
		chatID, ok := SyncChatID(name)
		if !ok {
			return nil, 0, localNotFound(name)
		}
		if err := s.syncChatMetaLocked(chatID); err != nil {
			return nil, 0, localNotFound(name)
		}
		chat, err := s.chatDocLocked(chatID)
		if err != nil {
			return nil, 0, err
		}
		snapshot := chat.Snapshot()
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return nil, 0, fmt.Errorf("app: marshal chat %s snapshot: %w", chatID, err)
		}
		var version uint64
		for _, n := range snapshot.VV {
			version += n
		}
		return raw, version, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, 0, fmt.Errorf("app: marshal %s: %w", name, err)
	}
	return raw, s.revisions[name], nil
}

// DocSet applies a project or chat list as field-level ops against the
// current projection. A stale CAS version is hc's version-conflict error so
// SaveProjects / SaveChats merge and retry unchanged.
func (s *Service) DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	switch name {
	case core.ProjectsDoc, core.ChatsDoc:
	default:
		s.mu.Unlock()
		return 0, localNotFound(name)
	}
	if s.revisions[name] != version {
		cur := s.revisions[name]
		s.mu.Unlock()
		return 0, &model.RPCError{
			Code: -32000,
			Message: fmt.Sprintf("version conflict: %s is at %d, write carried %d",
				name, cur, version),
		}
	}

	var err error
	switch name {
	case core.ProjectsDoc:
		var projects []core.Project
		switch v := value.(type) {
		case core.ProjectsDocValue:
			projects = v.Projects
		case *core.ProjectsDocValue:
			if v != nil {
				projects = v.Projects
			}
		default:
			s.mu.Unlock()
			return 0, fmt.Errorf("app: %s value is %T, want projectsDoc", name, value)
		}
		err = s.setProjectsLocked(projects)
	case core.ChatsDoc:
		var chats []core.Chat
		switch v := value.(type) {
		case core.ChatsDocValue:
			chats = v.Chats
		case *core.ChatsDocValue:
			if v != nil {
				chats = v.Chats
			}
		default:
			s.mu.Unlock()
			return 0, fmt.Errorf("app: %s value is %T, want chatsDoc", name, value)
		}
		err = s.setChatsLocked(chats)
		if err == nil {
			s.pruneDeletedChatsLocked()
		}
	default:
		s.mu.Unlock()
		return 0, localNotFound(name)
	}
	if err != nil {
		s.mu.Unlock()
		return 0, err
	}
	s.revisions[name]++
	nextRev := s.revisions[name]
	s.mu.Unlock()
	if err := s.Flush(ctx); err != nil {
		return 0, err
	}
	return nextRev, nil
}

func (s *Service) WorkspaceID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workspace.WorkspaceID
}

func (s *Service) SetReplicaHost(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replica {
		s.replicaHost = id
	}
}

func (s *Service) defaultHostLocked() string {
	if s.replica {
		return s.replicaHost
	}
	return s.deviceID
}

func (s *Service) Dir() string {
	return s.dir
}

func (s *Service) DeviceID() string {
	if s == nil {
		return ""
	}
	return s.deviceID
}

// RefreshLocalHost upserts this host's row with its current name, kind and
// last-seen time, and records the touch time. Opening the documents always
// calls it, so a start corrects the row after an OS upgrade or rename; the
// sync path uses TouchLocalHost, which applies the coalescing window.
func (s *Service) RefreshLocalHost() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return s.appendHostUpsertLocked()
}

// TouchLocalHost refreshes this host's row for the sync path, at most once
// per localHostTouchEvery. A name or kind that no longer matches the live
// process identity is corrected immediately: those fields describe which
// host this is, while last_seen_ms is only informational. A replaced
// workspace projection clears the marker (syncImportWorkspaceLocked), so the
// first sync after an import re-asserts the row.
func (s *Service) TouchLocalHost() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.lastHostTouchMS != 0 &&
		time.Now().UnixMilli()-s.lastHostTouchMS < localHostTouchEvery.Milliseconds() {
		row := s.workspace.Hosts[s.deviceID]
		if row != nil && row.Name == core.LocalHostname() && row.Kind == core.LocalDocsHostKind() {
			return nil
		}
	}
	return s.appendHostUpsertLocked()
}

// appendHostUpsertLocked writes this host's row from the live process
// identity and marks the touch time.
func (s *Service) appendHostUpsertLocked() error {
	now := time.Now().UnixMilli()
	if err := s.appendWorkspaceOpLocked("host.upsert", localHostUpsert{
		ID:         s.deviceID,
		Name:       core.LocalHostname(),
		Kind:       core.LocalDocsHostKind(),
		LastSeenMS: now,
	}); err != nil {
		return err
	}
	s.lastHostTouchMS = now
	return nil
}

// MigrationDone reports whether the legacy migration marker exists.
func (s *Service) MigrationDone() bool {
	_, err := os.Stat(s.migrationMarkerPath())
	return err == nil
}

func (s *Service) migrationMarkerPath() string {
	return filepath.Join(s.dir, localDocsMigrationMarker)
}

// MarkMigrationDone records a completed legacy migration. The marker is
// written through a temporary sibling so a crash cannot leave it half
// written; its absence is what makes the next connection retry.
func (s *Service) MarkMigrationDone(stats migrate.Stats) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	raw, err := json.Marshal(localMigrationMarker{
		Projects:      stats.Projects,
		Chats:         stats.Chats,
		Items:         stats.Items,
		Truncated:     stats.Truncated,
		Skipped:       stats.Skipped,
		CompletedAtMS: time.Now().UnixMilli(),
	})
	if err != nil {
		return fmt.Errorf("app: marshal migration marker: %w", err)
	}
	if err := writeLocalFileAtomic(s.migrationMarkerPath(), raw); err != nil {
		return fmt.Errorf("app: write migration marker: %w", err)
	}
	return nil
}

// localMigrationMarker is the marker file's content. It records what the
// one-time import did; only the file's presence matters to the app.
type localMigrationMarker struct {
	Projects      int   `json:"projects"`
	Chats         int   `json:"chats"`
	Items         int   `json:"items"`
	Truncated     int   `json:"truncated"`
	Skipped       int   `json:"skipped,omitempty"`
	CompletedAtMS int64 `json:"completed_at_ms"`
}

// ImportWorkspaceOps appends and applies ops built by the legacy migration.
// Applying the same batch twice is a no-op at the document layer.
func (s *Service) ImportWorkspaceOps(ops []doc.Op) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.revisions[core.ProjectsDoc]++
	s.revisions[core.ChatsDoc]++
	applied := make([]doc.Op, 0, len(ops))
	for _, op := range ops {
		op.Seq = s.workspace.VV[op.Device] + 1
		if err := s.workspace.Apply(op); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("app: apply workspace op: %w", err)
		}
		applied = append(applied, op)
		s.observeHLC(op.HLC)
		s.noteWorkspaceOpLocked(op)
	}
	if len(applied) > 0 {
		s.refreshWorkspaceViewLocked()
		s.writer.AppendWorkspaceOps(applied, true)
	}
	s.maybeCompactWorkspaceLocked()
	s.mu.Unlock()
	if len(applied) > 0 {
		return s.Flush(context.Background())
	}
	return nil
}

func (s *Service) ImportChatOps(chatID string, ops []doc.Op) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	applied := make([]doc.Op, 0, len(ops))
	for _, op := range ops {
		op.Seq = chat.VV[op.Device] + 1
		if err := chat.Apply(op); err != nil {
			s.mu.Unlock()
			return fmt.Errorf("app: apply chat %s op: %w", chatID, err)
		}
		applied = append(applied, op)
		s.observeHLC(op.HLC)
		s.noteChatOpLocked(chatID, op)
	}
	if len(applied) > 0 {
		s.invalidateChatItemsLocked(chatID)
		s.writer.AppendChatOps(chatID, applied, true)
	}
	s.maybeCompactChatLocked(chatID)
	s.reindexChatBlobWaitsLocked(chatID)
	s.mu.Unlock()
	if len(applied) > 0 {
		return s.Flush(context.Background())
	}
	return nil
}

// ProjectList is the workspace projection the UI reads.
func (s *Service) ProjectList() []core.Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectListLocked()
}

// ChatList is the workspace projection the UI reads.
func (s *Service) ChatList() []core.Chat {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chatListLocked()
}

func (s *Service) projectListLocked() []core.Project {
	out := make([]core.Project, 0, len(s.workspace.Projects))
	for id, project := range s.workspace.Projects {
		if project.Deleted {
			continue
		}
		bots, _ := core.NormalizeProjectBots(id, botsFromDocRecords(project.Bots), botFromDocRecord(project.Bot))
		row := core.Project{
			ID:      id,
			Name:    project.Name,
			Machine: project.Machine,
			HostID:  project.HostID,
			Path:    project.Path,
			Created: project.CreatedAt / 1000,
			Bots:    bots,
			Bot:     botFromDocRecord(project.Bot),
			BotHome: project.BotHome,
		}
		if project.Owner != nil {
			row.OwnerHomeID, row.OwnerBotID = project.Owner.HomeID, project.Owner.BotID
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *Service) chatListLocked() []core.Chat {
	out := make([]core.Chat, 0, len(s.workspace.Chats))
	for id, chat := range s.workspace.Chats {
		if chat.Deleted {
			continue
		}
		out = append(out, s.chatProjectionLocked(id, chat))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// chatProjectionLocked maps one workspace chat row to the UI projection,
// including the host binding the sidebar and the inspector read and the role
// fields the bot surfaces read. A row written before roles existed carries
// empty role and bot references, which read as a user chat with no bot.
func (s *Service) chatProjectionLocked(id string, chat *doc.ChatMeta) core.Chat {
	return core.Chat{
		ID:           id,
		Title:        chat.Title,
		SessionID:    chat.SessionID,
		ProjectID:    chat.ProjectID,
		RepoPath:     chat.RepoPath,
		WorktreePath: chat.WorktreePath,
		Model:        chat.Model,
		Effort:       chat.Effort,
		Mode:         chat.Mode,
		Engine:       chat.Engine,
		Role:         chat.Role,
		BotID:        chat.BotID,
		ParentChat:   chat.ParentChat,
		HostID:       chat.HostID,
		Host:         s.chatHostNameLocked(chat.HostID),
		Created:      chat.CreatedAt / 1000,
		Updated:      chat.UpdatedAt,
		AutoTitle:    chat.AutoTitle,
		TitleLocked:  chat.TitleLocked,
		ArchivedAt:   chat.ArchivedAt,
	}
}

// ChatTitle reads one chat's title from the workspace projection and
// reports whether a live row exists. onChatTitle compares it with the
// in-memory title so a rename made on another replica is never overwritten.
func (s *Service) ChatTitle(chatID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat := s.workspace.Chats[chatID]
	if chat == nil || chat.Deleted {
		return "", false
	}
	return chat.Title, true
}

// chatHostNameLocked is a chat row's host label: empty for this device (the
// default), the workspace host's name otherwise, and the raw id when the
// host row has not synced yet.
func (s *Service) chatHostNameLocked(hostID string) string {
	if hostID == "" || hostID == s.deviceID {
		return ""
	}
	if name := s.machineForHostLocked(hostID); name != "" {
		return name
	}
	return hostID
}

// ChatHostBinding resolves the host a new chat binds to: its project's host
// when there is one, otherwise this device. The name is empty for the local
// host.
func (s *Service) ChatHostBinding(projectID string) (hostID, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hostID = s.chatHostLocked(projectID)
	return hostID, s.chatHostNameLocked(hostID)
}

// ProjectHostBinding is the host a project's chats follow. Empty means the
// row is missing or predates host bindings.
func (s *Service) ProjectHostBinding(projectID string) string {
	if s == nil {
		return ""
	}
	if s.wsView != nil {
		return s.wsView.ProjectHostBinding(projectID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if project := s.workspace.Projects[projectID]; project != nil && !project.Deleted {
		return project.HostID
	}
	return ""
}

// ProjectDeleted reports whether the workspace document has a tombstone for
// one project id. A project this replica has never seen is not deleted: only
// the document's tombstone may unbind a chat, because the loaded project list
// can be stale.
func (s *Service) ProjectDeleted(projectID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	project := s.workspace.Projects[projectID]
	return project != nil && project.Deleted
}

// RepairChatProjectBindings restores project bindings an earlier replica
// wiped from a stale project list. A chat with no project is repaired only
// when the workspace history still holds a non-empty project_id for it and
// that project is live; history that ends at a deleted project, or holds no
// binding at all, leaves the chat ungrouped. The scan is bounded to the tail
// of the op log, and every repair is a normal chat.upsert, so a second launch
// finds nothing to do.
func (s *Service) RepairChatProjectBindings() (int, error) {
	if s.writer != nil && s.writer.HasAnyPending() {
		_ = s.writer.Flush(context.Background())
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	empty := make(map[string]bool)
	for id, chat := range s.workspace.Chats {
		if chat != nil && !chat.Deleted && strings.TrimSpace(chat.ProjectID) == "" {
			empty[id] = true
		}
	}
	s.mu.Unlock()
	if len(empty) == 0 {
		return 0, nil
	}

	ops, err := s.store.ReadWorkspaceOpsTail(localRepairScanBytes)
	if err != nil {
		return 0, fmt.Errorf("app: read workspace history: %w", err)
	}
	// The most recent non-empty project id per chat. An empty write is the
	// loss this repair undoes, so it never replaces a non-empty one.
	lastProject := make(map[string]string)
	for _, op := range ops {
		if op.Type != "chat.upsert" {
			continue
		}
		var payload LocalChatUpsert
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			// History is best-effort; a bad line must not block a launch.
			continue
		}
		if !empty[payload.ID] || payload.ProjectID == nil {
			continue
		}
		if projectID := strings.TrimSpace(*payload.ProjectID); projectID != "" {
			lastProject[payload.ID] = projectID
		}
	}
	if len(lastProject) == 0 {
		return 0, nil
	}

	ids := make([]string, 0, len(lastProject))
	for id := range lastProject {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	repaired := 0
	var firstErr error
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	for _, id := range ids {
		chat := s.workspace.Chats[id]
		if chat == nil || chat.Deleted || strings.TrimSpace(chat.ProjectID) != "" {
			// A sync may have restored the row while the scan ran.
			continue
		}
		projectID := lastProject[id]
		project := s.workspace.Projects[projectID]
		if project == nil || project.Deleted {
			continue
		}
		if err := s.appendWorkspaceOpLocked("chat.upsert", LocalChatUpsert{
			ID: id, ProjectID: &projectID,
		}); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		repaired++
	}
	s.mu.Unlock()
	if repaired > 0 {
		s.docChanged("workspace")
	}
	return repaired, firstErr
}

// RepairChatSessionHosts re-binds a chat row to the host that owns the SDK
// session it carries. session_id is written only by the executing host
// (spec 7.7), so the device stamp on that field names the chat's real owner.
// A replica that lacks the row can otherwise create it locally from its
// in-memory binding, and this machine then tries to resume a transcript that
// only exists on the remote host. The repair is conservative: it acts only
// when the session's owner is a remote host, the chat has a live project,
// and that project is bound to the same host. Each repair is a normal
// chat.upsert, so a second call finds nothing to do and a row a sync already
// repaired stops it too.
func (s *Service) RepairChatSessionHosts() (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	owners := make(map[string]string)
	for id, chat := range s.workspace.Chats {
		if chat == nil || chat.Deleted {
			continue
		}
		if strings.TrimSpace(chat.SessionID) == "" || strings.TrimSpace(chat.ProjectID) == "" {
			continue
		}
		owner := s.sessionOwnerLocked(chat)
		if owner == "" || owner == s.deviceID {
			continue
		}
		project := s.workspace.Projects[chat.ProjectID]
		if project == nil || project.Deleted {
			continue
		}
		if strings.TrimSpace(project.HostID) != owner {
			continue
		}
		if strings.TrimSpace(chat.HostID) == owner {
			continue
		}
		owners[id] = owner
	}
	if len(owners) == 0 {
		s.mu.Unlock()
		return 0, nil
	}
	ids := make([]string, 0, len(owners))
	for id := range owners {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	repaired := 0
	var firstErr error
	for _, id := range ids {
		owner := owners[id]
		chat := s.workspace.Chats[id]
		if chat == nil || chat.Deleted || s.sessionOwnerLocked(chat) != owner ||
			strings.TrimSpace(chat.HostID) == owner {
			// A sync may have repaired the row while the scan ran.
			continue
		}
		if err := s.appendWorkspaceOpLocked("chat.upsert", LocalChatUpsert{
			ID: id, HostID: &owner,
		}); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		repaired++
	}
	s.mu.Unlock()
	if repaired > 0 {
		s.docChanged("workspace")
	}
	return repaired, firstErr
}

// sessionOwnerLocked names the device that wrote a chat's session_id stamp;
// empty when the row has no session field at all.
func (s *Service) sessionOwnerLocked(chat *doc.ChatMeta) string {
	if chat == nil || chat.Fields == nil {
		return ""
	}
	stamp, ok := chat.Fields["session_id"]
	if !ok {
		return ""
	}
	return strings.TrimSpace(stamp.Device)
}

// HostName is one host id's display name; empty for this device.
func (s *Service) HostName(hostID string) string {
	if s == nil {
		return ""
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == s.deviceID {
		return ""
	}
	if s.wsView != nil {
		if name := s.wsView.HostName(hostID); name != "" {
			return name
		}
		return hostID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chatHostNameLocked(hostID)
}

// machineForHostLocked maps a host id back to the app's Machine value. The
// local host is the empty machine; another host is its name.
func (s *Service) machineForHostLocked(hostID string) string {
	if hostID == "" || hostID == s.deviceID {
		return ""
	}
	if host := s.workspace.Hosts[hostID]; host != nil && strings.TrimSpace(host.Name) != "" {
		return host.Name
	}
	return hostID
}

// UpsertProject inserts or updates one project row in the workspace document,
// emitting at most one project.upsert op for the changed fields.
func (s *Service) UpsertProject(project core.Project) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	wrote, err := s.upsertProjectLocked(project)
	if err == nil && wrote {
		s.revisions[core.ProjectsDoc]++
	}
	s.mu.Unlock()
	if err == nil && wrote {
		if ferr := s.Flush(context.Background()); ferr != nil {
			return ferr
		}
		s.docChanged("workspace")
	}
	return err
}

func (s *Service) RemoveProject(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("app: project has an empty id")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	wrote, err := s.removeProjectLocked(id)
	if err == nil && wrote {
		s.revisions[core.ProjectsDoc]++
	}
	s.mu.Unlock()
	if err == nil && wrote {
		if ferr := s.Flush(context.Background()); ferr != nil {
			return ferr
		}
		s.docChanged("workspace")
	}
	return err
}

// ProjectBots returns one project's normalized bot list directly from the
// workspace projection without marshaling the project list. A row with only
// the legacy bot reads as a one-element list; nothing is written.
func (s *Service) ProjectBots(projectID string) ([]core.Bot, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, errors.New("bot project id is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	project := s.workspace.Projects[projectID]
	if project == nil || project.Deleted {
		return nil, nil
	}
	bots, _ := core.NormalizeProjectBots(projectID,
		botsFromDocRecords(project.Bots), botFromDocRecord(project.Bot))
	return bots, nil
}

// ProjectBot returns one project's primary bot record directly from the
// workspace projection without marshaling the project list.
func (s *Service) ProjectBot(projectID string) (core.Bot, bool, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return core.Bot{}, false, errors.New("bot project id is empty")
	}
	bots, err := s.ProjectBots(projectID)
	if err != nil {
		return core.Bot{}, false, err
	}
	for _, bot := range bots {
		if bot.Key() == projectID {
			return bot, true, nil
		}
	}
	return core.Bot{}, false, nil
}

// EnsureProjectBot returns a project's bot record, creating the v1 default via
// a single field-level project.upsert op when the project has none.
func (s *Service) EnsureProjectBot(projectID string, now time.Time) (core.Bot, bool, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return core.Bot{}, false, errors.New("bot project id is empty")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return core.Bot{}, false, ErrClosed
	}
	project := s.workspace.Projects[projectID]
	if project == nil || project.Deleted {
		s.mu.Unlock()
		return core.Bot{}, false, core.ErrBotProjectMissing
	}
	existing, _ := core.NormalizeProjectBots(projectID,
		botsFromDocRecords(project.Bots), botFromDocRecord(project.Bot))
	for _, bot := range existing {
		if bot.Key() == projectID {
			s.mu.Unlock()
			return bot, false, nil
		}
	}
	bot := core.DefaultBot(projectID, now)
	if err := bot.Validate(); err != nil {
		s.mu.Unlock()
		return core.Bot{}, false, err
	}
	bots := append([]core.Bot{bot.Clone()}, existing...)
	err := s.appendWorkspaceOpLocked("project.upsert", LocalProjectUpsert{
		ID:   projectID,
		Bots: botDocRecords(bots),
	})
	if err == nil {
		s.revisions[core.ProjectsDoc]++
	}
	s.mu.Unlock()
	if err != nil {
		return core.Bot{}, false, err
	}
	if ferr := s.Flush(context.Background()); ferr != nil {
		return core.Bot{}, false, ferr
	}
	s.docChanged("workspace")
	return bot, true, nil
}

// UpdateProjectBot validates a bot record and writes only the Bot field on the
// project row via a single project.upsert op.
func (s *Service) UpdateProjectBot(bot core.Bot) (core.Bot, error) {
	bot = bot.Normalized()
	if err := bot.Validate(); err != nil {
		return core.Bot{}, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return core.Bot{}, ErrClosed
	}
	projectID := bot.ProjectID
	project := s.workspace.Projects[projectID]
	if project == nil || project.Deleted {
		s.mu.Unlock()
		return core.Bot{}, core.ErrBotProjectMissing
	}
	existing, _ := core.NormalizeProjectBots(projectID,
		botsFromDocRecords(project.Bots), botFromDocRecord(project.Bot))
	index := -1
	key := bot.Key()
	for i := range existing {
		if existing[i].Key() == key {
			index = i
			break
		}
	}
	if index < 0 {
		s.mu.Unlock()
		return core.Bot{}, core.ErrProjectBotMissing
	}
	if existing[index].Created != 0 {
		bot.Created = existing[index].Created
	}
	bot.ProjectID = projectID
	if bot.Key() == projectID {
		// A primary write stores its explicit id, so a legacy record gains
		// one the first time it is written.
		bot.ID = projectID
	}
	wrote := false
	var err error
	if !core.SameBot(bot, existing[index]) {
		next := append([]core.Bot(nil), existing...)
		next[index] = bot.Clone()
		err = s.appendWorkspaceOpLocked("project.upsert", LocalProjectUpsert{
			ID:   projectID,
			Bots: botDocRecords(next),
		})
		if err == nil {
			wrote = true
			s.revisions[core.ProjectsDoc]++
		}
	}
	s.mu.Unlock()
	if err != nil {
		return core.Bot{}, err
	}
	if wrote {
		if ferr := s.Flush(context.Background()); ferr != nil {
			return core.Bot{}, ferr
		}
		s.docChanged("workspace")
	}
	return bot, nil
}

func (s *Service) removeProjectLocked(id string) (bool, error) {
	existing := s.workspace.Projects[id]
	if existing == nil || existing.Deleted {
		return false, nil
	}
	if err := s.appendWorkspaceOpLocked("project.delete", localDelete{ID: id}); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) upsertProjectLocked(project core.Project) (bool, error) {
	if project.ID == "" {
		return false, errors.New("app: project has an empty id")
	}
	existing := s.workspace.Projects[project.ID]
	if existing != nil && existing.Deleted {
		// A tombstone never revives.
		return false, nil
	}
	if existing == nil {
		// A project created through this app belongs to this jijm host
		// unless the form chose a paired host explicitly. Its Machine
		// names the hc machine the path lives on, which the sidecar and
		// the Files/Git targets read; it is not a host binding, because
		// no paired host can own an id derived from a machine name.
		hostID := strings.TrimSpace(project.HostID)
		if hostID == "" {
			hostID = s.defaultHostLocked()
		}
		if hostID == "" {
			return false, errors.New("本机 host 尚未就绪，无法创建项目")
		}
		name, path := project.Name, project.Path
		createdAt := project.Created * 1000
		payload := LocalProjectUpsert{
			ID:        project.ID,
			Name:      &name,
			HostID:    &hostID,
			Path:      &path,
			CreatedAt: &createdAt,
		}
		// A new row's stored machine is the zero value, so only a named
		// machine needs a write.
		if project.Machine != "" {
			machine := project.Machine
			payload.Machine = &machine
		}
		if bots, ok := projectBotWriteList(project); ok && len(bots) > 0 {
			payload.Bots = botDocRecords(bots)
		}
		if project.BotHome {
			botHome := true
			payload.BotHome = &botHome
		}
		if project.OwnerHomeID != "" || project.OwnerBotID != "" {
			payload.Owner = &doc.ProjectOwner{HomeID: project.OwnerHomeID, BotID: project.OwnerBotID}
		}
		if err := s.appendWorkspaceOpLocked("project.upsert", payload); err != nil {
			return false, err
		}
		return true, nil
	}
	payload := LocalProjectUpsert{ID: project.ID}
	changed := false
	if project.Name != existing.Name {
		name := project.Name
		payload.Name = &name
		changed = true
	}
	if project.Machine != existing.Machine {
		machine := project.Machine
		payload.Machine = &machine
		changed = true
	}
	if project.Path != existing.Path {
		path := project.Path
		payload.Path = &path
		changed = true
	}
	if project.BotHome != existing.BotHome {
		botHome := project.BotHome
		payload.BotHome = &botHome
		changed = true
	}
	var storedOwner doc.ProjectOwner
	if existing.Owner != nil {
		storedOwner = *existing.Owner
	}
	if owner := (doc.ProjectOwner{HomeID: project.OwnerHomeID, BotID: project.OwnerBotID}); owner != storedOwner {
		payload.Owner = &owner
		changed = true
	}
	// The bot list rides on the project row. A caller with no list (an
	// older build, an old replica's copy) leaves a stored list alone: only a
	// caller that brings a list writes one. A caller that brings an empty
	// list clears the row. Comparison ignores order, so a reordered read is
	// not a write.
	if incoming, ok := projectBotWriteList(project); ok {
		stored, _ := core.NormalizeProjectBots(project.ID,
			botsFromDocRecords(existing.Bots), botFromDocRecord(existing.Bot))
		normalized, _ := core.NormalizeProjectBots(project.ID, incoming, nil)
		// A stored row that still carries only the legacy bot is migrated on
		// the first write even when the record itself did not change: the
		// list becomes the only shape and the op clears the alias.
		legacyShape := existing.Bots == nil && existing.Bot != nil
		if legacyShape || !core.SameBotList(normalized, stored) {
			payload.Bots = botDocRecords(normalized)
			changed = true
		}
	}
	// host_id is written once, at creation (spec 7.3/7.7); an edit that
	// names another machine changes where the path lives, not which jijm
	// host owns the project.
	if !changed {
		return false, nil
	}
	if err := s.appendWorkspaceOpLocked("project.upsert", payload); err != nil {
		return false, err
	}
	return true, nil
}

// setProjectsLocked diffs the incoming list against the projection and
// writes only changed fields. Deletions are grow-only tombstones.
func (s *Service) setProjectsLocked(projects []core.Project) error {
	for _, project := range projects {
		if project.ID == "" {
			return errors.New("app: project has an empty id")
		}
	}

	incoming := make(map[string]bool, len(projects))
	for _, project := range projects {
		incoming[project.ID] = true
	}
	var deletes []string
	for id, project := range s.workspace.Projects {
		if !project.Deleted && !incoming[id] {
			deletes = append(deletes, id)
		}
	}
	sort.Strings(deletes)
	for _, id := range deletes {
		if _, err := s.removeProjectLocked(id); err != nil {
			return err
		}
	}

	for _, project := range projects {
		if _, err := s.upsertProjectLocked(project); err != nil {
			return err
		}
	}
	return nil
}

// UpdateChatFields inserts or updates one chat row in the workspace document,
// emitting only changed fields as a chat.upsert op (plus chat.session when the
// session id moved).
func (s *Service) UpdateChatFields(chat core.Chat) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	wrote, err := s.updateChatFieldsLocked(chat)
	if err == nil && wrote {
		s.revisions[core.ChatsDoc]++
	}
	s.mu.Unlock()
	if err == nil && wrote {
		s.docChanged("workspace")
	}
	return err
}

// RemoveChat writes a chat.delete tombstone for id and prunes its deleted chat
// document when a live row exists.
func (s *Service) RemoveChat(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("app: chat has an empty id")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	wrote, err := s.removeChatLocked(id)
	if err == nil && wrote {
		s.pruneDeletedChatsLocked()
		s.revisions[core.ChatsDoc]++
	}
	s.mu.Unlock()
	if err == nil && wrote {
		s.docChanged("workspace")
	}
	return err
}

func (s *Service) removeChatLocked(id string) (bool, error) {
	existing := s.workspace.Chats[id]
	if existing == nil || existing.Deleted {
		return false, nil
	}
	if err := s.appendWorkspaceOpLocked("chat.delete", localDelete{ID: id}); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) updateChatFieldsLocked(chat core.Chat) (bool, error) {
	if chat.ID == "" {
		return false, errors.New("app: chat has an empty id")
	}
	existing := s.workspace.Chats[chat.ID]
	if existing != nil && existing.Deleted {
		return false, nil
	}
	if existing == nil {
		if err := s.insertChatRowLocked(chat); err != nil {
			return false, err
		}
		return true, nil
	}

	payload := LocalChatUpsert{ID: chat.ID}
	changed := false
	if chat.Title != existing.Title {
		title := chat.Title
		payload.Title = &title
		changed = true
	}
	if chat.ProjectID != existing.ProjectID {
		projectID := chat.ProjectID
		payload.ProjectID = &projectID
		changed = true
	}
	if chat.RepoPath != existing.RepoPath {
		repoPath := chat.RepoPath
		payload.RepoPath = &repoPath
		changed = true
	}
	if chat.WorktreePath != existing.WorktreePath {
		worktreePath := chat.WorktreePath
		payload.WorktreePath = &worktreePath
		changed = true
	}
	if chat.Model != existing.Model {
		model := chat.Model
		payload.Model = &model
		changed = true
	}
	if chat.Effort != existing.Effort {
		effort := chat.Effort
		payload.Effort = &effort
		changed = true
	}
	if chat.Mode != existing.Mode {
		mode := chat.Mode
		payload.Mode = &mode
		changed = true
	}
	if chat.Engine != existing.Engine {
		engine := chat.Engine
		payload.Engine = &engine
		changed = true
	}
	if chat.Updated != existing.UpdatedAt {
		updatedAt := chat.Updated
		payload.UpdatedAt = &updatedAt
		changed = true
	}
	if chat.ArchivedAt != existing.ArchivedAt {
		archivedAt := chat.ArchivedAt
		payload.ArchivedAt = &archivedAt
		changed = true
	}
	// The flag is written once, so a difference only repairs a row whose
	// value was lost (an old snapshot without the field).
	if chat.AutoTitle != existing.AutoTitle {
		autoTitle := chat.AutoTitle
		payload.AutoTitle = &autoTitle
		changed = true
	}
	if chat.TitleLocked != existing.TitleLocked {
		locked := chat.TitleLocked
		payload.TitleLocked = &locked
		changed = true
	}
	// Role and its references are ordinary fields here: a row written
	// before they existed holds empty values, so an unchanged legacy row
	// writes nothing and a bot chat repairs its row exactly once.
	if chat.Role != existing.Role {
		role := chat.Role
		payload.Role = &role
		changed = true
	}
	if chat.BotID != existing.BotID {
		botID := chat.BotID
		payload.BotID = &botID
		changed = true
	}
	if chat.ParentChat != existing.ParentChat {
		parentChat := chat.ParentChat
		payload.ParentChat = &parentChat
		changed = true
	}
	wrote := false
	if changed {
		if err := s.appendWorkspaceOpLocked("chat.upsert", payload); err != nil {
			return false, err
		}
		wrote = true
	}
	if chat.SessionID != existing.SessionID {
		if err := s.appendWorkspaceOpLocked("chat.session", ChatSessionOp{
			ID: chat.ID, SessionID: chat.SessionID,
		}); err != nil {
			return false, err
		}
		wrote = true
	}
	return wrote, nil
}

// setChatsLocked diffs the incoming list against the projection and writes
// only changed fields. Session ids travel as chat.session, the host-owned
// field the workspace core does not accept through chat.upsert.
func (s *Service) setChatsLocked(chats []core.Chat) error {
	for _, chat := range chats {
		if chat.ID == "" {
			return errors.New("app: chat has an empty id")
		}
	}

	incoming := make(map[string]bool, len(chats))
	for _, chat := range chats {
		incoming[chat.ID] = true
	}
	var deletes []string
	for id, chat := range s.workspace.Chats {
		if !chat.Deleted && !incoming[id] {
			deletes = append(deletes, id)
		}
	}
	sort.Strings(deletes)
	for _, id := range deletes {
		if _, err := s.removeChatLocked(id); err != nil {
			return err
		}
	}

	for _, chat := range chats {
		if _, err := s.updateChatFieldsLocked(chat); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) insertChatRowLocked(chat core.Chat) error {
	hostID := s.newChatHostLocked(chat.ProjectID, chat.HostID)
	title, projectID := chat.Title, chat.ProjectID
	model, effort, mode := chat.Model, chat.Effort, chat.Mode
	createdAt, updatedAt := chat.Created*1000, chat.Updated
	autoTitle := chat.AutoTitle
	titleLocked := chat.TitleLocked
	if err := s.appendWorkspaceOpLocked("chat.upsert", LocalChatUpsert{
		ID:           chat.ID,
		Title:        &title,
		ProjectID:    &projectID,
		RepoPath:     localOptionalString(chat.RepoPath),
		WorktreePath: localOptionalString(chat.WorktreePath),
		HostID:       &hostID,
		Model:        &model,
		Effort:       &effort,
		Mode:         &mode,
		Engine:       localOptionalString(chat.Engine),
		Role:         localOptionalString(chat.Role),
		BotID:        localOptionalString(chat.BotID),
		ParentChat:   localOptionalString(chat.ParentChat),
		CreatedAt:    &createdAt,
		UpdatedAt:    &updatedAt,
		AutoTitle:    &autoTitle,
		TitleLocked:  &titleLocked,
	}); err != nil {
		return err
	}
	if chat.SessionID != "" {
		return s.appendWorkspaceOpLocked("chat.session", ChatSessionOp{
			ID: chat.ID, SessionID: chat.SessionID,
		})
	}
	return nil
}

// CreateChatRow writes one new chat's workspace row synchronously, host
// binding included, so the first chat document write cannot reach a sync
// session before the binding does. A project chat takes its project's host,
// not the binding its creator guessed: a replica that never saw the row
// would otherwise bind a remote project's chat to itself. The host is
// written once (spec 7.7): an existing row is never rewritten.
func (s *Service) CreateChatRow(chat core.Chat) error {
	if chat.ID == "" {
		return errors.New("app: chat has an empty id")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.workspace.Chats[chat.ID] != nil {
		s.mu.Unlock()
		return nil
	}
	err := s.insertChatRowLocked(chat)
	s.mu.Unlock()
	if err == nil {
		// The binding is local work too: trigger a sync so the chat document
		// that follows is routed to this host on the next session.
		s.docChanged("workspace")
	}
	return err
}

// ClearChatSession forgets one chat's saved SDK session id in the workspace
// document. The host owns session_id, so a host that can no longer resume
// the id must remove it here; otherwise every restart, and every replica
// that reads the row, would load the dead id again.
func (s *Service) ClearChatSession(chatID string) error {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return errors.New("app: chat has an empty id")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	chat := s.workspace.Chats[chatID]
	if chat == nil || chat.Deleted || chat.SessionID == "" {
		s.mu.Unlock()
		return nil
	}
	err := s.appendWorkspaceOpLocked("chat.session", ChatSessionOp{ID: chatID, SessionID: ""})
	s.mu.Unlock()
	return err
}

// RebindChatHost moves one chat's workspace row to hostID. host_id is a
// last-writer-wins field, so the chat.upsert itself carries the new binding
// to every replica; the local projection follows through the normal apply
// path. A host reinstall mints a new id; the old binding would otherwise
// never point at a live host again. A saved session belongs to the host the
// chat leaves and v1 has no session migration, so the move clears it.
func (s *Service) RebindChatHost(chatID, hostID string) error {
	chatID = strings.TrimSpace(chatID)
	hostID = strings.TrimSpace(hostID)
	if chatID == "" {
		return errors.New("app: chat has an empty id")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if hostID == "" {
		hostID = s.deviceID
	}
	chat := s.workspace.Chats[chatID]
	clearSession := chat != nil && !chat.Deleted &&
		strings.TrimSpace(chat.SessionID) != "" && s.chatHostChangeLocked(chat, hostID)
	err := s.appendWorkspaceOpLocked("chat.upsert", LocalChatUpsert{ID: chatID, HostID: &hostID})
	if err == nil && clearSession {
		// The old host owns the transcript; resuming its id on the new host
		// fails every turn.
		err = s.appendWorkspaceOpLocked("chat.session", ChatSessionOp{ID: chatID, SessionID: ""})
	}
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}

// RebindProjectHost moves one project to hostID and every chat in it whose
// binding followed the project, returning the moved chat ids. Both writes
// carry host_id as the last-writer-wins field the doc core applies. A chat
// bound to another host stays there: its work already lives on that host.
// Every chat that actually moves loses its session id, which belongs to the
// host it left.
func (s *Service) RebindProjectHost(projectID, hostID string) ([]string, error) {
	projectID = strings.TrimSpace(projectID)
	hostID = strings.TrimSpace(hostID)
	if projectID == "" {
		return nil, errors.New("app: project has an empty id")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if hostID == "" {
		hostID = s.deviceID
	}
	project := s.workspace.Projects[projectID]
	if project == nil || project.Deleted {
		s.mu.Unlock()
		return nil, fmt.Errorf("app: project %s not found", projectID)
	}
	oldHost := project.HostID
	if oldHost == hostID {
		s.mu.Unlock()
		return nil, nil
	}
	if err := s.appendWorkspaceOpLocked("project.upsert", LocalProjectUpsert{
		ID: projectID, HostID: &hostID,
	}); err != nil {
		s.mu.Unlock()
		return nil, err
	}

	ids := make([]string, 0)
	for id, chat := range s.workspace.Chats {
		if chat == nil || chat.Deleted || chat.ProjectID != projectID {
			continue
		}
		if s.chatFollowsProjectLocked(chat, oldHost) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	moved := make([]string, 0, len(ids))
	var firstErr error
	for _, id := range ids {
		chat := s.workspace.Chats[id]
		// A moved chat leaves its session behind too: only the old host can
		// resume that transcript (spec 7.7).
		clearSession := chat != nil && !chat.Deleted &&
			strings.TrimSpace(chat.SessionID) != "" && s.chatHostChangeLocked(chat, hostID)
		if err := s.appendWorkspaceOpLocked("chat.upsert", LocalChatUpsert{
			ID: id, HostID: &hostID,
		}); err != nil {
			firstErr = err
			break
		}
		moved = append(moved, id)
		if clearSession {
			if err := s.appendWorkspaceOpLocked("chat.session", ChatSessionOp{
				ID: id, SessionID: "",
			}); err != nil {
				firstErr = err
				break
			}
		}
	}
	s.mu.Unlock()
	if firstErr == nil {
		s.docChanged("workspace")
	}
	return moved, firstErr
}

// chatFollowsProjectLocked reports whether a chat's binding travels with a
// project moving off oldHost. An empty binding is the local host for rows
// written before chat bindings existed.
func (s *Service) chatFollowsProjectLocked(chat *doc.ChatMeta, oldHost string) bool {
	if chat.HostID == oldHost {
		return true
	}
	return chat.HostID == "" && oldHost == s.deviceID
}

// chatHostChangeLocked reports whether writing hostID onto a chat row really
// moves it. An empty row binding is this device for rows written before chat
// bindings existed.
func (s *Service) chatHostChangeLocked(chat *doc.ChatMeta, hostID string) bool {
	if chat == nil {
		return false
	}
	current := strings.TrimSpace(chat.HostID)
	if current == "" {
		current = s.deviceID
	}
	return current != strings.TrimSpace(hostID)
}

// pruneDeletedChatsLocked removes the chat documents of tombstoned chats and
// returns the ids it removed, sorted. The workspace tombstone is the
// authority; the files are only history the person asked to delete. A file
// error is left for the next open to retry.
func (s *Service) pruneDeletedChatsLocked() []string {
	var pruned []string
	for id, meta := range s.workspace.Chats {
		if meta == nil || !meta.Deleted {
			continue
		}
		delete(s.chats, id)
		delete(s.docUse, id)
		delete(s.chatOps, id)
		delete(s.chatBytes, id)
		s.removeChatBlobWaitsLocked(id)
		if s.index != nil {
			s.index.DeleteMeta(id)
			s.invalidateChatItemsLocked(id)
		}
		if s.writer != nil {
			s.writer.DeleteChat(id)
		} else {
			_ = s.store.DeleteChat(id)
		}
		pruned = append(pruned, id)
	}
	if len(pruned) > 0 && s.writer != nil {
		s.writer.EnqueueTask(false, func() error {
			_, _ = s.PruneOrphanBlobs(BlobOrphanGrace)
			return nil
		})
	}
	sort.Strings(pruned)
	return pruned
}

// SetChatPrunedHook installs the App callback that stops turns of chats a
// peer tombstoned. It is called without the service lock.
func (s *Service) SetChatPrunedHook(fn func(chatID string)) {
	s.mu.Lock()
	s.chatPrunedHook = fn
	s.mu.Unlock()
}

// notifyChatPruned invokes the installed hook outside the service lock.
func (s *Service) notifyChatPruned(chatIDs []string) {
	if len(chatIDs) == 0 {
		return
	}
	s.mu.Lock()
	hook := s.chatPrunedHook
	s.mu.Unlock()
	if hook == nil {
		return
	}
	for _, id := range chatIDs {
		hook(id)
	}
}

// chatHostLocked is the host a new chat is bound to: its project's host, or
// this device when the chat has no project yet.
func (s *Service) chatHostLocked(projectID string) string {
	if projectID != "" {
		if project := s.workspace.Projects[projectID]; project != nil &&
			!project.Deleted && project.HostID != "" {
			return project.HostID
		}
	}
	return s.defaultHostLocked()
}

// newChatHostLocked picks the host for a chat row that does not exist yet.
// A project chat follows its live project row, because the project owns where
// the work runs and a client's remembered binding may be stale (a replica
// without the row invents one). The projectless rule is unchanged, and an
// unknown project keeps the caller's binding so a later repair can restore
// the real one.
func (s *Service) newChatHostLocked(projectID, hostID string) string {
	if projectID != "" {
		if project := s.workspace.Projects[projectID]; project != nil && !project.Deleted {
			if host := strings.TrimSpace(project.HostID); host != "" {
				return host
			}
			return s.defaultHostLocked()
		}
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || s.replica && hostID == s.deviceID {
		hostID = s.chatHostLocked(projectID)
	}
	return hostID
}

// chatDocLocked returns a chat document, loading it on first use. A hit
// refreshes its LRU position; a miss loads, registers and then evicts down to
// maxLoadedChatDocs. The op log is the authority, so an evicted document is
// not lost: the next access rebuilds it from disk (design 5.4).
func (s *Service) chatDocLocked(chatID string) (*doc.ChatDoc, error) {
	if chat := s.chats[chatID]; chat != nil {
		s.touchChatDocLocked(chatID)
		return chat, nil
	}
	chat, err := s.store.LoadChat(chatID)
	if err != nil {
		return nil, fmt.Errorf("app: load chat %s: %w", chatID, err)
	}
	ops, err := s.store.ReadChatOps(chatID)
	if err != nil {
		return nil, fmt.Errorf("app: read chat %s ops: %w", chatID, err)
	}
	// Register only after both reads succeed: a half-loaded document must
	// keep failing on access instead of looking like an empty chat.
	s.chatOps[chatID] = len(ops)
	s.chatBytes[chatID] = localOpsBytes(ops)
	for _, op := range ops {
		s.observeHLC(op.HLC)
	}
	s.registerChatDocLocked(chatID, chat)
	if s.index != nil && (s.writer == nil || !s.writer.HasPendingChat(chatID)) {
		s.index.UpdateFromDoc(s.store, chatID, chat)
	}
	s.evictChatDocsLocked(chatID)
	return chat, nil
}

// registerChatDocLocked installs a loaded document and refreshes the indexes
// derived from it. The caller owns the compaction counters.
func (s *Service) registerChatDocLocked(chatID string, chat *doc.ChatDoc) {
	s.chats[chatID] = chat
	s.observeChat(chat)
	s.reindexChatBlobWaitsLocked(chatID)
	s.touchChatDocLocked(chatID)
}

// touchChatDocLocked marks one resident document as the most recently used.
func (s *Service) touchChatDocLocked(chatID string) {
	s.docUseSeq++
	s.docUse[chatID] = s.docUseSeq
}

// SetActiveChatDoc pins the shown chat: eviction skips it until another chat
// replaces it. A remote chat id is harmless; it just never matches a
// resident local document.
func (s *Service) SetActiveChatDoc(chatID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeChat = chatID
	s.evictChatDocsLocked("")
}

// evictChatDocsLocked drops the least recently used chat documents until at
// most maxLoadedChatDocs are resident. It never writes a snapshot: every
// change is already durable in the op log (design 5.4).
func (s *Service) evictChatDocsLocked(keep string) {
	for len(s.chats) > maxLoadedChatDocs {
		victim := ""
		var oldest uint64
		for id := range s.chats {
			if id == s.activeChat || id == keep {
				continue
			}
			if s.writer != nil && s.writer.HasPendingChat(id) {
				continue
			}
			use := s.docUse[id]
			if victim == "" || use < oldest {
				victim, oldest = id, use
			}
		}
		if victim == "" {
			return
		}
		delete(s.chats, victim)
		delete(s.docUse, victim)
		delete(s.chatOps, victim)
		delete(s.chatBytes, victim)
	}
}

func (s *Service) appendWorkspaceOpLocked(typ string, payload any) error {
	seq := s.workspace.VV[s.deviceID] + 1
	op, err := doc.NewOp("workspace", s.deviceID, seq, s.nextHLC(), typ, payload)
	if err != nil {
		return err
	}
	if err := doc.ValidateWorkspaceOp(op); err != nil {
		return err
	}
	if err := s.workspace.Apply(op); err != nil {
		return fmt.Errorf("app: apply workspace op: %w", err)
	}
	s.refreshWorkspaceViewLocked()
	s.noteWorkspaceOpLocked(op)
	if s.writer != nil {
		s.writer.AppendWorkspaceOp(op, true)
	} else if err := s.store.AppendWorkspaceOp(op); err != nil {
		return fmt.Errorf("app: append workspace op: %w", err)
	}
	s.maybeCompactWorkspaceLocked()
	return nil
}

// nextHLC advances the local clock. It never returns a stamp at or below
// one already observed, even when the wall clock moved backwards.
func (s *Service) nextHLC() doc.HLC {
	now := time.Now().UnixMilli()
	if now > s.hlc.MS {
		s.hlc = doc.HLC{MS: now}
	} else {
		s.hlc = doc.HLC{MS: s.hlc.MS, Counter: s.hlc.Counter + 1}
	}
	return s.hlc
}

func (s *Service) observeHLC(hlc doc.HLC) {
	if hlc.Compare(s.hlc) > 0 {
		s.hlc = hlc
	}
}

func (s *Service) observeWorkspace(workspace *doc.Workspace) {
	for _, row := range workspace.BotMemory {
		s.observeHLC(row.Stamp.HLC)
	}
	for _, project := range workspace.Projects {
		for _, stamp := range project.Fields {
			s.observeHLC(stamp.HLC)
		}
	}
	for _, chat := range workspace.Chats {
		for _, stamp := range chat.Fields {
			s.observeHLC(stamp.HLC)
		}
	}
	for _, host := range workspace.Hosts {
		for _, stamp := range host.Fields {
			s.observeHLC(stamp.HLC)
		}
	}
	for _, op := range workspace.PendingOps() {
		s.observeHLC(op.HLC)
	}
}

func (s *Service) observeChat(chat *doc.ChatDoc) {
	for _, item := range chat.Items {
		s.observeHLC(item.HLC)
		for _, chunk := range item.Text {
			s.observeHLC(chunk.HLC)
		}
		for _, field := range item.Fields {
			s.observeHLC(field.Stamp.HLC)
		}
		if item.Exec != nil {
			s.observeHLC(item.Exec.Stamp.HLC)
		}
	}
	for _, op := range chat.PendingOps() {
		s.observeHLC(op.HLC)
	}
}

func (s *Service) noteWorkspaceOpLocked(op doc.Op) {
	s.workspaceOps++
	s.workspaceBytes += localOpBytes(op)
}

func (s *Service) noteChatOpLocked(chatID string, op doc.Op) {
	s.chatOps[chatID]++
	s.chatBytes[chatID] += localOpBytes(op)
}

func (s *Service) maybeCompactWorkspaceLocked() {
	if s.workspaceOps < localDocsCompactOps && s.workspaceBytes <= localDocsCompactBytes {
		return
	}
	pending := s.workspace.PendingOps()
	if s.writer != nil {
		s.writer.CompactWorkspace(s.workspace.CloneSnapshot(), pending)
	} else if err := s.store.CompactWorkspace(s.workspace); err != nil {
		return
	}
	s.workspaceOps = len(pending)
	s.workspaceBytes = localOpsBytes(pending)
}

func (s *Service) maybeCompactChatLocked(chatID string) {
	if s.chatOps[chatID] < localDocsCompactOps && s.chatBytes[chatID] <= localDocsCompactBytes {
		return
	}
	chat := s.chats[chatID]
	if chat == nil {
		return
	}
	pending := chat.PendingOps()
	if s.writer != nil {
		s.writer.CompactChat(chatID, chat.CloneSnapshot(), pending)
	} else if err := s.store.CompactChat(chat); err != nil {
		return
	}
	s.chatOps[chatID] = len(pending)
	s.chatBytes[chatID] = localOpsBytes(pending)
}

// LoadWarning reports chat documents that could not be read at open. The
// rest of the local layer stays usable.
func (s *Service) LoadWarning() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadWarning
}

// loadOrCreateDeviceID reads the stable device id, creating it on first
// open. A damaged file is an error: silently rotating the id would make the
// device look new to every peer.
func loadOrCreateDeviceID(dir string) (string, error) {
	path := filepath.Join(dir, localDocsDeviceFile)
	raw, err := os.ReadFile(path)
	if err == nil {
		id := strings.TrimSpace(string(raw))
		if !IsLocalHexID(id) {
			return "", fmt.Errorf("app: device file %s does not hold 16 lowercase hex", path)
		}
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("app: read device file: %w", err)
	}
	id := NewLocalHexID()
	if err := writeLocalFileAtomic(path, []byte(id)); err != nil {
		return "", fmt.Errorf("app: write device file: %w", err)
	}
	return id, nil
}

func writeLocalFileAtomic(path string, data []byte) error {
	return fileutil.WriteFileAtomic(path, data, fileutil.AtomicWriteOptions{Perm: 0o600, Fixed: true})
}

// NewLocalHexID returns 8 bytes of crypto randomness as 16 lowercase hex.
func NewLocalHexID() string { return core.NewHexID(8) }

// IsLocalHexID reports whether id is exactly 16 lowercase hex characters.
func IsLocalHexID(id string) bool { return core.IsHexID(id, 16) }

// localNotFound is hc's missing-document error shape, which isNotFound
// recognizes.
func localNotFound(name string) error {
	return &model.RPCError{Code: -32000, Message: "not_found: " + name}
}

func localOpBytes(op doc.Op) int64 {
	data, err := json.Marshal(op)
	if err != nil {
		return 0
	}
	return int64(len(data) + 1)
}

func localOpsBytes(ops []doc.Op) int64 {
	var n int64
	for _, op := range ops {
		n += localOpBytes(op)
	}
	return n
}

// BlobStored reports whether the durable store holds one blob. Unlike
// HasBlob, it tells a broken store apart from a missing blob, which the
// blob.check handler needs to answer honestly.
func (s *Service) BlobStored(blobID string) (bool, error) {
	s.mu.Lock()
	blobs, closed := s.blobs, s.closed
	s.mu.Unlock()
	if closed {
		return false, ErrClosed
	}
	if blobs == nil {
		return false, nil
	}
	return blobs.Has(blobID)
}

// PutBlob stores one blob after the caller verified its content address. The
// store writes through a temp file and rename, so a partial write is never
// observable, and a repeated upload costs nothing. It writes no document op.
//
// The id is registered as in flight before the write and cleared after it, so
// an orphan sweep that runs between the put and the later item.blob op keeps
// the bytes. The age grace in pruneOrphanBlobsLocked covers the same gap
// across restarts and for a put whose in-flight marker has already cleared.
func (s *Service) PutBlob(data []byte) (string, error) {
	id := blobstore.ID(data)
	s.mu.Lock()
	blobs, closed := s.blobs, s.closed
	if !closed && blobs != nil {
		if s.blobWrites == nil {
			s.blobWrites = make(map[string]int)
		}
		s.blobWrites[id]++
	}
	s.mu.Unlock()
	if closed {
		return "", ErrClosed
	}
	if blobs == nil {
		return "", errors.New("app: blob store unavailable")
	}
	defer s.finishBlobWrite(id)
	// Put dedupes by content address but does not say which case it took, so
	// check first: the hook reports new bytes once, not every re-upload.
	existed, err := blobs.Has(id)
	if err != nil {
		return "", err
	}
	if _, err := blobs.Put(data); err != nil {
		return "", err
	}
	if !existed {
		s.notifyBlobStored(id)
	}
	return id, nil
}

// finishBlobWrite drops one in-flight put marker.
func (s *Service) finishBlobWrite(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blobWrites[id] <= 1 {
		delete(s.blobWrites, id)
		return
	}
	s.blobWrites[id]--
}

// SetBlobStoredHook installs the one callback run after PutBlob stores new
// bytes. Like the document hook, it is called without the service lock.
func (s *Service) SetBlobStoredHook(fn func(blobID string)) {
	s.mu.Lock()
	s.BlobStoredHook = fn
	s.mu.Unlock()
}

// notifyBlobStored invokes the installed hook outside the service lock, so a
// listener may read the store or the documents without deadlocking.
func (s *Service) notifyBlobStored(blobID string) {
	s.mu.Lock()
	hook, closed := s.BlobStoredHook, s.closed
	s.mu.Unlock()
	if hook != nil && !closed {
		hook(blobID)
	}
}

// BlobRange reads one page of a blob from the durable store. offset and
// length are byte positions, not document versions; the store reads only the
// requested window.
func (s *Service) BlobRange(blobID string, offset, length int64) ([]byte, int64, bool, error) {
	s.mu.Lock()
	blobs, closed := s.blobs, s.closed
	s.mu.Unlock()
	if closed {
		return nil, 0, false, ErrClosed
	}
	if blobs == nil {
		return nil, 0, false, blobstore.ErrNotFound
	}
	return blobs.GetRange(blobID, offset, length)
}

// blobPruneResult reports one orphan sweep. The caller can log a removal or
// surface an error without re-reading the store.
type blobPruneResult struct {
	Scanned    int
	Removed    int
	FreedBytes int64
}

// setBlobPruneLogf installs the optional logger for orphan sweeps. A nil func
// keeps the service quiet, which is what tests and command-line tooling want.
func (s *Service) SetBlobPruneLogf(fn func(format string, args ...any)) {
	s.mu.Lock()
	s.BlobPruneLogf = fn
	s.mu.Unlock()
}

// PruneOrphanBlobs removes blobs no live chat document on this device names.
// It is the host-safe half of the eviction policy in design 10.1/16: the host
// never LRU-evicts a blob a non-deleted chat still needs, and an unreferenced
// blob is garbage whether its chat was deleted or its upload never became a
// row.
//
// minAge protects a blob written just before the document op that names it;
// pass 0 only in tests or a deliberate hard sweep. A negative value is treated
// as zero. The scan is skipped entirely when any live chat document cannot be
// read: deleting bytes under an unknown reference set could break a chat the
// scan simply failed to see.
func (s *Service) PruneOrphanBlobs(minAge time.Duration) (blobPruneResult, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return blobPruneResult{}, ErrClosed
	}
	blobs := s.blobs
	if blobs == nil {
		s.mu.Unlock()
		return blobPruneResult{}, errors.New("app: blob store unavailable")
	}
	if minAge < 0 {
		minAge = 0
	}
	dir := s.dir
	store := s.store
	index := s.index
	keep := make(map[string]bool)
	for id := range s.blobWrites {
		keep[id] = true
	}
	for id := range s.blobWaiters {
		keep[id] = true
	}
	deletedChats := make(map[string]bool)
	for id, meta := range s.workspace.Chats {
		if meta != nil && meta.Deleted {
			deletedChats[id] = true
		}
	}
	residentChecked := make(map[string]bool, len(s.chats))
	for id, chat := range s.chats {
		if deletedChats[id] || chat == nil {
			continue
		}
		residentChecked[id] = true
		for _, blobID := range chat.ReferencedBlobIDs() {
			keep[blobID] = true
		}
	}
	s.mu.Unlock()

	chatIDs, err := localChatDocIDs(dir)
	if err != nil {
		return blobPruneResult{}, fmt.Errorf("app: prune blobs: %w", err)
	}
	for _, chatID := range chatIDs {
		if deletedChats[chatID] || residentChecked[chatID] {
			continue
		}
		if index != nil {
			if entry, ok := index.ValidEntry(store, chatID); ok {
				for _, blobID := range entry.BlobIDs {
					keep[blobID] = true
				}
				continue
			}
		}
		chat, err := store.LoadChat(chatID)
		if err != nil {
			return blobPruneResult{}, fmt.Errorf("app: prune blobs: read chat %s: %w", chatID, err)
		}
		if index != nil && (s.writer == nil || !s.writer.HasPendingChat(chatID)) {
			index.UpdateFromDoc(store, chatID, chat)
		}
		for _, blobID := range chat.ReferencedBlobIDs() {
			keep[blobID] = true
		}
	}
	if index != nil && (s.writer == nil || !s.writer.HasAnyPending()) {
		_ = index.Save()
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return blobPruneResult{}, ErrClosed
	}
	for id := range s.blobWrites {
		keep[id] = true
	}
	for id := range s.blobWaiters {
		keep[id] = true
	}
	for id, chat := range s.chats {
		if meta := s.workspace.Chats[id]; meta != nil && meta.Deleted {
			continue
		}
		if chat == nil {
			continue
		}
		for _, blobID := range chat.ReferencedBlobIDs() {
			keep[blobID] = true
		}
	}
	logf := s.BlobPruneLogf
	s.mu.Unlock()

	pruned, err := blobs.Prune(keep, minAge)
	result := blobPruneResult{
		Scanned:    pruned.Scanned,
		Removed:    pruned.Removed,
		FreedBytes: pruned.FreedBytes,
	}
	if err != nil {
		if logf != nil {
			logf("prune failed after removing %d blob(s), freeing %d bytes: %v",
				result.Removed, result.FreedBytes, err)
		}
		return result, fmt.Errorf("app: prune blobs: %w", err)
	}
	if result.Removed > 0 && logf != nil {
		logf("pruned %d orphan blob(s), freeing %d bytes",
			result.Removed, result.FreedBytes)
	}
	return result, nil
}

// logBlobPruneLocked invokes the optional logger without re-locking. The
// logger is installed once at App open, before any sweep runs.
func (s *Service) logBlobPruneLocked(format string, args ...any) {
	if s.BlobPruneLogf != nil {
		s.BlobPruneLogf(format, args...)
	}
}

// reindexChatBlobWaitsLocked rebuilds one chat's entries in blobWaiters from
// its resident document. Only waiting_blob items count: they are the queues a
// new blob can unblock. The index outlives eviction, so a chat whose
// document is not resident still gets rescanned (design 5.5).
func (s *Service) reindexChatBlobWaitsLocked(chatID string) {
	s.removeChatBlobWaitsLocked(chatID)
	chat := s.chats[chatID]
	if chat == nil {
		return
	}
	for _, item := range chat.Items {
		if item.Exec == nil || item.Exec.State != "waiting_blob" {
			continue
		}
		for _, ref := range item.Blobs {
			if ref.BlobID == "" {
				continue
			}
			set := s.blobWaiters[ref.BlobID]
			if set == nil {
				set = make(map[string]bool)
				s.blobWaiters[ref.BlobID] = set
			}
			set[chatID] = true
		}
	}
}

// removeChatBlobWaitsLocked drops one chat from every waiting entry.
func (s *Service) removeChatBlobWaitsLocked(chatID string) {
	for blobID, set := range s.blobWaiters {
		if !set[chatID] {
			continue
		}
		delete(set, chatID)
		if len(set) == 0 {
			delete(s.blobWaiters, blobID)
		}
	}
}

// ChatsReferencingBlob lists the chats whose waiting_blob items name blobID,
// sorted. blob.put uses it to rescan only the queues a new blob can unblock.
// The index survives eviction, unlike the documents it was built from.
func (s *Service) ChatsReferencingBlob(blobID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || blobID == "" {
		return nil
	}
	set := s.blobWaiters[blobID]
	out := make([]string, 0, len(set))
	for chatID := range set {
		out = append(out, chatID)
	}
	sort.Strings(out)
	return out
}

// The payloads below are the workspace op shapes in doc/workspace.go. The
// pointers make "only changed fields" explicit in the JSON.
type LocalProjectUpsert struct {
	ID        string  `json:"id"`
	Name      *string `json:"name,omitempty"`
	Machine   *string `json:"machine,omitempty"`
	HostID    *string `json:"host_id,omitempty"`
	Path      *string `json:"path,omitempty"`
	CreatedAt *int64  `json:"created_at,omitempty"`
	// Bots replaces the whole list. A nil pointer leaves the stored list
	// alone; a non-nil pointer (including an empty list) replaces it and
	// clears the legacy bot field in the same op.
	Bots *[]doc.Bot `json:"bots,omitempty"`
	// BotHome and Owner follow the same pointer rule. A non-nil empty Owner
	// clears the assignment.
	BotHome *bool             `json:"bot_home,omitempty"`
	Owner   *doc.ProjectOwner `json:"owner,omitempty"`
}

type LocalChatUpsert struct {
	ID           string  `json:"id"`
	Title        *string `json:"title,omitempty"`
	ProjectID    *string `json:"project_id,omitempty"`
	RepoPath     *string `json:"repo_path,omitempty"`
	WorktreePath *string `json:"worktree_path,omitempty"`
	HostID       *string `json:"host_id,omitempty"`
	Model        *string `json:"model,omitempty"`
	Effort       *string `json:"effort,omitempty"`
	Mode         *string `json:"mode,omitempty"`
	Engine       *string `json:"engine,omitempty"`
	Role         *string `json:"role,omitempty"`
	BotID        *string `json:"bot_id,omitempty"`
	ParentChat   *string `json:"parent_chat,omitempty"`
	CreatedAt    *int64  `json:"created_at,omitempty"`
	UpdatedAt    *int64  `json:"updated_at,omitempty"`
	AutoTitle    *bool   `json:"auto_title,omitempty"`
	TitleLocked  *bool   `json:"title_locked,omitempty"`
	ArchivedAt   *int64  `json:"archived_at,omitempty"`
}

// localOptionalString writes a field only when it carries a value, so a user
// chat's row stays shaped like one written before the bot fields existed.
func localOptionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// botDocRecord maps a project's bot record to the document shape. A nil
// record stays nil so no write can invent one; the project row is what names
// the owner, and Project.ProjectBot fills an empty project_id on the way out.
func botDocRecord(bot *core.Bot) *doc.Bot {
	if bot == nil {
		return nil
	}
	return &doc.Bot{
		ID:             bot.ID,
		ProjectID:      bot.ProjectID,
		Name:           bot.Name,
		Instructions:   bot.Instructions,
		Model:          bot.Model,
		Effort:         bot.Effort,
		MemoryScope:    bot.MemoryScope,
		ProactiveLevel: bot.ProactiveLevel,
		Skills:         append([]string(nil), bot.Skills...),
		Created:        bot.Created,
	}
}

// botDocRecords maps a bot list to the document shape. It always returns a
// non-nil slice so an empty list marshals as `[]`: that is the explicit "this
// project has no bots" write, distinct from an omitted field.
func botDocRecords(bots []core.Bot) *[]doc.Bot {
	out := make([]doc.Bot, len(bots))
	for i, bot := range bots {
		record := botDocRecord(&bot)
		out[i] = *record
	}
	return &out
}

// botsFromDocRecords maps a stored bot list back to the app's type.
func botsFromDocRecords(records []doc.Bot) []core.Bot {
	if len(records) == 0 {
		return nil
	}
	out := make([]core.Bot, len(records))
	for i := range records {
		out[i] = *botFromDocRecord(&records[i])
	}
	return out
}

// projectBotWriteList is the bot list a project value wants written. A nil
// Bots is "leave the stored list alone". A legacy-only value (Bots nil, Bot
// set) is written as a one-element list, so a caller that predates the list
// shape does not lose its record.
func projectBotWriteList(project core.Project) ([]core.Bot, bool) {
	if project.Bots != nil {
		return project.Bots, true
	}
	if project.Bot != nil {
		return []core.Bot{project.Bot.Clone()}, true
	}
	return nil, false
}

// botFromDocRecord maps a stored bot record back to the app's type. A row
// written before bots existed has no record and decodes as nil, which is what
// "this project has no bot yet" means to the app.
func botFromDocRecord(record *doc.Bot) *core.Bot {
	if record == nil {
		return nil
	}
	bot := core.Bot{
		ID:             record.ID,
		ProjectID:      record.ProjectID,
		Name:           record.Name,
		Instructions:   record.Instructions,
		Model:          record.Model,
		Effort:         record.Effort,
		MemoryScope:    record.MemoryScope,
		ProactiveLevel: record.ProactiveLevel,
		Skills:         append([]string(nil), record.Skills...),
		Created:        record.Created,
	}
	return &bot
}

type ChatSessionOp struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
}

type localDelete struct {
	ID string `json:"id"`
}

type localHostUpsert struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	LastSeenMS int64  `json:"last_seen_ms"`
}
