package app

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/remote"
)

// blobFixturePut stores one blob through the App handler and returns its id.
func blobFixturePut(t *testing.T, a *App, data []byte) string {
	t.Helper()
	id := blobstore.ID(data)
	if err := a.BlobPut(id, data); err != nil {
		t.Fatalf("BlobPut(%s): %v", id, err)
	}
	return id
}

// TestBlobCheckReportsKnownAndMissing covers blob.check on the host: ids the
// store holds are absent from missing, unknown ones are named in request
// order.
func TestBlobCheckReportsKnownAndMissing(t *testing.T) {
	a, svc, _, _ := newChatDocsHarness(t)

	data := []byte("picture bytes")
	known := blobFixturePut(t, a, data)
	missingA := blobstore.ID([]byte("missing a"))
	missingB := blobstore.ID([]byte("missing b"))

	missing, err := a.BlobCheck([]string{known, missingA, missingB})
	if err != nil {
		t.Fatalf("BlobCheck: %v", err)
	}
	if len(missing) != 2 || missing[0] != missingA || missing[1] != missingB {
		t.Fatalf("missing = %v, want [%s %s]", missing, missingA, missingB)
	}
	stored, err := svc.Blob(known)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("stored bytes = %q, %v", stored, err)
	}
}

// TestBlobPutStoresVerifiedBytes covers blob.put's write path: the SHA-256 id
// is checked against the bytes and the atomically stored blob is readable
// through the service.
func TestBlobPutStoresVerifiedBytes(t *testing.T) {
	a, svc, _, _ := newChatDocsHarness(t)
	data := []byte("\x89PNG\r\n\x1a\nfixture picture")
	id := blobFixturePut(t, a, data)

	got, err := svc.Blob(id)
	if err != nil {
		t.Fatalf("Blob(%s): %v", id, err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("stored = %q, want %q", got, data)
	}
}

// TestBlobPutRejectsTamperedBytes covers the content-address check: bytes
// that do not hash to the claimed id are refused and never stored.
func TestBlobPutRejectsTamperedBytes(t *testing.T) {
	a, svc, _, _ := newChatDocsHarness(t)
	id := blobstore.ID([]byte("the real picture"))

	if err := a.BlobPut(id, []byte("tampered bytes")); !errors.Is(err, remote.ErrBlobInvalid) {
		t.Fatalf("BlobPut tampered = %v, want ErrBlobInvalid", err)
	}
	if ok, err := svc.blobStored(id); err != nil || ok {
		t.Fatalf("tampered blob stored: ok=%v err=%v", ok, err)
	}
}

// TestBlobGetPagesLargeBlob covers stateless offset paging: a blob larger
// than one page is fetched in max-sized windows and reassembled exactly.
func TestBlobGetPagesLargeBlob(t *testing.T) {
	a, _, _, _ := newChatDocsHarness(t)
	data := make([]byte, remote.MaxBlobGetBytes+12345)
	for i := range data {
		data[i] = byte(i % 251)
	}
	id := blobFixturePut(t, a, data)

	var got []byte
	offset := int64(0)
	for pages := 0; ; pages++ {
		if pages > 8 {
			t.Fatal("paging did not reach EOF")
		}
		page, err := a.BlobGet(id, offset, remote.MaxBlobGetBytes)
		if err != nil {
			t.Fatalf("BlobGet(offset=%d): %v", offset, err)
		}
		if len(page.Data) == 0 {
			t.Fatal("a non-final page returned no bytes")
		}
		got = append(got, page.Data...)
		if page.Next != offset+int64(len(page.Data)) {
			t.Fatalf("next = %d, want %d", page.Next, offset+int64(len(page.Data)))
		}
		if page.EOF {
			break
		}
		offset = page.Next
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("reassembled %d bytes, want %d", len(got), len(data))
	}
}

// TestBlobGetUnknownBlob covers the missing case: a well-formed id that names
// no stored blob maps to unknown_blob.
func TestBlobGetUnknownBlob(t *testing.T) {
	a, _, _, _ := newChatDocsHarness(t)
	id := blobstore.ID([]byte("never uploaded"))
	if _, err := a.BlobGet(id, 0, 1024); !errors.Is(err, remote.ErrUnknownBlob) {
		t.Fatalf("BlobGet missing = %v, want ErrUnknownBlob", err)
	}
}

// TestBlobPutMapsStorageFull covers the quota: blobstore.ErrStorageFull
// becomes the typed wire error instead of an internal failure.
func TestBlobPutMapsStorageFull(t *testing.T) {
	a, svc, _, _ := newChatDocsHarness(t)
	tiny, err := blobstore.Open(filepath.Join(t.TempDir(), "blobs"), 8)
	if err != nil {
		t.Fatalf("open tiny store: %v", err)
	}
	svc.mu.Lock()
	svc.blobs = tiny
	svc.mu.Unlock()

	data := []byte("more than eight bytes")
	if err := a.BlobPut(blobstore.ID(data), data); !errors.Is(err, remote.ErrStorageFull) {
		t.Fatalf("BlobPut at quota = %v, want ErrStorageFull", err)
	}
}

// TestBlobMethodsRejectInvalidIDs covers the id guard: nothing but one
// lowercase hex SHA-256 reaches the store.
func TestBlobMethodsRejectInvalidIDs(t *testing.T) {
	a, _, _, _ := newChatDocsHarness(t)
	invalid := []string{"", "../escape", "ABCDEF", "zzzz", blobstore.ID([]byte("x")) + "/"}
	for _, id := range invalid {
		if _, err := a.BlobCheck([]string{id}); !errors.Is(err, remote.ErrBlobInvalid) {
			t.Fatalf("BlobCheck(%q) = %v, want ErrBlobInvalid", id, err)
		}
		if err := a.BlobPut(id, []byte("bytes")); !errors.Is(err, remote.ErrBlobInvalid) {
			t.Fatalf("BlobPut(%q) = %v, want ErrBlobInvalid", id, err)
		}
		if _, err := a.BlobGet(id, 0, 1); !errors.Is(err, remote.ErrBlobInvalid) {
			t.Fatalf("BlobGet(%q) = %v, want ErrBlobInvalid", id, err)
		}
	}
}

// startAppBlobServer runs a real listener whose backend is the App itself, so
// the wire tests exercise the actual handler, assembly and store.
func startAppBlobServer(t *testing.T, a *App) (addr, fingerprint string, device remote.Device) {
	t.Helper()
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	device, err = remote.NewDevice("iPhone")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv := remote.New(remote.Config{
		Addr:    "127.0.0.1:0",
		Port:    remote.DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []remote.Device{device},
	}, a, a.submit)
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	fingerprint, err = remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	return srv.Addr().String(), fingerprint, device
}

// dialAppBlobClient connects a Go client to the App-backed listener.
func dialAppBlobClient(t *testing.T, addr, fingerprint string, device remote.Device) *remote.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := remote.Dial(ctx, remote.ClientConfig{
		Addrs:           []string{addr},
		CertFingerprint: fingerprint,
		DeviceID:        device.ID,
		DeviceName:      device.Name,
		PSK:             device.PSK,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// TestBlobPutOverTheWireStoresChunks covers the whole path: two encrypted
// blob.put frames reassemble on the connection, the App verifies and stores
// the bytes, and blob.check then reports the id as present.
func TestBlobPutOverTheWireStoresChunks(t *testing.T) {
	a, svc, _, _ := newChatDocsHarness(t)
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	addr, fingerprint, device := startAppBlobServer(t, a)
	client := dialAppBlobClient(t, addr, fingerprint, device)

	first := bytes.Repeat([]byte("z"), 300<<10)
	second := []byte("tail bytes")
	data := append(append([]byte(nil), first...), second...)
	id := blobstore.ID(data)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i, chunk := range [][]byte{first, second} {
		var ack remote.BlobPutResult
		if err := client.Call(ctx, "blob.put", map[string]any{
			"id": id, "transfer_id": "wire-1", "seq": i, "final": i == 1, "data": chunk,
		}, &ack); err != nil {
			t.Fatalf("blob.put chunk %d: %v", i, err)
		}
		if ack.Received != uint64(i) {
			t.Fatalf("received = %d, want %d", ack.Received, i)
		}
	}

	stored, err := svc.Blob(id)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("stored over the wire = %d bytes, %v", len(stored), err)
	}
	var check remote.BlobCheckResult
	if err := client.Call(ctx, "blob.check", map[string]any{"ids": []string{id}}, &check); err != nil {
		t.Fatalf("blob.check: %v", err)
	}
	if len(check.Missing) != 0 {
		t.Fatalf("missing after put = %v", check.Missing)
	}
}

// TestBlobGetOverTheWirePages covers the download path: two blob.get calls
// return the blob's bytes with the offset paging the client uses.
func TestBlobGetOverTheWirePages(t *testing.T) {
	a, _, _, _ := newChatDocsHarness(t)
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	addr, fingerprint, device := startAppBlobServer(t, a)
	client := dialAppBlobClient(t, addr, fingerprint, device)

	data := bytes.Repeat([]byte("q"), remote.MaxBlobGetBytes+3)
	id := blobFixturePut(t, a, data)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got []byte
	var offset int64
	for i := 0; i < 4; i++ {
		var page remote.BlobGetResult
		if err := client.Call(ctx, "blob.get", map[string]any{
			"id": id, "offset": offset, "max": remote.MaxBlobGetBytes,
		}, &page); err != nil {
			t.Fatalf("blob.get page %d: %v", i, err)
		}
		got = append(got, page.Data...)
		if page.EOF {
			break
		}
		offset = page.Next
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("wire download = %d bytes, want %d", len(got), len(data))
	}
}
