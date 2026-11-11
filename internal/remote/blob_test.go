package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/localsync"
)

// blobTestID returns the content address the tests use for data.
func blobTestID(t *testing.T, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TestBlobCheckReportsKnownAndMissing covers blob.check: the backend sees the
// requested ids in order and the response names exactly the ones it does not
// hold.
func TestBlobCheckReportsKnownAndMissing(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	known := blobstore.ID([]byte("known picture"))
	missing := blobstore.ID([]byte("never uploaded"))
	backend.mu.Lock()
	backend.blobs = map[string][]byte{known: []byte("known picture")}
	backend.mu.Unlock()

	resp := client.request(t, "blob.check", map[string]any{
		"ids": []string{known, missing},
	})
	if !resp.OK {
		t.Fatalf("blob.check failed: %+v", resp.Error)
	}
	var out BlobCheckResult
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(out.Missing) != 1 || out.Missing[0] != missing {
		t.Fatalf("missing = %v, want [%s]", out.Missing, missing)
	}
}

// TestBlobPutReassemblesChunks covers blob.put: two chunks are assembled per
// connection and transfer id, then handed to the backend as one blob.
func TestBlobPutReassemblesChunks(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	first := bytes.Repeat([]byte("a"), 512<<10)
	second := []byte("the rest of the picture")
	data := append(append([]byte(nil), first...), second...)
	id := blobTestID(t, data)

	resp := client.request(t, "blob.put", map[string]any{
		"id": id, "transfer_id": "t-1", "seq": 0, "final": false, "data": first,
	})
	if !resp.OK {
		t.Fatalf("first chunk failed: %+v", resp.Error)
	}
	var ack BlobPutResult
	if err := json.Unmarshal(resp.Result, &ack); err != nil {
		t.Fatalf("decode first ack: %v", err)
	}
	if ack.Received != 0 {
		t.Fatalf("first received = %d, want 0", ack.Received)
	}

	resp = client.request(t, "blob.put", map[string]any{
		"id": id, "transfer_id": "t-1", "seq": 1, "final": true, "data": second,
	})
	if !resp.OK {
		t.Fatalf("final chunk failed: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &ack); err != nil {
		t.Fatalf("decode final ack: %v", err)
	}
	if ack.Received != 1 {
		t.Fatalf("final received = %d, want 1", ack.Received)
	}

	backend.mu.Lock()
	stored := append([]byte(nil), backend.blobs[id]...)
	backend.mu.Unlock()
	if !bytes.Equal(stored, data) {
		t.Fatalf("stored %d bytes, want %d", len(stored), len(data))
	}
}

// TestBlobPutRejectsTooManyChunks covers the chunk-count bound: the byte cap
// alone lets a client accumulate unbounded one-byte map entries, so a
// transfer past its chunk cap is refused and dropped.
func TestBlobPutRejectsTooManyChunks(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	id := blobTestID(t, []byte("chunk cap"))

	for seq := 0; seq < maxBlobChunksPerTransfer; seq++ {
		resp := client.request(t, "blob.put", map[string]any{
			"id": id, "transfer_id": "t-cap", "seq": seq, "final": false,
			"data": []byte{byte(seq)},
		})
		if !resp.OK {
			t.Fatalf("chunk %d refused before the cap: %+v", seq, resp.Error)
		}
	}
	resp := client.request(t, "blob.put", map[string]any{
		"id": id, "transfer_id": "t-cap", "seq": maxBlobChunksPerTransfer, "final": false,
		"data": []byte("over"),
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("chunk past the cap = %+v, want bad_request", resp.Error)
	}
	backend.mu.Lock()
	_, stored := backend.blobs[id]
	backend.mu.Unlock()
	if stored {
		t.Fatal("an over-cap transfer reached the backend")
	}
}

// TestBlobPutAcceptsFullSizeTransfer is the other side of the chunk bound: a
// legitimate 32 MiB upload in 512 KiB chunks still assembles and stores.
func TestBlobPutAcceptsFullSizeTransfer(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := make([]byte, MaxBlobBytes)
	for i := range data {
		data[i] = byte(i % 251)
	}
	id := blobTestID(t, data)
	chunks := MaxBlobBytes / MaxBlobPutChunkBytes
	for seq := 0; seq < chunks; seq++ {
		start := seq * MaxBlobPutChunkBytes
		end := start + MaxBlobPutChunkBytes
		resp := client.request(t, "blob.put", map[string]any{
			"id": id, "transfer_id": "t-full-size", "seq": seq,
			"final": seq == chunks-1, "data": data[start:end],
		})
		if !resp.OK {
			t.Fatalf("chunk %d of a full-size transfer failed: %+v", seq, resp.Error)
		}
	}
	backend.mu.Lock()
	got := append([]byte(nil), backend.blobs[id]...)
	backend.mu.Unlock()
	if !bytes.Equal(got, data) {
		t.Fatalf("stored %d bytes, want the %d-byte upload", len(got), len(data))
	}
}

// TestBlobPutOutOfOrderAndDuplicateAreSafe covers hostile or retried chunk
// order: a later chunk may arrive first, an identical duplicate is a no-op,
// and a final chunk with a gap is refused until the gap is filled.
func TestBlobPutOutOfOrderAndDuplicateAreSafe(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	first := []byte("first half ")
	second := []byte("second half")
	data := append(append([]byte(nil), first...), second...)
	id := blobTestID(t, data)

	params := func(transfer string, seq int, final bool, chunk []byte) map[string]any {
		return map[string]any{
			"id": id, "transfer_id": transfer, "seq": seq, "final": final, "data": chunk,
		}
	}

	// The second chunk arrives before the first.
	if resp := client.request(t, "blob.put", params("t-order", 1, false, second)); !resp.OK {
		t.Fatalf("out-of-order chunk failed: %+v", resp.Error)
	}
	// Retrying the same chunk is idempotent.
	if resp := client.request(t, "blob.put", params("t-order", 1, false, second)); !resp.OK {
		t.Fatalf("duplicate chunk failed: %+v", resp.Error)
	}
	// The same sequence with different bytes is a contradiction.
	resp := client.request(t, "blob.put", params("t-order", 1, false, []byte("different bytes!")))
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("conflicting duplicate = %+v, want bad_request", resp.Error)
	}
	// A final chunk below an already received sequence cannot be the end; the
	// contradictory transfer is dropped and the client starts another one.
	resp = client.request(t, "blob.put", params("t-order", 0, true, first))
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("early final = %+v, want bad_request", resp.Error)
	}
	if resp := client.request(t, "blob.put", params("t-order-2", 0, false, first)); !resp.OK {
		t.Fatalf("restarted first chunk failed: %+v", resp.Error)
	}
	if resp := client.request(t, "blob.put", params("t-order-2", 1, true, second)); !resp.OK {
		t.Fatalf("restarted final failed: %+v", resp.Error)
	}

	backend.mu.Lock()
	stored := append([]byte(nil), backend.blobs[id]...)
	backend.mu.Unlock()
	if !bytes.Equal(stored, data) {
		t.Fatalf("stored = %q, want %q", stored, data)
	}
}

// TestBlobPutFinalWithGapIsRefused covers a final chunk that arrives before
// the chunks it ends: the transfer stays open so the client can fill the gap
// and repeat the final chunk.
func TestBlobPutFinalWithGapIsRefused(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := []byte("complete picture")
	id := blobTestID(t, data)

	resp := client.request(t, "blob.put", map[string]any{
		"id": id, "transfer_id": "t-gap", "seq": 1, "final": true, "data": []byte("picture"),
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("final with gap = %+v, want bad_request", resp.Error)
	}
	backend.mu.Lock()
	_, stored := backend.blobs[id]
	backend.mu.Unlock()
	if stored {
		t.Fatal("a blob with a missing chunk reached the backend")
	}

	if resp := client.request(t, "blob.put", map[string]any{
		"id": id, "transfer_id": "t-gap", "seq": 0, "final": false, "data": []byte("complete "),
	}); !resp.OK {
		t.Fatalf("fill gap: %+v", resp.Error)
	}
	resp = client.request(t, "blob.put", map[string]any{
		"id": id, "transfer_id": "t-gap", "seq": 1, "final": true, "data": []byte("picture"),
	})
	if !resp.OK {
		t.Fatalf("retried final = %+v", resp.Error)
	}
	backend.mu.Lock()
	got := append([]byte(nil), backend.blobs[id]...)
	backend.mu.Unlock()
	if !bytes.Equal(got, data) {
		t.Fatalf("assembled bytes = %q, want %q", got, data)
	}
}

// TestBlobGetClampsOnePage covers blob.get's stateless paging: the server
// clamps max to MaxBlobGetBytes before the backend read and returns the next
// offset the client must ask for.
func TestBlobGetClampsOnePage(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := bytes.Repeat([]byte("p"), MaxBlobGetBytes+17)
	id := blobstore.ID(data)
	backend.mu.Lock()
	backend.blobs = map[string][]byte{id: data}
	backend.mu.Unlock()

	resp := client.request(t, "blob.get", map[string]any{
		"id": id, "offset": 0, "max": MaxBlobGetBytes * 8,
	})
	if !resp.OK {
		t.Fatalf("blob.get failed: %+v", resp.Error)
	}
	var page BlobGetResult
	if err := json.Unmarshal(resp.Result, &page); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(page.Data) != MaxBlobGetBytes {
		t.Fatalf("page bytes = %d, want %d", len(page.Data), MaxBlobGetBytes)
	}
	if page.Next != int64(MaxBlobGetBytes) || page.EOF {
		t.Fatalf("next=%d eof=%v, want %d and false", page.Next, page.EOF, MaxBlobGetBytes)
	}

	resp = client.request(t, "blob.get", map[string]any{
		"id": id, "offset": page.Next, "max": MaxBlobGetBytes,
	})
	if !resp.OK {
		t.Fatalf("second page failed: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &page); err != nil {
		t.Fatalf("decode second page: %v", err)
	}
	if len(page.Data) != 17 || !page.EOF {
		t.Fatalf("tail = %d bytes eof=%v, want 17 and true", len(page.Data), page.EOF)
	}
}

// TestBlobMethodsRejectInvalidIDs covers the id guard on every blob method:
// anything that is not one SHA-256 in lowercase hex is bad_request.
func TestBlobMethodsRejectInvalidIDs(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	cases := []struct {
		method string
		params map[string]any
	}{
		{"blob.check", map[string]any{"ids": []string{"../../etc/passwd"}}},
		{"blob.put", map[string]any{
			"id": "../../etc/passwd", "transfer_id": "t", "seq": 0, "final": true, "data": []byte("x"),
		}},
		{"blob.get", map[string]any{"id": "ABCDEF", "offset": 0, "max": 10}},
	}
	for _, tc := range cases {
		resp := client.request(t, tc.method, tc.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("%s invalid id = %+v, want bad_request", tc.method, resp.Error)
		}
	}
}

// TestBlobStorageFullMapsToWireCode covers the typed backend error: a full
// store answers storage_full, not internal.
func TestBlobStorageFullMapsToWireCode(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := []byte("too big for the quota")
	id := blobTestID(t, data)
	backend.mu.Lock()
	backend.blobPutErr = ErrStorageFull
	backend.mu.Unlock()

	resp := client.request(t, "blob.put", map[string]any{
		"id": id, "transfer_id": "t-full", "seq": 0, "final": true, "data": data,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "storage_full" {
		t.Fatalf("full store = %+v, want storage_full", resp.Error)
	}
}

// TestPushBlobWantedReachesTheAuthor covers the event: the host tells the
// connection that announced the author's document device id which ids it
// needs, and no other connection hears it.
func TestPushBlobWantedReachesTheAuthor(t *testing.T) {
	srv, _, _, certPEM := newTestServer(t)
	author, err := NewDevice("author phone")
	if err != nil {
		t.Fatal(err)
	}
	srv.SetDevices([]Device{author})

	client := dialTestClient(t, srv.Addr().String(), certPEM, author)
	// Announce the document device id through sync.hello, the id the author
	// writes onto item rows. It differs from the pairing device id.
	hello, err := localsync.NewMessage(localsync.TypeHello, localsync.Hello{
		Schema: 1, WorkspaceID: "1111111111111111", DeviceID: "doc-author-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp := client.request(t, "sync", map[string]any{"messages": []localsync.Message{hello}})
	if !resp.OK {
		t.Fatalf("sync hello failed: %+v", resp.Error)
	}

	want := []string{blobstore.ID([]byte("missing picture"))}
	srv.PushBlobWanted("doc-author-1", want)

	var event struct {
		IDs []string `json:"ids"`
	}
	raw := client.readEvent(t, "blob.wanted", 2*time.Second)
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatalf("decode blob.wanted: %v", err)
	}
	if len(event.IDs) != 1 || event.IDs[0] != want[0] {
		t.Fatalf("blob.wanted ids = %v, want %v", event.IDs, want)
	}
}
