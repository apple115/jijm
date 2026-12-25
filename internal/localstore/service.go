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

const (
	localDocsDeviceFile = "device"

	localDocsMigrationMarker = "migration.done"

	localDocsCompactBytes = 4 << 20
	localDocsCompactOps   = 4096

	localRepairScanBytes = 8 << 20

	localHostTouchEvery = 5 * time.Minute

	maxLoadedChatDocs = 3

	BlobOrphanGrace = 10 * time.Minute
)

var ErrClosed = errors.New("app: local docs service is closed")

var ErrLocked = model.ErrLocked

type Service struct {
	mu          sync.Mutex
	store       *doc.Store
	dir         string
	deviceID    string
	replica     bool
	replicaHost string
	workspace   *doc.Workspace

	joinedWorkspace bool

	lastHostTouchMS int64
	chats           map[string]*doc.ChatDoc

	docUse     map[string]uint64
	docUseSeq  uint64
	activeChat string

	blobWaiters map[string]map[string]bool

	blobWrites map[string]int

	BlobPruneLogf func(format string, args ...any)

	revisions map[string]uint64

	hlc doc.HLC

	workspaceOps   int
	workspaceBytes int64
	chatOps        map[string]int
	chatBytes      map[string]int64

	lock *os.File

	blobs *blobstore.Store

	loadWarning error

	docChangeHook func(docID string)

	chatPrunedHook func(chatID string)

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
			batch := []chatItemsCacheJob{job}
			closed := false
		drainBatch:
			for {
				select {
				case extra, ok := <-jobs:
					if !ok {
						closed = true
						break drainBatch
					}
					batch = append(batch, extra)
				default:
					break drainBatch
				}
			}
			latest := make(map[string]chatItemsCacheJob)
			var order []string
			var barriers []chan struct{}
			for _, j := range batch {
				if j.done != nil {
					barriers = append(barriers, j.done)
					continue
				}
				if _, seen := latest[j.chatID]; !seen {
					order = append(order, j.chatID)
				}
				latest[j.chatID] = j
			}
			s.mu.Lock()
			store := s.chatItemCache
			s.mu.Unlock()
			if store != nil {
				for _, id := range order {
					j := latest[id]
					_ = store(j.chatID, j.items, j.vv, j.gen)
				}
			}
			s.drainPendingClears()
			for _, done := range barriers {
				close(done)
			}
			if closed {
				return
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

func (s *Service) load() error {
	workspace, err := s.store.LoadWorkspace()
	if err != nil {
		return fmt.Errorf("app: load workspace: %w", err)
	}
	newWorkspace := workspace.WorkspaceID == ""
	if newWorkspace {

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

			if s.index != nil {
				s.index.Delete(id)
			}
			_ = s.store.DeleteChat(id)
		}
	}

	if !s.replica {
		if err := s.RefreshLocalHost(); err != nil {
			return fmt.Errorf("app: record local host: %w", err)
		}
	}
	if newWorkspace {

		if err := s.store.SaveWorkspace(s.workspace); err != nil {
			return fmt.Errorf("app: save new workspace: %w", err)
		}
	}
	return nil
}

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

func (s *Service) RefreshLocalHost() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return s.appendHostUpsertLocked()
}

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

func (s *Service) MigrationDone() bool {
	_, err := os.Stat(s.migrationMarkerPath())
	return err == nil
}

func (s *Service) migrationMarkerPath() string {
	return filepath.Join(s.dir, localDocsMigrationMarker)
}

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

type localMigrationMarker struct {
	Projects      int   `json:"projects"`
	Chats         int   `json:"chats"`
	Items         int   `json:"items"`
	Truncated     int   `json:"truncated"`
	Skipped       int   `json:"skipped,omitempty"`
	CompletedAtMS int64 `json:"completed_at_ms"`
}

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

func (s *Service) ProjectList() []core.Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectListLocked()
}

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

func (s *Service) ChatTitle(chatID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat := s.workspace.Chats[chatID]
	if chat == nil || chat.Deleted {
		return "", false
	}
	return chat.Title, true
}

func (s *Service) chatHostNameLocked(hostID string) string {
	if hostID == "" || hostID == s.deviceID {
		return ""
	}
	if name := s.machineForHostLocked(hostID); name != "" {
		return name
	}
	return hostID
}

func (s *Service) ChatHostBinding(projectID string) (hostID, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hostID = s.chatHostLocked(projectID)
	return hostID, s.chatHostNameLocked(hostID)
}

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

func (s *Service) ProjectDeleted(projectID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	project := s.workspace.Projects[projectID]
	return project != nil && project.Deleted
}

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

	lastProject := make(map[string]string)
	for _, op := range ops {
		if op.Type != "chat.upsert" {
			continue
		}
		var payload LocalChatUpsert
		if err := json.Unmarshal(op.Payload, &payload); err != nil {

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

func (s *Service) machineForHostLocked(hostID string) string {
	if hostID == "" || hostID == s.deviceID {
		return ""
	}
	if host := s.workspace.Hosts[hostID]; host != nil && strings.TrimSpace(host.Name) != "" {
		return host.Name
	}
	return hostID
}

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

		return false, nil
	}
	if existing == nil {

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

	if incoming, ok := projectBotWriteList(project); ok {
		stored, _ := core.NormalizeProjectBots(project.ID,
			botsFromDocRecords(existing.Bots), botFromDocRecord(existing.Bot))
		normalized, _ := core.NormalizeProjectBots(project.ID, incoming, nil)

		legacyShape := existing.Bots == nil && existing.Bot != nil
		if legacyShape || !core.SameBotList(normalized, stored) {
			payload.Bots = botDocRecords(normalized)
			changed = true
		}
	}

	if !changed {
		return false, nil
	}
	if err := s.appendWorkspaceOpLocked("project.upsert", payload); err != nil {
		return false, err
	}
	return true, nil
}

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

		s.docChanged("workspace")
	}
	return err
}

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

		err = s.appendWorkspaceOpLocked("chat.session", ChatSessionOp{ID: chatID, SessionID: ""})
	}
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}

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

func (s *Service) chatFollowsProjectLocked(chat *doc.ChatMeta, oldHost string) bool {
	if chat.HostID == oldHost {
		return true
	}
	return chat.HostID == "" && oldHost == s.deviceID
}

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

func (s *Service) SetChatPrunedHook(fn func(chatID string)) {
	s.mu.Lock()
	s.chatPrunedHook = fn
	s.mu.Unlock()
}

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

func (s *Service) chatHostLocked(projectID string) string {
	if projectID != "" {
		if project := s.workspace.Projects[projectID]; project != nil &&
			!project.Deleted && project.HostID != "" {
			return project.HostID
		}
	}
	return s.defaultHostLocked()
}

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

func (s *Service) registerChatDocLocked(chatID string, chat *doc.ChatDoc) {
	s.chats[chatID] = chat
	s.observeChat(chat)
	s.reindexChatBlobWaitsLocked(chatID)
	s.touchChatDocLocked(chatID)
}

func (s *Service) touchChatDocLocked(chatID string) {
	s.docUseSeq++
	s.docUse[chatID] = s.docUseSeq
}

func (s *Service) SetActiveChatDoc(chatID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeChat = chatID
	s.evictChatDocsLocked("")
}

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

func (s *Service) LoadWarning() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadWarning
}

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

func NewLocalHexID() string { return core.NewHexID(8) }

func IsLocalHexID(id string) bool { return core.IsHexID(id, 16) }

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

func (s *Service) finishBlobWrite(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blobWrites[id] <= 1 {
		delete(s.blobWrites, id)
		return
	}
	s.blobWrites[id]--
}

func (s *Service) SetBlobStoredHook(fn func(blobID string)) {
	s.mu.Lock()
	s.BlobStoredHook = fn
	s.mu.Unlock()
}

func (s *Service) notifyBlobStored(blobID string) {
	s.mu.Lock()
	hook, closed := s.BlobStoredHook, s.closed
	s.mu.Unlock()
	if hook != nil && !closed {
		hook(blobID)
	}
}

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

type blobPruneResult struct {
	Scanned    int
	Removed    int
	FreedBytes int64
}

func (s *Service) SetBlobPruneLogf(fn func(format string, args ...any)) {
	s.mu.Lock()
	s.BlobPruneLogf = fn
	s.mu.Unlock()
}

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

func (s *Service) logBlobPruneLocked(format string, args ...any) {
	if s.BlobPruneLogf != nil {
		s.BlobPruneLogf(format, args...)
	}
}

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

type LocalProjectUpsert struct {
	ID        string  `json:"id"`
	Name      *string `json:"name,omitempty"`
	Machine   *string `json:"machine,omitempty"`
	HostID    *string `json:"host_id,omitempty"`
	Path      *string `json:"path,omitempty"`
	CreatedAt *int64  `json:"created_at,omitempty"`

	Bots *[]doc.Bot `json:"bots,omitempty"`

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

func localOptionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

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

func botDocRecords(bots []core.Bot) *[]doc.Bot {
	out := make([]doc.Bot, len(bots))
	for i, bot := range bots {
		record := botDocRecord(&bot)
		out[i] = *record
	}
	return &out
}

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

func projectBotWriteList(project core.Project) ([]core.Bot, bool) {
	if project.Bots != nil {
		return project.Bots, true
	}
	if project.Bot != nil {
		return []core.Bot{project.Bot.Clone()}, true
	}
	return nil, false
}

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
