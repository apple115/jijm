package hostcore

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"

	"jijm/internal/blobstore"
)

// changeSnapshotMissing is the explicit snapshot reference for a path that
// did not exist at that side of a change. An empty file has its own real
// content hash instead, so "missing" and "empty" stay distinct.
const changeSnapshotMissing = "missing"

// Small files travel with the chat item so the journal UI never has to ask
// for current disk state to render history. Larger files keep only their
// snapshot reference and fall back to the patch path.
const changeSnapshotTextLimit = 128 * 1024

// changeSnapshots is the host's content-addressed store for before/after
// file texts. Identical versions across turns and chats share one blob.
type changeSnapshots struct {
	mu    sync.Mutex
	store *blobstore.Store
	mem   map[string][]byte
}

func (r *ChatRuntime) snapshots() *changeSnapshots {
	r.snapshotOnce.Do(func() {
		cs := &changeSnapshots{mem: make(map[string][]byte)}
		dir := ""
		if settings := r.settingsPath(); settings != "" {
			dir = filepath.Join(filepath.Dir(settings), "change-snapshots")
		} else if cwd := r.cfg.Cwd; cwd != "" {
			sum := sha256.Sum256([]byte(filepath.Clean(cwd)))
			dir = filepath.Join(os.TempDir(), "jijm-change-snapshots-"+hex.EncodeToString(sum[:8]))
		}
		if dir != "" {
			if store, err := blobstore.Open(dir, 512<<20); err == nil {
				cs.store = store
			}
		}
		r.snapshotStoreValue = cs
	})
	return r.snapshotStoreValue
}

func (cs *changeSnapshots) put(data []byte) string {
	if cs == nil {
		return ""
	}
	encoded := encodeChangeSnapshot(data)
	id := hex.EncodeToString(func() []byte { sum := sha256.Sum256(encoded); return sum[:] }())
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.store != nil {
		if _, err := cs.store.Put(encoded); err == nil {
			delete(cs.mem, id)
			return id
		}
	}
	cs.mem[id] = append([]byte(nil), encoded...)
	return id
}

func (cs *changeSnapshots) get(id string) ([]byte, bool) {
	if cs == nil || id == "" || id == changeSnapshotMissing {
		return nil, id == changeSnapshotMissing
	}
	cs.mu.Lock()
	encoded, ok := cs.mem[id]
	cs.mu.Unlock()
	if !ok && cs.store != nil {
		data, err := cs.store.Get(id)
		if err != nil {
			return nil, false
		}
		encoded = data
	}
	if !ok && encoded == nil {
		return nil, false
	}
	plain, err := decodeChangeSnapshot(encoded)
	if err != nil {
		return nil, false
	}
	return plain, true
}

func encodeChangeSnapshot(data []byte) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(data)
	_ = zw.Close()
	return buf.Bytes()
}

func decodeChangeSnapshot(data []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

func (r *ChatRuntime) snapshotRef(v workspaceFileVersion) string {
	if !v.ok {
		return ""
	}
	if !v.exists {
		return changeSnapshotMissing
	}
	return r.snapshots().put(v.data)
}
