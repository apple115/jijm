package localstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"jijm/internal/doc"
	"jijm/internal/fsutil"
)

const (
	chatIndexFileName = "chat-index.json"
	chatIndexVersion  = 1
)

type FileStamp struct {
	Bytes   int64 `json:"bytes"`
	MtimeNS int64 `json:"mtime_ns"`
}

func (a *FileStamp) Equal(b *FileStamp) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Bytes == b.Bytes && a.MtimeNS == b.MtimeNS
}

type ChatIndexEntry struct {
	VV             doc.VV     `json:"vv,omitempty"`
	MaxHLC         doc.HLC    `json:"max_hlc,omitempty"`
	Snapshot       *FileStamp `json:"snapshot,omitempty"`
	Ops            *FileStamp `json:"ops,omitempty"`
	BlobIDs        []string   `json:"blob_ids,omitempty"`
	HasActiveExec  bool       `json:"has_active_exec,omitempty"`
	HasRunningExec bool       `json:"has_running_exec,omitempty"`
}

type chatIndexFile struct {
	Version int                       `json:"version"`
	Chats   map[string]ChatIndexEntry `json:"chats"`
}

type ChatIndex struct {
	mu      sync.RWMutex
	dir     string
	entries map[string]ChatIndexEntry
	dirty   bool
}

func LoadChatIndex(dir string) *ChatIndex {
	idx := &ChatIndex{
		dir:     dir,
		entries: make(map[string]ChatIndexEntry),
	}
	raw, err := os.ReadFile(filepath.Join(dir, chatIndexFileName))
	if err != nil {
		return idx
	}
	var decoded chatIndexFile
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Version != chatIndexVersion {
		return idx
	}
	if decoded.Chats != nil {
		idx.entries = decoded.Chats
	}
	return idx
}

func StatFile(path string) (*FileStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &FileStamp{
		Bytes:   info.Size(),
		MtimeNS: info.ModTime().UnixNano(),
	}, nil
}

func (idx *ChatIndex) ValidEntry(store *doc.Store, chatID string) (ChatIndexEntry, bool) {
	if idx == nil || store == nil || chatID == "" {
		return ChatIndexEntry{}, false
	}
	idx.mu.RLock()
	entry, ok := idx.entries[chatID]
	idx.mu.RUnlock()
	if !ok {
		return ChatIndexEntry{}, false
	}
	snapStamp, err := StatFile(store.ChatSnapshotPath(chatID))
	if err != nil {
		return ChatIndexEntry{}, false
	}
	opsStamp, err := StatFile(store.ChatOpsPath(chatID))
	if err != nil {
		return ChatIndexEntry{}, false
	}
	if !entry.Snapshot.Equal(snapStamp) || !entry.Ops.Equal(opsStamp) {
		return ChatIndexEntry{}, false
	}
	return cloneChatIndexEntry(entry), true
}

func (idx *ChatIndex) UpdateFromDoc(store *doc.Store, chatID string, chat *doc.ChatDoc) {
	if idx == nil || store == nil || chat == nil || chatID == "" {
		return
	}
	snapStamp, err := StatFile(store.ChatSnapshotPath(chatID))
	if err != nil {
		return
	}
	opsStamp, err := StatFile(store.ChatOpsPath(chatID))
	if err != nil {
		return
	}
	entry := BuildChatIndexEntry(chat, snapStamp, opsStamp)
	idx.mu.Lock()
	idx.entries[chatID] = entry
	idx.dirty = true
	idx.mu.Unlock()
}

func BuildChatIndexEntry(chat *doc.ChatDoc, snapStamp, opsStamp *FileStamp) ChatIndexEntry {
	vv := make(doc.VV, len(chat.VV))
	for k, v := range chat.VV {
		vv[k] = v
	}
	var maxHLC doc.HLC
	var hasActive, hasRunning bool
	for _, item := range chat.Items {
		if item == nil {
			continue
		}
		if item.HLC.Compare(maxHLC) > 0 {
			maxHLC = item.HLC
		}
		for _, ch := range item.Text {
			if ch.HLC.Compare(maxHLC) > 0 {
				maxHLC = ch.HLC
			}
		}
		for _, f := range item.Fields {
			if f.Stamp.HLC.Compare(maxHLC) > 0 {
				maxHLC = f.Stamp.HLC
			}
		}
		if item.Exec != nil {
			if item.Exec.Stamp.HLC.Compare(maxHLC) > 0 {
				maxHLC = item.Exec.Stamp.HLC
			}
			switch item.Exec.State {
			case "running":
				hasRunning = true
				hasActive = true
			case "queued", "waiting_blob":
				hasActive = true
			}
		} else if item.Kind == "user" {
			hasActive = true
		}
	}
	blobs := chat.ReferencedBlobIDs()
	sort.Strings(blobs)
	return ChatIndexEntry{
		VV:             vv,
		MaxHLC:         maxHLC,
		Snapshot:       snapStamp,
		Ops:            opsStamp,
		BlobIDs:        blobs,
		HasActiveExec:  hasActive,
		HasRunningExec: hasRunning,
	}
}

func (idx *ChatIndex) Delete(chatID string) {
	if idx == nil || chatID == "" {
		return
	}
	idx.mu.Lock()
	if _, ok := idx.entries[chatID]; ok {
		delete(idx.entries, chatID)
		idx.dirty = true
	}
	idx.mu.Unlock()
}

func (idx *ChatIndex) Reset() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	idx.entries = make(map[string]ChatIndexEntry)
	idx.dirty = true
	idx.mu.Unlock()
}

func (idx *ChatIndex) Save() error {
	if idx == nil || idx.dir == "" {
		return nil
	}
	idx.mu.Lock()
	if !idx.dirty {
		idx.mu.Unlock()
		return nil
	}
	snap := make(map[string]ChatIndexEntry, len(idx.entries))
	for k, v := range idx.entries {
		snap[k] = cloneChatIndexEntry(v)
	}
	idx.dirty = false
	idx.mu.Unlock()

	data, err := json.Marshal(chatIndexFile{
		Version: chatIndexVersion,
		Chats:   snap,
	})
	if err != nil {
		idx.markDirty()
		return err
	}
	path := filepath.Join(idx.dir, chatIndexFileName)
	if err := fsutil.WriteFileAtomic(path, data, fsutil.AtomicWriteOptions{
		Perm:   0o600,
		Fixed:  true,
		NoSync: true,
	}); err != nil {
		idx.markDirty()
		return err
	}
	return nil
}

func (idx *ChatIndex) markDirty() {
	idx.mu.Lock()
	idx.dirty = true
	idx.mu.Unlock()
}

func cloneChatIndexEntry(e ChatIndexEntry) ChatIndexEntry {
	cp := e
	if len(e.VV) > 0 {
		cp.VV = make(doc.VV, len(e.VV))
		for k, v := range e.VV {
			cp.VV[k] = v
		}
	}
	if e.Snapshot != nil {
		s := *e.Snapshot
		cp.Snapshot = &s
	}
	if e.Ops != nil {
		o := *e.Ops
		cp.Ops = &o
	}
	if len(e.BlobIDs) > 0 {
		cp.BlobIDs = append([]string(nil), e.BlobIDs...)
	}
	return cp
}
