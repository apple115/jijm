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

const changeSnapshotMissing = "missing"

const changeSnapshotTextLimit = 128 * 1024

const changeSnapshotMemLimit = 16 << 20

type changeSnapshots struct {
	mu       sync.Mutex
	store    *blobstore.Store
	mem      map[string][]byte
	memBytes int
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
			if old, ok := cs.mem[id]; ok {
				cs.memBytes -= len(old)
				delete(cs.mem, id)
			}
			return id
		}
	}
	if old, ok := cs.mem[id]; ok {
		if len(old) == len(encoded) {
			return id
		}
		next := cs.memBytes - len(old) + len(encoded)
		if next > changeSnapshotMemLimit {
			return ""
		}
		cs.mem[id] = append([]byte(nil), encoded...)
		cs.memBytes = next
		return id
	}
	if cs.memBytes+len(encoded) > changeSnapshotMemLimit {
		return ""
	}
	cs.mem[id] = append([]byte(nil), encoded...)
	cs.memBytes += len(encoded)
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
	ref, _ := r.snapshotRefStored(v)
	return ref
}

func (r *ChatRuntime) snapshotRefStored(v workspaceFileVersion) (ref string, blobBacked bool) {
	if !v.ok {
		return "", false
	}
	if !v.exists {
		return changeSnapshotMissing, r != nil && r.cfg.Docs != nil
	}
	if r != nil && r.cfg.Docs != nil {
		if id, err := r.cfg.Docs.PutBlob(v.data); err == nil && id != "" {
			return id, true
		}
	}
	return r.snapshots().put(v.data), false
}
