package hostcore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"jijm/internal/blobstore"
	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/model"
)

type BlobTransfer struct {
	svc    core.DocService
	hostID string

	mu       sync.Mutex
	inFlight map[string]bool

	uploaded map[string]bool

	scannedVV map[string]doc.VV
	lastErr   error
}

func NewBlobTransfer(svc core.DocService, hostID string) *BlobTransfer {
	return &BlobTransfer{
		svc:       svc,
		hostID:    hostID,
		inFlight:  make(map[string]bool),
		uploaded:  make(map[string]bool),
		scannedVV: make(map[string]doc.VV),
	}
}

func (b *BlobTransfer) RunEventPump(ctx context.Context, client core.PairedClient) {
	if client == nil {
		return
	}
	events := client.Events()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			if event.Name != "blob.wanted" {
				continue
			}
			var wanted struct {
				IDs []string `json:"ids"`
			}
			if err := json.Unmarshal(event.Data, &wanted); err != nil {
				b.noteError(fmt.Errorf("app: decode blob.wanted: %w", err))
				continue
			}
			for _, id := range wanted.IDs {
				if ctx.Err() != nil {
					return
				}
				b.uploadWanted(ctx, client, id)
			}
		}
	}
}

func (b *BlobTransfer) uploadWanted(ctx context.Context, client core.PairedClient, id string) {
	if !core.ValidBlobID(id) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inFlight[id] || b.uploaded[id] {
		return
	}
	stored, err := b.svc.BlobStored(id)
	if err != nil {
		b.lastErr = err
		return
	}
	if !stored {
		return
	}
	b.inFlight[id] = true
	defer delete(b.inFlight, id)
	if err := b.sendBlob(ctx, client, id); err != nil {
		b.lastErr = err
		return
	}
	b.uploaded[id] = true
}

func (b *BlobTransfer) RunPass(ctx context.Context, client core.PairedClient) {
	if client == nil || b.svc == nil {
		return
	}
	store := newClientSyncStore(b.svc, b.hostID, nil, nil)
	if store == nil {
		return
	}
	docs, err := store.Docs()
	if err != nil {
		b.noteError(err)
		return
	}
	b.runPassDocs(ctx, client, docs)
}

func (b *BlobTransfer) RunPassForDocs(ctx context.Context, client core.PairedClient, docs []string) {
	if client == nil || b.svc == nil || len(docs) == 0 {
		return
	}
	b.runPassDocs(ctx, client, docs)
}

func (b *BlobTransfer) runPassDocs(ctx context.Context, client core.PairedClient, docs []string) {
	b.mu.Lock()
	b.lastErr = nil
	b.mu.Unlock()

	refs, scanned := b.scanChatBlobRefs(docs)

	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ctx.Err() != nil || sessionDead(client) {
			return
		}
		if seen[ref.id] {
			continue
		}
		seen[ref.id] = true
		b.fetchMissing(ctx, client, ref.id)
	}

	deviceID := b.svc.DeviceID()
	seen = make(map[string]bool, len(refs))
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.kind != string(core.ChatUser) || ref.author != deviceID || !queuedBlobState(ref.state) || seen[ref.id] {
			continue
		}
		seen[ref.id] = true
		ids = append(ids, ref.id)
	}
	for start := 0; start < len(ids); start += model.MaxBlobCheckIDs {
		if ctx.Err() != nil || sessionDead(client) {
			return
		}
		end := start + model.MaxBlobCheckIDs
		if end > len(ids) {
			end = len(ids)
		}
		var check model.BlobCheckResult
		if err := client.Call(ctx, "blob.check", map[string]any{"ids": ids[start:end]}, &check); err != nil {
			b.noteError(err)
			continue
		}
		for _, id := range check.Missing {
			if ctx.Err() != nil || sessionDead(client) {
				return
			}
			b.uploadHeld(ctx, client, id)
		}
	}

	b.mu.Lock()
	clean := b.lastErr == nil
	if clean && len(scanned) > 0 {
		if b.scannedVV == nil {
			b.scannedVV = make(map[string]doc.VV, len(scanned))
		}
		for docID, vv := range scanned {
			b.scannedVV[docID] = cloneSyncVV(vv)
		}
	}
	b.mu.Unlock()
}

func (b *BlobTransfer) scanChatBlobRefs(docs []string) ([]remoteBlobRef, map[string]doc.VV) {
	var refs []remoteBlobRef
	scanned := make(map[string]doc.VV)
	for _, docID := range docs {
		if !strings.HasPrefix(docID, "chat-") {
			continue
		}
		curVV, err := b.svc.SyncVV(docID)
		if err != nil {
			b.noteError(err)
			continue
		}
		b.mu.Lock()
		prevVV, alreadyScanned := b.scannedVV[docID]
		b.mu.Unlock()
		if alreadyScanned && sameSyncVV(curVV, prevVV) {
			continue
		}
		docRefs, vv, err := b.svc.SyncChatBlobRefs(docID)
		if err != nil {
			b.noteError(err)
			continue
		}
		scanned[docID] = vv
		for _, r := range docRefs {
			refs = append(refs, remoteBlobRef{
				id:     r.ID,
				kind:   r.Kind,
				author: r.Author,
				state:  r.State,
			})
		}
	}
	return refs, scanned
}

type remoteBlobRef struct {
	id     string
	kind   string
	author string
	state  string
}

func chatSnapshotBlobRefs(raw json.RawMessage) []remoteBlobRef {
	var chat doc.ChatDoc
	if err := json.Unmarshal(raw, &chat); err != nil {
		return nil
	}
	ids := make([]string, 0, len(chat.Items))
	for id := range chat.Items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	refs := make([]remoteBlobRef, 0)
	for _, id := range ids {
		item := chat.Items[id]
		if item == nil {
			continue
		}
		state := ""
		if item.Exec != nil {
			state = item.Exec.State
		}
		for _, blob := range item.Blobs {
			refs = append(refs, remoteBlobRef{
				id:     blob.BlobID,
				kind:   item.Kind,
				author: item.Author,
				state:  state,
			})
		}
	}
	return refs
}

func queuedBlobState(state string) bool {
	return state == "" || state == "queued" || state == "waiting_blob"
}

func (b *BlobTransfer) fetchMissing(ctx context.Context, client core.PairedClient, id string) {
	if !core.ValidBlobID(id) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inFlight[id] {
		return
	}
	stored, err := b.svc.BlobStored(id)
	if err != nil {
		b.lastErr = err
		return
	}
	if stored {
		return
	}
	b.inFlight[id] = true
	defer delete(b.inFlight, id)
	data, err := b.getBlob(ctx, client, id)
	if err != nil {
		b.lastErr = err
		return
	}
	if _, err := b.svc.PutBlob(data); err != nil {
		b.lastErr = err
	}
}

func (b *BlobTransfer) getBlob(ctx context.Context, client core.PairedClient, id string) ([]byte, error) {
	out := make([]byte, 0, model.MaxBlobGetBytes)
	var offset int64
	for pages := 0; ; pages++ {
		if pages > model.MaxBlobBytes/model.MaxBlobGetBytes+1 {
			return nil, fmt.Errorf("app: blob %s has too many pages", id)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var page model.BlobGetResult
		if err := client.Call(ctx, "blob.get", map[string]any{
			"id": id, "offset": offset, "max": model.MaxBlobGetBytes,
		}, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		if int64(len(out)) > model.MaxBlobBytes {
			return nil, fmt.Errorf("app: blob %s exceeds the %d MiB cap", id, model.MaxBlobBytes>>20)
		}
		if page.EOF {
			break
		}
		if page.Next <= offset {
			return nil, fmt.Errorf("app: blob.get for %s made no progress", id)
		}
		offset = page.Next
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("app: blob %s is empty", id)
	}
	if blobstore.ID(out) != id {
		return nil, fmt.Errorf("app: blob %s failed its content-address check", id)
	}
	return out, nil
}

func (b *BlobTransfer) uploadHeld(ctx context.Context, client core.PairedClient, id string) {
	if !core.ValidBlobID(id) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inFlight[id] {
		return
	}
	stored, err := b.svc.BlobStored(id)
	if err != nil {
		b.lastErr = err
		return
	}
	if !stored {
		return
	}
	b.inFlight[id] = true
	defer delete(b.inFlight, id)
	if err := b.sendBlob(ctx, client, id); err != nil {
		b.lastErr = err
	}
}

func (b *BlobTransfer) sendBlob(ctx context.Context, client core.PairedClient, id string) error {
	data, _, eof, err := b.svc.BlobRange(id, 0, model.MaxBlobBytes)
	if err != nil {
		return err
	}
	if !eof {
		return fmt.Errorf("app: blob %s exceeds the %d MiB upload cap", id, model.MaxBlobBytes>>20)
	}
	if len(data) == 0 {
		return nil
	}
	var restarted bool
	for {
		err := b.PutBlobChunks(ctx, client, id, data)
		if err == nil {
			return nil
		}
		if restarted || !restartableBlobPut(err) {
			return err
		}
		restarted = true
	}
}

func restartableBlobPut(err error) bool {
	var protocolErr *model.ProtocolError
	if !errors.As(err, &protocolErr) {
		return false
	}
	return protocolErr.Code == "storage_full" || protocolErr.Code == "bad_request"
}

func PutBlobChunks(ctx context.Context, client core.PairedClient, id string, data []byte) error {
	return putBlobChunks(ctx, client, id, data)
}

func (b *BlobTransfer) PutBlobChunks(ctx context.Context, client core.PairedClient, id string, data []byte) error {
	return putBlobChunks(ctx, client, id, data)
}

func putBlobChunks(ctx context.Context, client core.PairedClient, id string, data []byte) error {
	chunkBytes := model.MaxBlobPutChunkBytes
	chunkCount := (len(data) + chunkBytes - 1) / chunkBytes
	transferID, err := NewBlobTransferID()
	if err != nil {
		return err
	}
	for seq := 0; seq < chunkCount; {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := seq * chunkBytes
		end := start + chunkBytes
		if end > len(data) {
			end = len(data)
		}
		var ack model.BlobPutResult
		if err := client.Call(ctx, "blob.put", map[string]any{
			"id": id, "transfer_id": transferID, "seq": seq,
			"final": seq == chunkCount-1, "data": data[start:end],
		}, &ack); err != nil {
			return err
		}
		if ack.Received >= uint64(chunkCount) {
			return fmt.Errorf("app: blob.put for %s acknowledged chunk %d of %d", id, ack.Received, chunkCount)
		}
		next := seq + 1
		if int(ack.Received)+1 > next {
			next = int(ack.Received) + 1
		}
		seq = next
	}
	return nil
}

func NewBlobTransferID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("app: blob transfer id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func (b *BlobTransfer) noteError(err error) {
	if err == nil {
		return
	}
	b.mu.Lock()
	b.lastErr = err
	b.mu.Unlock()
}

func (b *BlobTransfer) LastError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastErr
}
