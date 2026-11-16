package blobstore

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// stubTempFile delegates to a real temp file but fails Sync or Close on
// demand, which is how a full disk surfaces during those steps.
type stubTempFile struct {
	*os.File
	syncErr  error
	closeErr error
}

func (f *stubTempFile) Sync() error {
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.File.Sync()
}

func (f *stubTempFile) Close() error {
	err := f.File.Close()
	if f.closeErr != nil {
		return f.closeErr
	}
	return err
}

// TestStorePutMapsNoSpaceFromSyncAndClose covers a disk that fills while the
// bytes are being flushed: ENOSPC from Sync or Close must read as
// ErrStorageFull, not as a generic internal error.
func TestStorePutMapsNoSpaceFromSyncAndClose(t *testing.T) {
	noSpace := &os.PathError{Op: "fsync", Path: "host.log", Err: syscall.ENOSPC}
	ioErr := &os.PathError{Op: "close", Path: "host.log", Err: syscall.EIO}
	cases := []struct {
		name     string
		syncErr  error
		closeErr error
		wantFull bool
	}{
		{name: "sync-enospc", syncErr: noSpace, wantFull: true},
		{name: "close-enospc", closeErr: noSpace, wantFull: true},
		{name: "sync-eio", syncErr: ioErr, wantFull: false},
		{name: "close-eio", closeErr: ioErr, wantFull: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := Open(dir, 0)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			old := createTemp
			createTemp = func(dir, pattern string) (tempFile, error) {
				f, err := os.CreateTemp(dir, pattern)
				if err != nil {
					return nil, err
				}
				return &stubTempFile{File: f, syncErr: tc.syncErr, closeErr: tc.closeErr}, nil
			}
			t.Cleanup(func() { createTemp = old })

			_, err = store.Put([]byte("picture bytes"))
			if tc.wantFull {
				if !errors.Is(err, ErrStorageFull) {
					t.Fatalf("Put = %v, want ErrStorageFull", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Put succeeded despite a failing file")
			}
			if errors.Is(err, ErrStorageFull) {
				t.Fatalf("Put mapped a non-ENOSPC error to ErrStorageFull: %v", err)
			}
		})
	}
}

func TestStorePutGetDedupes(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	first, err := store.Put([]byte("picture bytes"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	second, err := store.Put([]byte("picture bytes"))
	if err != nil {
		t.Fatalf("second Put: %v", err)
	}
	if first != second {
		t.Fatalf("ids differ: %s vs %s", first, second)
	}
	got, err := store.Get(first)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != "picture bytes" {
		t.Fatalf("bytes = %q", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("files = %d, want one content-addressed file", len(entries))
	}
}

func TestStorePersistsAcrossOpen(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	id, err := store.Put([]byte("durable"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	reopened, err := Open(dir, 0)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := reopened.Get(id)
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if string(got) != "durable" {
		t.Fatalf("bytes = %q", got)
	}
}

func TestStoreRejectsPathsOutsideItsDirectory(t *testing.T) {
	store, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, id := range []string{
		"../../etc/passwd",
		"0123456789ABCDEF0123456789abcdef0123456789abcdef0123456789abcdef",
		"short",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde/",
	} {
		if _, err := store.Get(id); err == nil {
			t.Fatalf("Get(%q) accepted an invalid id", id)
		}
		if _, err := store.Has(id); err == nil {
			t.Fatalf("Has(%q) accepted an invalid id", id)
		}
	}
}

func TestStoreReportsStorageFullButKeepsWhatItHas(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 10)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	first, err := store.Put([]byte("123456"))
	if err != nil {
		t.Fatalf("first Put: %v", err)
	}
	if _, err := store.Put([]byte("abcdef")); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("second Put = %v, want ErrStorageFull", err)
	}
	got, err := store.Get(first)
	if err != nil || string(got) != "123456" {
		t.Fatalf("first blob after full = %q, %v", got, err)
	}
	// A blob already on disk does not consume the budget again.
	if _, err := store.Put([]byte("123456")); err != nil {
		t.Fatalf("dedupe at full: %v", err)
	}
	// Reopening accounts for the existing bytes instead of resetting.
	reopened, err := Open(dir, 10)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, err := reopened.Put([]byte("uvwxyz")); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("Put after reopen = %v, want ErrStorageFull", err)
	}
}

// TestStoreGetRangePagesOneBlob covers the read window blob.get uses: pages
// never read beyond the requested range, next advances by the bytes returned,
// and eof marks the last page.
func TestStoreGetRangePagesOneBlob(t *testing.T) {
	store, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	data := []byte("0123456789abcdefghij")
	id, err := store.Put(data)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	first, next, eof, err := store.GetRange(id, 0, 8)
	if err != nil {
		t.Fatalf("GetRange first: %v", err)
	}
	if string(first) != "01234567" || next != 8 || eof {
		t.Fatalf("first page = %q next=%d eof=%v", first, next, eof)
	}
	second, next, eof, err := store.GetRange(id, next, 64)
	if err != nil {
		t.Fatalf("GetRange second: %v", err)
	}
	if string(second) != "89abcdefghij" || next != int64(len(data)) || !eof {
		t.Fatalf("second page = %q next=%d eof=%v", second, next, eof)
	}
	// An offset past the end is an empty last page, not an error.
	tail, next, eof, err := store.GetRange(id, int64(len(data))+5, 4)
	if err != nil {
		t.Fatalf("GetRange past end: %v", err)
	}
	if len(tail) != 0 || next != int64(len(data)) || !eof {
		t.Fatalf("past end = %q next=%d eof=%v", tail, next, eof)
	}
	if _, _, _, err := store.GetRange("../../etc/passwd", 0, 1); err == nil {
		t.Fatal("GetRange accepted an invalid id")
	}
	missing := ID([]byte("never stored"))
	if _, _, _, err := store.GetRange(missing, 0, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRange missing = %v, want ErrNotFound", err)
	}
}

func TestStoreGetMissingBlob(t *testing.T) {
	store, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	id := ID([]byte("never stored"))
	if _, err := store.Get(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing = %v, want ErrNotFound", err)
	}
	has, err := store.Has(id)
	if err != nil || has {
		t.Fatalf("Has missing = %v, %v", has, err)
	}
}

func TestStorePruneRemovesOnlyUnreferencedBlobs(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	kept, err := store.Put([]byte("kept bytes"))
	if err != nil {
		t.Fatalf("Put kept: %v", err)
	}
	orphan, err := store.Put([]byte("orphan bytes"))
	if err != nil {
		t.Fatalf("Put orphan: %v", err)
	}
	result, err := store.Prune(map[string]bool{kept: true}, 0)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if result.Scanned != 2 || result.Removed != 1 {
		t.Fatalf("Prune result = %+v, want scanned 2 removed 1", result)
	}
	if has, err := store.Has(kept); err != nil || !has {
		t.Fatalf("kept blob after prune = %v, %v", has, err)
	}
	if has, err := store.Has(orphan); err != nil || has {
		t.Fatalf("orphan blob after prune = %v, %v, want gone", has, err)
	}
}

func TestStorePruneHonorsMinimumAge(t *testing.T) {
	store, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	id, err := store.Put([]byte("fresh"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if result, err := store.Prune(nil, time.Hour); err != nil || result.Removed != 0 {
		t.Fatalf("fresh Prune = %+v, %v, want nothing removed", result, err)
	}
	if has, err := store.Has(id); err != nil || !has {
		t.Fatalf("fresh blob after prune = %v, %v", has, err)
	}
	// Move the clock past the grace window without sleeping.
	store.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if result, err := store.Prune(nil, time.Hour); err != nil || result.Removed != 1 {
		t.Fatalf("aged Prune = %+v, %v, want one removed", result, err)
	}
}

func TestStorePruneToleratesAMissingFile(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	kept, err := store.Put([]byte("kept"))
	if err != nil {
		t.Fatalf("Put kept: %v", err)
	}
	gone, err := store.Put([]byte("gone"))
	if err != nil {
		t.Fatalf("Put gone: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, gone)); err != nil {
		t.Fatalf("remove %s: %v", gone, err)
	}
	// Neither a keep entry for a file that is gone nor an orphan whose file
	// vanished is an error.
	result, err := store.Prune(map[string]bool{kept: true, gone: true}, 0)
	if err != nil {
		t.Fatalf("Prune with a missing file: %v", err)
	}
	if result.Removed != 0 {
		t.Fatalf("Prune removed %d, want 0", result.Removed)
	}
}

func TestStorePruneReturnsTheBudget(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 10)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	orphan, err := store.Put([]byte("123456"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, err := store.Prune(nil, 0); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if has, _ := store.Has(orphan); has {
		t.Fatal("orphan survived the prune")
	}
	if _, err := store.Put([]byte("abcdef")); err != nil {
		t.Fatalf("Put after prune = %v, want the freed budget to apply", err)
	}
}

// TestStorePruneSerializesWithPutAndGet runs the sweep beside the normal
// paths. A reader may lose the race and see ErrNotFound (that is the point of
// deleting an unreferenced file), but it must never see partial bytes and no
// call may deadlock or corrupt the directory.
func TestStorePruneSerializesWithPutAndGet(t *testing.T) {
	store, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	data := []byte("racing bytes")
	id := ID(data)
	errs := make(chan error, 64)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, err := store.Put(data); err != nil {
					errs <- err
					return
				}
				got, err := store.Get(id)
				if errors.Is(err, ErrNotFound) {
					continue
				}
				if err != nil {
					errs <- err
					return
				}
				if string(got) != string(data) {
					errs <- errors.New("Get returned partial bytes")
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			if _, err := store.Prune(nil, 0); err != nil {
				errs <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent store use: %v", err)
	}
}
