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
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

// remoteBlobTransfer does one connection's attachment work for one host
// (spec 8.2/8.4). A worker owns one instance per established connection: the
// event pump uploads bytes the host asks for while the session runs, and the
// post-session pass fetches what the host's chats reference and pushes what a
// queued local row needs.
//
// All blob RPCs for this host run under mu, so the pump and the pass never
// interleave chunks of two transfers. The mutex is per instance and therefore
// per host: a slow attachment here cannot stall another host's worker. Blob
// failures are recorded in lastErr and never returned to the session loop;
// attachments must never fail a sync or trigger a reconnect. The next wanted
// event or the next session's pass retries whatever failed.
type BlobTransfer struct {
	svc    *localstore.Service
	hostID string

	mu       sync.Mutex
	inFlight map[string]bool
	// uploaded names ids this connection already delivered for a wanted
	// event. The host's store is content-addressed and durable, so a
	// duplicate event needs no second transfer; a host that genuinely lost
	// the bytes is repaired by the next session's proactive blob.check,
	// which does not consult this set.
	uploaded map[string]bool
	// scannedVV records the version vector at which each chat document was
	// last cleanly scanned for blob references so unchanged chats are skipped
	// in O(1) without loading or re-scanning them on every sync cycle.
	scannedVV map[string]doc.VV
	lastErr   error
}

func NewBlobTransfer(svc *localstore.Service, hostID string) *BlobTransfer {
	return &BlobTransfer{
		svc:       svc,
		hostID:    hostID,
		inFlight:  make(map[string]bool),
		uploaded:  make(map[string]bool),
		scannedVV: make(map[string]doc.VV),
	}
}

// runEventPump consumes this connection's pushed events until the client
// closes or ctx ends. Only blob.wanted is handled; every other event belongs
// to another consumer and is ignored. A malformed or failed upload is recorded
// and the pump keeps reading: one bad attachment must not silence the stream.
func (b *BlobTransfer) RunEventPump(ctx context.Context, client *remote.Client) {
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

// uploadWanted uploads one id named by blob.wanted when this machine holds
// it. Ids that are invalid, not held, already in flight or already delivered
// on this connection are skipped.
func (b *BlobTransfer) uploadWanted(ctx context.Context, client *remote.Client, id string) {
	if !remote.ValidBlobID(id) {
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

// runPass is the sequential work after one successful session: fetch every
// attachment the host's chats reference and this client lacks, then ask the
// host which attachments queued local rows still need and upload those. The
// document scope comes from clientSyncStore.Docs(), so another host's chats
// and local chats are never scanned. Errors stay internal and each id is
// retried by a later pass.
func (b *BlobTransfer) RunPass(ctx context.Context, client *remote.Client) {
	if client == nil || b.svc == nil {
		return
	}
	store := localstore.NewClientSyncStore(b.svc, b.hostID, nil, nil)
	docs, err := store.Docs()
	if err != nil {
		b.noteError(err)
		return
	}
	b.runPassDocs(ctx, client, docs)
}

// RunPassForDocs runs the blob pass scoped only to the named documents (e.g.
// after a dirty-document fast-path push), avoiding a full scan of every chat.
func (b *BlobTransfer) RunPassForDocs(ctx context.Context, client *remote.Client, docs []string) {
	if client == nil || b.svc == nil || len(docs) == 0 {
		return
	}
	b.runPassDocs(ctx, client, docs)
}

func (b *BlobTransfer) runPassDocs(ctx context.Context, client *remote.Client, docs []string) {
	b.mu.Lock()
	b.lastErr = nil
	b.mu.Unlock()

	refs, scanned := b.scanChatBlobRefs(docs)

	// Fetch first: the host is the durable side, and the bytes it holds are
	// what the person is waiting to see.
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

	// Then push bytes a queued row authored here still needs. The check is
	// the deterministic fallback for a missed blob.wanted event while the
	// host was offline.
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
	for start := 0; start < len(ids); start += remote.MaxBlobCheckIDs {
		if ctx.Err() != nil || sessionDead(client) {
			return
		}
		end := start + remote.MaxBlobCheckIDs
		if end > len(ids) {
			end = len(ids)
		}
		var check remote.BlobCheckResult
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

// scanChatBlobRefs reads attachment references directly from localstore without
// marshaling or unmarshaling JSON snapshots, skipping chats whose version
// vector has not changed since the last clean pass.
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

// remoteBlobRef is one attachment reference plus the row facts the pass uses
// to decide whether this device still owes the host its bytes.
type remoteBlobRef struct {
	id     string
	kind   string
	author string
	state  string
}

// chatSnapshotBlobRefs is the pure scanner over one chat snapshot. Items are
// visited in id order so a pass is deterministic.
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

// queuedBlobState reports an exec state whose row still needs its bytes. An
// empty state means the local write has not been picked up by the host yet;
// queued and waiting_blob mean the host has not finished with it. Terminal
// states need nothing.
func queuedBlobState(state string) bool {
	return state == "" || state == "queued" || state == "waiting_blob"
}

// fetchMissing downloads and stores one referenced blob if this machine lacks
// it. The bytes are dropped unless their SHA-256 equals the id.
func (b *BlobTransfer) fetchMissing(ctx context.Context, client *remote.Client, id string) {
	if !remote.ValidBlobID(id) {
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

// getBlob pages one attachment from offset zero until eof. The copy is capped
// by the same 32 MiB attachment limit the host enforces, and only bytes whose
// content address matches the id are returned.
func (b *BlobTransfer) getBlob(ctx context.Context, client *remote.Client, id string) ([]byte, error) {
	out := make([]byte, 0, remote.MaxBlobGetBytes)
	var offset int64
	for pages := 0; ; pages++ {
		if pages > remote.MaxBlobBytes/remote.MaxBlobGetBytes+1 {
			return nil, fmt.Errorf("app: blob %s has too many pages", id)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var page remote.BlobGetResult
		if err := client.Call(ctx, "blob.get", map[string]any{
			"id": id, "offset": offset, "max": remote.MaxBlobGetBytes,
		}, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		if int64(len(out)) > remote.MaxBlobBytes {
			return nil, fmt.Errorf("app: blob %s exceeds the %d MiB cap", id, remote.MaxBlobBytes>>20)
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

// uploadHeld uploads one id the proactive blob.check reported missing, but
// only when this machine still holds it.
func (b *BlobTransfer) uploadHeld(ctx context.Context, client *remote.Client, id string) {
	if !remote.ValidBlobID(id) {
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

// sendBlob reads the local bytes and uploads them in 512 KiB chunks with a
// fresh transfer id. A storage_full or bad_request refusal restarts the
// transfer from seq 0 once; a second refusal is left for a later pass.
// Empty blobs and blobs over the attachment cap are not uploaded.
func (b *BlobTransfer) sendBlob(ctx context.Context, client *remote.Client, id string) error {
	data, _, eof, err := b.svc.BlobRange(id, 0, remote.MaxBlobBytes)
	if err != nil {
		return err
	}
	if !eof {
		return fmt.Errorf("app: blob %s exceeds the %d MiB upload cap", id, remote.MaxBlobBytes>>20)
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

// restartableBlobPut reports the refusals a fresh transfer id can clear: a
// full store may have freed space, and bad_request includes a half-assembled
// transfer the host has since discarded.
func restartableBlobPut(err error) bool {
	var protocolErr *remote.ProtocolError
	if !errors.As(err, &protocolErr) {
		return false
	}
	return protocolErr.Code == "storage_full" || protocolErr.Code == "bad_request"
}

// PutBlobChunks is the standalone chunked upload shared by document sync and
// the live chat outbox.
func PutBlobChunks(ctx context.Context, client *remote.Client, id string, data []byte) error {
	return putBlobChunks(ctx, client, id, data)
}

// PutBlobChunks sends one transfer through this connection's serialized blob
// worker. received is the last sequence the host
// assembled, so the loop can skip ahead if the host already holds bytes from
// an earlier attempt; a reply outside the transfer is malformed and stops it.
func (b *BlobTransfer) PutBlobChunks(ctx context.Context, client *remote.Client, id string, data []byte) error {
	return putBlobChunks(ctx, client, id, data)
}

func putBlobChunks(ctx context.Context, client *remote.Client, id string, data []byte) error {
	chunkBytes := remote.MaxBlobPutChunkBytes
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
		var ack remote.BlobPutResult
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

// newRemoteBlobTransferID mints one upload's transfer id. A restarted upload
// always takes a fresh id so it never inherits chunks the host kept under the
// old one.
func NewBlobTransferID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("app: blob transfer id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// noteError records a blob failure without locking; callers that already hold
// mu assign lastErr directly.
func (b *BlobTransfer) noteError(err error) {
	if err == nil {
		return
	}
	b.mu.Lock()
	b.lastErr = err
	b.mu.Unlock()
}

// lastError is the most recent attachment failure on this connection. Nothing
// user-visible reads it: routine attachment trouble stays out of notices and
// RemoteHostState.LastError.
func (b *BlobTransfer) LastError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastErr
}
