package blobstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func propBlobBytes(rng *rand.Rand, size int) []byte {
	data := make([]byte, size)
	rng.Read(data)
	return data
}

func propSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func propHexID(rng *rand.Rand) string {
	const digits = "0123456789abcdef"
	id := make([]byte, sha256.Size*2)
	for i := range id {
		id[i] = digits[rng.Intn(len(digits))]
	}
	return string(id)
}

func propMalformedID(rng *rand.Rand) string {
	const digits = "0123456789abcdef"
	switch rng.Intn(4) {
	case 0:
		n := rng.Intn(80)
		for n == sha256.Size*2 {
			n = rng.Intn(80)
		}
		id := make([]byte, n)
		for i := range id {
			id[i] = digits[rng.Intn(len(digits))]
		}
		return string(id)
	case 1:
		id := propHexID(rng)
		pos := rng.Intn(len(id))
		up := strings.ToUpper(id[pos : pos+1])
		if up == id[pos:pos+1] {
			up = "A"
		}
		return id[:pos] + up + id[pos+1:]
	case 2:
		id := propHexID(rng)
		pos := rng.Intn(len(id))
		return id[:pos] + "g" + id[pos+1:]
	default:
		id := propHexID(rng)
		pos := rng.Intn(len(id))
		return id[:pos] + id[pos+1:]
	}
}

func propMustOpen(t *testing.T, dir string, limit int64) *Store {
	t.Helper()
	store, err := Open(dir, limit)
	if err != nil {
		t.Fatalf("Open(%s, %d): %v", dir, limit, err)
	}
	return store
}

func TestStorePropertyPutGetSizeHasIDRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(9101))
	type blob struct {
		data []byte
		id   string
	}
	blobs := []blob{
		{data: []byte{}, id: ID([]byte{})},
		{data: nil, id: ID(nil)},
	}
	if blobs[0].id != blobs[1].id || blobs[0].id != propSHA(nil) {
		t.Fatalf("empty payload ids disagree: %q %q", blobs[0].id, blobs[1].id)
	}
	for i := 0; i < 199; i++ {
		var data []byte
		switch {
		case rng.Intn(4) == 0:
			data = blobs[rng.Intn(len(blobs))].data
		case i%17 == 0:
			data = propBlobBytes(rng, 1+rng.Intn(64*1024))
		case i%5 == 0:
			data = []byte{}
		default:
			data = propBlobBytes(rng, rng.Intn(4096))
		}
		blobs = append(blobs, blob{data: data, id: ID(data)})
	}
	distinct := map[string][]byte{}
	var total int64
	for _, b := range blobs {
		if _, exists := distinct[b.id]; !exists {
			distinct[b.id] = b.data
			total += int64(len(b.data))
		}
	}
	if total == 0 {
		t.Fatal("generated no non-empty distinct payload")
	}
	store := propMustOpen(t, t.TempDir(), total)
	for i, b := range blobs {
		if b.id != propSHA(b.data) {
			t.Fatalf("blob %d: ID = %s, want sha256 hex %s", i, b.id, propSHA(b.data))
		}
		id, err := store.Put(b.data)
		if err != nil {
			t.Fatalf("blob %d: Put(%d bytes): %v", i, len(b.data), err)
		}
		if id != b.id {
			t.Fatalf("blob %d: Put returned %s, want %s", i, id, b.id)
		}
		got, err := store.Get(id)
		if err != nil {
			t.Fatalf("blob %d: Get: %v", i, err)
		}
		if !bytes.Equal(got, b.data) {
			t.Fatalf("blob %d: Get returned %d bytes, want %d", i, len(got), len(b.data))
		}
		size, err := store.Size(id)
		if err != nil || size != int64(len(b.data)) {
			t.Fatalf("blob %d: Size = %d, %v, want %d", i, size, err, len(b.data))
		}
		has, err := store.Has(id)
		if err != nil || !has {
			t.Fatalf("blob %d: Has = %v, %v, want true", i, has, err)
		}
	}
	for id, data := range distinct {
		got, err := store.Get(id)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("distinct %s: Get = %d bytes, %v, want %d bytes", id, len(got), err, len(data))
		}
	}
	extra := []byte{0x00, 0xff, 0x7f}
	for {
		if _, exists := distinct[ID(extra)]; !exists {
			break
		}
		extra = append(extra, byte(len(extra)))
	}
	if _, err := store.Put(extra); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("Put beyond exact capacity = %v, want ErrStorageFull", err)
	}
}

func TestStorePropertyLimitAndDedupe(t *testing.T) {
	rng := rand.New(rand.NewSource(9102))
	base := t.TempDir()
	for i := 0; i < 80; i++ {
		limit := int64(1 + rng.Intn(4096))
		store := propMustOpen(t, filepath.Join(base, fmt.Sprintf("limit-%d", i)), limit)
		kept := map[string][]byte{}
		var keptUsed int64
		for keptUsed < limit {
			remaining := limit - keptUsed
			size := int(1 + rng.Intn(int(remaining)))
			if remaining > 512 && rng.Intn(2) == 0 {
				size = 1 + rng.Intn(512)
			}
			data := propBlobBytes(rng, size)
			id, err := store.Put(data)
			if err != nil {
				t.Fatalf("limit %d: Put %d bytes with %d used: %v", limit, size, keptUsed, err)
			}
			if id != ID(data) {
				t.Fatalf("limit %d: Put id = %s, want %s", limit, id, ID(data))
			}
			if _, exists := kept[id]; exists {
				continue
			}
			kept[id] = data
			keptUsed += int64(size)
			if keptUsed == limit && rng.Intn(3) == 0 {
				if dupID, err := store.Put(data); err != nil || dupID != id {
					t.Fatalf("limit %d: re-Put at full capacity = %s, %v, want %s", limit, dupID, err, id)
				}
			}
		}
		if keptUsed != limit {
			t.Fatalf("limit %d: filled to %d", limit, keptUsed)
		}
		for id, data := range kept {
			gotID, err := store.Put(data)
			if err != nil || gotID != id {
				t.Fatalf("limit %d: re-Put stored blob = %s, %v, want %s", limit, gotID, err, id)
			}
			got, err := store.Get(id)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("limit %d: Get stored blob %s = %d bytes, %v", limit, id, len(got), err)
			}
		}
		for attempt := 0; attempt < 8; attempt++ {
			size := 1 + rng.Intn(int(limit))
			data := propBlobBytes(rng, size)
			id := ID(data)
			if _, exists := kept[id]; exists {
				continue
			}
			if _, err := store.Put(data); !errors.Is(err, ErrStorageFull) {
				t.Fatalf("limit %d: Put %d new bytes at full capacity = %v, want ErrStorageFull", limit, size, err)
			}
			has, err := store.Has(id)
			if err != nil || has {
				t.Fatalf("limit %d: rejected blob Has = %v, %v, want false", limit, has, err)
			}
		}
		entries, err := os.ReadDir(store.dir)
		if err != nil {
			t.Fatalf("limit %d: ReadDir: %v", limit, err)
		}
		if len(entries) != len(kept) {
			t.Fatalf("limit %d: %d files on disk, want %d", limit, len(entries), len(kept))
		}
	}
}

func TestStorePropertyGetRange(t *testing.T) {
	rng := rand.New(rand.NewSource(9103))
	store := propMustOpen(t, t.TempDir(), 0)
	stored := map[string]bool{}
	for i := 0; i < 50; i++ {
		var size int
		switch {
		case i == 0:
			size = 0
		case i == 1:
			size = 1
		default:
			size = rng.Intn(4096)
		}
		payload := propBlobBytes(rng, size)
		id, err := store.Put(payload)
		if err != nil {
			t.Fatalf("Put %d bytes: %v", size, err)
		}
		stored[id] = true
		for _, pair := range [][2]int64{{-1, 0}, {0, -1}, {-7, -3}, {-1, 1}} {
			if data, next, eof, err := store.GetRange(id, pair[0], pair[1]); err == nil {
				t.Fatalf("size %d: GetRange(%d, %d) = %d bytes next=%d eof=%v, want error", size, pair[0], pair[1], len(data), next, eof)
			}
		}
		for j := 0; j < 16; j++ {
			offset := int64(rng.Intn(size+17)) - 8
			length := int64(rng.Intn(size+17)) - 8
			switch j {
			case 0:
				offset = int64(size)
				length = 0
			case 1:
				offset = int64(size) + int64(1+rng.Intn(64))
				length = int64(1 + rng.Intn(64))
			case 2:
				offset = 0
				length = 0
			case 3:
				offset = 0
				length = int64(size) + int64(1+rng.Intn(32))
			}
			data, next, eof, err := store.GetRange(id, offset, length)
			if offset < 0 || length < 0 {
				if err == nil {
					t.Fatalf("size %d: GetRange(%d, %d) succeeded, want error", size, offset, length)
				}
				continue
			}
			if err != nil {
				t.Fatalf("size %d: GetRange(%d, %d): %v", size, offset, length, err)
			}
			if offset >= int64(size) {
				if len(data) != 0 || !eof || next != int64(size) {
					t.Fatalf("size %d: GetRange(%d, %d) past end = %d bytes next=%d eof=%v", size, offset, length, len(data), next, eof)
				}
				continue
			}
			end := offset + length
			if end > int64(size) {
				end = int64(size)
			}
			if !bytes.Equal(data, payload[offset:end]) {
				t.Fatalf("size %d: GetRange(%d, %d) returned %d bytes, want payload[%d:%d]", size, offset, length, len(data), offset, end)
			}
			if next != offset+int64(len(data)) {
				t.Fatalf("size %d: GetRange(%d, %d) next=%d, want %d", size, offset, length, next, offset+int64(len(data)))
			}
			if eof != (next >= int64(size)) {
				t.Fatalf("size %d: GetRange(%d, %d) next=%d eof=%v, want eof=%v", size, offset, length, next, eof, next >= int64(size))
			}
		}
		missing := propHexID(rng)
		for stored[missing] {
			missing = propHexID(rng)
		}
		if _, _, _, err := store.GetRange(missing, 0, 1); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown id %s: GetRange = %v, want ErrNotFound", missing, err)
		}
		if _, _, _, err := store.GetRange(missing, 0, 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown id %s zero range: GetRange = %v, want ErrNotFound", missing, err)
		}
		malformed := propMalformedID(rng)
		if _, _, _, err := store.GetRange(malformed, 0, 1); err == nil {
			t.Fatalf("malformed id %q: GetRange succeeded, want error", malformed)
		}
	}
	for _, bad := range []string{
		"",
		"short",
		strings.Repeat("0", 63),
		strings.Repeat("0", 65),
		strings.Repeat("A", 64),
		strings.Repeat("g", 64),
		strings.Repeat("0", 64) + "/",
		"../../etc/passwd",
		strings.Repeat("0", 63) + "/",
	} {
		if _, _, _, err := store.GetRange(bad, 0, 1); err == nil {
			t.Fatalf("malformed id %q: GetRange succeeded, want error", bad)
		}
	}
}

func TestStorePropertyPartition(t *testing.T) {
	rng := rand.New(rand.NewSource(9104))
	store := propMustOpen(t, t.TempDir(), 0)
	for i := 0; i < 80; i++ {
		var size int
		switch i {
		case 0:
			size = 0
		case 1:
			size = 1
		default:
			size = rng.Intn(8192)
		}
		payload := propBlobBytes(rng, size)
		id, err := store.Put(payload)
		if err != nil {
			t.Fatalf("Put %d bytes: %v", size, err)
		}
		cuts := []int{0, size}
		internal := rng.Intn(6)
		for j := 0; j < internal; j++ {
			cuts = append(cuts, rng.Intn(size+1))
		}
		sort.Ints(cuts)
		var joined []byte
		for k := 0; k+1 < len(cuts); k++ {
			start, end := cuts[k], cuts[k+1]
			data, next, eof, err := store.GetRange(id, int64(start), int64(end-start))
			if err != nil {
				t.Fatalf("size %d: cut range [%d,%d): %v", size, start, end, err)
			}
			if !bytes.Equal(data, payload[start:end]) {
				t.Fatalf("size %d: cut range [%d,%d) returned %d bytes, want %d", size, start, end, len(data), end-start)
			}
			if next != int64(end) {
				t.Fatalf("size %d: cut range [%d,%d) next=%d, want %d", size, start, end, next, end)
			}
			if eof != (next >= int64(size)) {
				t.Fatalf("size %d: cut range [%d,%d) next=%d eof=%v", size, start, end, next, eof)
			}
			if k+2 == len(cuts) && !eof {
				t.Fatalf("size %d: final cut range [%d,%d) reported eof=false", size, start, end)
			}
			joined = append(joined, data...)
		}
		if !bytes.Equal(joined, payload) {
			t.Fatalf("size %d: concatenated ranges = %d bytes, want %d", size, len(joined), len(payload))
		}
		var paged []byte
		offset := int64(0)
		for {
			length := int64(1 + rng.Intn(size+2))
			data, next, eof, err := store.GetRange(id, offset, length)
			if err != nil {
				t.Fatalf("size %d: paged GetRange(%d, %d): %v", size, offset, length, err)
			}
			if len(data) == 0 && offset < int64(size) {
				t.Fatalf("size %d: paged GetRange(%d, %d) returned no progress", size, offset, length)
			}
			if next < offset || next > int64(size) {
				t.Fatalf("size %d: paged GetRange(%d, %d) next=%d out of bounds", size, offset, length, next)
			}
			if !bytes.Equal(data, payload[offset:next]) {
				t.Fatalf("size %d: paged GetRange(%d, %d) bytes mismatch", size, offset, length)
			}
			if eof != (next >= int64(size)) {
				t.Fatalf("size %d: paged GetRange(%d, %d) next=%d eof=%v", size, offset, length, next, eof)
			}
			paged = append(paged, data...)
			offset = next
			if eof {
				break
			}
			if len(paged) > size {
				t.Fatalf("size %d: paged read exceeded payload", size)
			}
		}
		if offset != int64(size) || !bytes.Equal(paged, payload) {
			t.Fatalf("size %d: paged reassembled %d bytes at offset %d", size, len(paged), offset)
		}
	}
}

func TestStorePropertyPrune(t *testing.T) {
	rng := rand.New(rand.NewSource(9105))
	base := t.TempDir()
	for i := 0; i < 40; i++ {
		store := propMustOpen(t, filepath.Join(base, fmt.Sprintf("prune-%d", i)), 0)
		n := 1 + rng.Intn(8)
		blobs := map[string][]byte{}
		var ids []string
		for j := 0; j < n; j++ {
			if len(ids) > 0 && rng.Intn(6) == 0 {
				if _, err := store.Put(blobs[ids[rng.Intn(len(ids))]]); err != nil {
					t.Fatalf("iteration %d: duplicate Put: %v", i, err)
				}
				continue
			}
			data := propBlobBytes(rng, rng.Intn(1024))
			id, err := store.Put(data)
			if err != nil {
				t.Fatalf("iteration %d: Put: %v", i, err)
			}
			if _, seen := blobs[id]; !seen {
				blobs[id] = data
				ids = append(ids, id)
			}
		}
		keep := map[string]bool{}
		var kept, removed []string
		for _, id := range ids {
			if rng.Intn(2) == 0 {
				keep[id] = true
				kept = append(kept, id)
			} else {
				removed = append(removed, id)
			}
		}
		var removedBytes int64
		for _, id := range removed {
			removedBytes += int64(len(blobs[id]))
		}
		result, err := store.Prune(keep, 0)
		if err != nil {
			t.Fatalf("iteration %d: Prune: %v", i, err)
		}
		if result.Scanned != len(ids) || result.Removed != len(removed) || result.FreedBytes != removedBytes {
			t.Fatalf("iteration %d: Prune = %+v, want scanned %d removed %d freed %d", i, result, len(ids), len(removed), removedBytes)
		}
		for _, id := range kept {
			got, err := store.Get(id)
			if err != nil || !bytes.Equal(got, blobs[id]) {
				t.Fatalf("iteration %d: kept blob %s: Get = %d bytes, %v", i, id, len(got), err)
			}
		}
		for _, id := range removed {
			has, err := store.Has(id)
			if err != nil || has {
				t.Fatalf("iteration %d: removed blob %s: Has = %v, %v", i, id, has, err)
			}
			if _, err := store.Get(id); !errors.Is(err, ErrNotFound) {
				t.Fatalf("iteration %d: removed blob %s: Get = %v, want ErrNotFound", i, id, err)
			}
		}
		again, err := store.Prune(keep, 0)
		if err != nil {
			t.Fatalf("iteration %d: second Prune: %v", i, err)
		}
		if again.Scanned != len(kept) || again.Removed != 0 || again.FreedBytes != 0 {
			t.Fatalf("iteration %d: second Prune = %+v, want scanned %d removed 0 freed 0", i, again, len(kept))
		}
		for _, id := range kept {
			got, err := store.Get(id)
			if err != nil || !bytes.Equal(got, blobs[id]) {
				t.Fatalf("iteration %d: kept blob %s after second prune: %v", i, id, err)
			}
		}
	}
}

func TestStorePropertyPruneMinAge(t *testing.T) {
	rng := rand.New(rand.NewSource(9106))
	base := t.TempDir()
	for i := 0; i < 30; i++ {
		store := propMustOpen(t, filepath.Join(base, fmt.Sprintf("age-%d", i)), 0)
		n := 2 + rng.Intn(7)
		blobs := map[string][]byte{}
		var ids []string
		for j := 0; j < n; j++ {
			data := propBlobBytes(rng, rng.Intn(256))
			id, err := store.Put(data)
			if err != nil {
				t.Fatalf("iteration %d: Put: %v", i, err)
			}
			if _, seen := blobs[id]; !seen {
				blobs[id] = data
				ids = append(ids, id)
			}
		}
		for len(ids) < 2 {
			data := []byte(fmt.Sprintf("prop-sentinel-%d-%d", i, len(ids)))
			id, err := store.Put(data)
			if err != nil {
				t.Fatalf("iteration %d: sentinel Put: %v", i, err)
			}
			if _, seen := blobs[id]; !seen {
				blobs[id] = data
				ids = append(ids, id)
			}
		}
		keep := map[string]bool{}
		var kept, nonKept []string
		for _, id := range ids {
			if rng.Intn(2) == 0 {
				keep[id] = true
				kept = append(kept, id)
			} else {
				nonKept = append(nonKept, id)
			}
		}
		fresh, err := store.Prune(keep, time.Hour)
		if err != nil {
			t.Fatalf("iteration %d: fresh Prune: %v", i, err)
		}
		if fresh.Scanned != len(ids) || fresh.Removed != 0 || fresh.FreedBytes != 0 {
			t.Fatalf("iteration %d: fresh Prune = %+v, want scanned %d removed 0 freed 0", i, fresh, len(ids))
		}
		for _, id := range ids {
			if has, err := store.Has(id); err != nil || !has {
				t.Fatalf("iteration %d: blob %s after fresh Prune: Has = %v, %v", i, id, has, err)
			}
		}
		old := map[string]bool{}
		for _, id := range nonKept {
			if rng.Intn(2) == 0 {
				old[id] = true
				backdated := time.Now().Add(-3 * time.Hour)
				if err := os.Chtimes(filepath.Join(store.dir, id), backdated, backdated); err != nil {
					t.Fatalf("iteration %d: Chtimes %s: %v", i, id, err)
				}
			}
		}
		var oldNonKept []string
		var oldBytes int64
		for _, id := range nonKept {
			if old[id] {
				oldNonKept = append(oldNonKept, id)
				oldBytes += int64(len(blobs[id]))
			}
		}
		aged, err := store.Prune(keep, time.Hour)
		if err != nil {
			t.Fatalf("iteration %d: aged Prune: %v", i, err)
		}
		if aged.Scanned != len(ids) || aged.Removed != len(oldNonKept) || aged.FreedBytes != oldBytes {
			t.Fatalf("iteration %d: aged Prune = %+v, want scanned %d removed %d freed %d", i, aged, len(ids), len(oldNonKept), oldBytes)
		}
		for _, id := range oldNonKept {
			if has, err := store.Has(id); err != nil || has {
				t.Fatalf("iteration %d: old non-kept %s: Has = %v, %v", i, id, has, err)
			}
		}
		var remaining []string
		for _, id := range ids {
			if !old[id] {
				remaining = append(remaining, id)
			}
		}
		for _, id := range remaining {
			got, err := store.Get(id)
			if err != nil || !bytes.Equal(got, blobs[id]) {
				t.Fatalf("iteration %d: remaining blob %s after aged Prune: %v", i, id, err)
			}
		}
		store.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
		var futureKept []string
		var futureBytes int64
		for _, id := range nonKept {
			if !old[id] {
				futureKept = append(futureKept, id)
				futureBytes += int64(len(blobs[id]))
			}
		}
		future, err := store.Prune(keep, time.Hour)
		if err != nil {
			t.Fatalf("iteration %d: future Prune: %v", i, err)
		}
		if future.Scanned != len(remaining) || future.Removed != len(futureKept) || future.FreedBytes != futureBytes {
			t.Fatalf("iteration %d: future Prune = %+v, want scanned %d removed %d freed %d", i, future, len(remaining), len(futureKept), futureBytes)
		}
		for _, id := range futureKept {
			if has, err := store.Has(id); err != nil || has {
				t.Fatalf("iteration %d: fresh non-kept %s after future Prune: Has = %v, %v", i, id, has, err)
			}
		}
		for _, id := range kept {
			got, err := store.Get(id)
			if err != nil || !bytes.Equal(got, blobs[id]) {
				t.Fatalf("iteration %d: kept blob %s after future Prune: %v", i, id, err)
			}
		}
		final, err := store.Prune(keep, time.Hour)
		if err != nil {
			t.Fatalf("iteration %d: final Prune: %v", i, err)
		}
		if final.Scanned != len(kept) || final.Removed != 0 || final.FreedBytes != 0 {
			t.Fatalf("iteration %d: final Prune = %+v, want scanned %d removed 0 freed 0", i, final, len(kept))
		}
	}
}
