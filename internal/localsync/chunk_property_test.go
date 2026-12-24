package localsync_test

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"

	"jijm/internal/localsync"
)

func propPayloadBytes(rng *rand.Rand, size int) []byte {
	data := make([]byte, size)
	rng.Read(data)
	return data
}

func propTransferID(rng *rand.Rand) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789-_"
	id := make([]byte, 1+rng.Intn(24))
	for i := range id {
		id[i] = alphabet[rng.Intn(len(alphabet))]
	}
	return string(id)
}

func propDistinctTransferID(rng *rand.Rand, taken ...string) string {
	for {
		id := propTransferID(rng)
		clash := false
		for _, other := range taken {
			if id == other {
				clash = true
				break
			}
		}
		if !clash {
			return id
		}
	}
}

func TestSplitChunksPropertyRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(7301))
	maxPayload := 2*localsync.MaxChunkSize + localsync.MaxChunkSize/2
	for i := 0; i < 250; i++ {
		var size int
		switch rng.Intn(8) {
		case 0:
			size = 0
		case 1:
			size = rng.Intn(128)
		case 2:
			size = rng.Intn(localsync.MaxChunkSize)
		case 3:
			size = localsync.MaxChunkSize + rng.Intn(33) - 16
		case 4:
			size = 2*localsync.MaxChunkSize + rng.Intn(33) - 16
		case 5:
			size = localsync.MaxChunkSize
		case 6:
			size = 2 * localsync.MaxChunkSize
		default:
			size = rng.Intn(maxPayload + 1)
		}
		payload := propPayloadBytes(rng, size)
		id := propTransferID(rng)
		chunks := localsync.SplitChunks(id, payload)
		wantChunks := 1
		if size > 0 {
			wantChunks = (size + localsync.MaxChunkSize - 1) / localsync.MaxChunkSize
		}
		if len(chunks) != wantChunks {
			t.Fatalf("iteration %d: split %d bytes into %d chunks, want %d", i, size, len(chunks), wantChunks)
		}
		r := &localsync.Reassembler{}
		for pass := 0; pass < 2; pass++ {
			total := 0
			var got []byte
			for j, chunk := range chunks {
				if chunk.TransferID != id {
					t.Fatalf("iteration %d pass %d chunk %d: transfer id = %q, want %q", i, pass, j, chunk.TransferID, id)
				}
				if chunk.Seq != uint64(j) {
					t.Fatalf("iteration %d pass %d chunk %d: seq = %d, want %d", i, pass, j, chunk.Seq, j)
				}
				if chunk.Final != (j == len(chunks)-1) {
					t.Fatalf("iteration %d pass %d chunk %d: final = %v", i, pass, j, chunk.Final)
				}
				if len(chunk.Data) > localsync.MaxChunkSize {
					t.Fatalf("iteration %d pass %d chunk %d: %d bytes over the %d limit", i, pass, j, len(chunk.Data), localsync.MaxChunkSize)
				}
				total += len(chunk.Data)
				data, done, err := r.Add(chunk)
				if err != nil {
					t.Fatalf("iteration %d pass %d add seq %d: %v", i, pass, chunk.Seq, err)
				}
				if done != (j == len(chunks)-1) {
					t.Fatalf("iteration %d pass %d add seq %d: done=%v, want %v", i, pass, chunk.Seq, done, j == len(chunks)-1)
				}
				if done {
					got = data
				}
			}
			if total != size {
				t.Fatalf("iteration %d pass %d: chunks carry %d bytes, want %d", i, pass, total, size)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("iteration %d pass %d: reassembled %d bytes, want %d", i, pass, len(got), len(payload))
			}
		}
	}
}

func TestReassemblerPropertyRejectsRandomPermutations(t *testing.T) {
	rng := rand.New(rand.NewSource(7302))
	for i := 0; i < 200; i++ {
		var size int
		switch i % 3 {
		case 0:
			size = localsync.MaxChunkSize + 1 + rng.Intn(512)
		case 1:
			size = 2*localsync.MaxChunkSize + 1 + rng.Intn(512)
		default:
			size = localsync.MaxChunkSize + 1 + rng.Intn(2*localsync.MaxChunkSize)
		}
		payload := propPayloadBytes(rng, size)
		id := propTransferID(rng)
		chunks := localsync.SplitChunks(id, payload)
		n := len(chunks)
		if n < 2 {
			t.Fatalf("iteration %d: %d-byte payload split into %d chunks", i, size, n)
		}
		perm := rng.Perm(n)
		identity := true
		for j, idx := range perm {
			if idx != j {
				identity = false
				break
			}
		}
		if identity {
			perm[0], perm[1] = perm[1], perm[0]
		}
		mismatch := 0
		for perm[mismatch] == mismatch {
			mismatch++
		}
		r := &localsync.Reassembler{}
		for step := 0; step < mismatch; step++ {
			_, done, err := r.Add(chunks[perm[step]])
			if err != nil || done {
				t.Fatalf("iteration %d: perm %v step %d: done=%v err=%v", i, perm, step, done, err)
			}
		}
		if _, done, err := r.Add(chunks[perm[mismatch]]); !errors.Is(err, localsync.ErrChunkOrder) || done {
			t.Fatalf("iteration %d: perm %v step %d seq %d: done=%v err=%v, want ErrChunkOrder", i, perm, mismatch, chunks[perm[mismatch]].Seq, done, err)
		}
		var got []byte
		for j, chunk := range chunks {
			data, done, err := r.Add(chunk)
			if err != nil {
				t.Fatalf("iteration %d: same-id restart seq %d: %v", i, chunk.Seq, err)
			}
			if done != (j == n-1) {
				t.Fatalf("iteration %d: same-id restart seq %d: done=%v", i, chunk.Seq, done)
			}
			if done {
				got = data
			}
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("iteration %d: same-id restart reassembled %d bytes, want %d", i, len(got), len(payload))
		}
		otherID := propDistinctTransferID(rng, id)
		otherPayload := propPayloadBytes(rng, localsync.MaxChunkSize+1+rng.Intn(64))
		otherChunks := localsync.SplitChunks(otherID, otherPayload)
		if len(otherChunks) != 2 {
			t.Fatalf("iteration %d: other payload split into %d chunks, want 2", i, len(otherChunks))
		}
		var otherGot []byte
		for j, chunk := range otherChunks {
			data, done, err := r.Add(chunk)
			if err != nil {
				t.Fatalf("iteration %d: other-id add seq %d: %v", i, chunk.Seq, err)
			}
			if done != (j == len(otherChunks)-1) {
				t.Fatalf("iteration %d: other-id add seq %d: done=%v", i, chunk.Seq, done)
			}
			if done {
				otherGot = data
			}
		}
		if !bytes.Equal(otherGot, otherPayload) {
			t.Fatalf("iteration %d: other-id reassembled %d bytes, want %d", i, len(otherGot), len(otherPayload))
		}
	}
}

func TestReassemblerPropertyDuplicateKeepsOtherTransfer(t *testing.T) {
	rng := rand.New(rand.NewSource(7303))
	for i := 0; i < 150; i++ {
		sizeA := localsync.MaxChunkSize + 1 + rng.Intn(512)
		if rng.Intn(2) == 0 {
			sizeA = 2*localsync.MaxChunkSize + 1 + rng.Intn(256)
		}
		sizeB := localsync.MaxChunkSize + 1 + rng.Intn(512)
		if rng.Intn(2) == 0 {
			sizeB = 2*localsync.MaxChunkSize + 1 + rng.Intn(256)
		}
		payloadA := propPayloadBytes(rng, sizeA)
		payloadB := propPayloadBytes(rng, sizeB)
		idA := propTransferID(rng)
		idB := propDistinctTransferID(rng, idA)
		chunksA := localsync.SplitChunks(idA, payloadA)
		chunksB := localsync.SplitChunks(idB, payloadB)
		if len(chunksA) < 2 || len(chunksB) < 2 {
			t.Fatalf("iteration %d: expected multi-chunk transfers, got %d and %d chunks", i, len(chunksA), len(chunksB))
		}
		if rng.Intn(2) == 0 {
			idA, idB = idB, idA
			payloadA, payloadB = payloadB, payloadA
			chunksA, chunksB = chunksB, chunksA
		}
		aPrefix := 1 + rng.Intn(len(chunksA)-1)
		bPrefix := 1 + rng.Intn(len(chunksB)-1)
		r := &localsync.Reassembler{}
		ai, bi := 0, 0
		for ai < aPrefix || bi < bPrefix {
			takeA := false
			switch {
			case ai >= aPrefix:
				takeA = false
			case bi >= bPrefix:
				takeA = true
			default:
				takeA = rng.Intn(2) == 0
			}
			var chunk localsync.Chunk
			if takeA {
				chunk = chunksA[ai]
				ai++
			} else {
				chunk = chunksB[bi]
				bi++
			}
			_, done, err := r.Add(chunk)
			if err != nil || done {
				t.Fatalf("iteration %d: interleaved add %s seq %d: done=%v err=%v", i, chunk.TransferID, chunk.Seq, done, err)
			}
		}
		dup := chunksA[aPrefix-1]
		if _, done, err := r.Add(dup); !errors.Is(err, localsync.ErrChunkOrder) || done {
			t.Fatalf("iteration %d: duplicate %s seq %d: done=%v err=%v, want ErrChunkOrder", i, dup.TransferID, dup.Seq, done, err)
		}
		var gotB []byte
		for j := bi; j < len(chunksB); j++ {
			data, done, err := r.Add(chunksB[j])
			if err != nil {
				t.Fatalf("iteration %d: %s remaining seq %d: %v", i, chunksB[j].TransferID, chunksB[j].Seq, err)
			}
			if done != (j == len(chunksB)-1) {
				t.Fatalf("iteration %d: %s remaining seq %d: done=%v", i, chunksB[j].TransferID, chunksB[j].Seq, done)
			}
			if done {
				gotB = data
			}
		}
		if !bytes.Equal(gotB, payloadB) {
			t.Fatalf("iteration %d: surviving transfer %s reassembled %d bytes, want %d", i, idB, len(gotB), len(payloadB))
		}
		var gotA []byte
		for j, chunk := range chunksA {
			data, done, err := r.Add(chunk)
			if err != nil {
				t.Fatalf("iteration %d: %s restart seq %d: %v", i, idA, chunk.Seq, err)
			}
			if done != (j == len(chunksA)-1) {
				t.Fatalf("iteration %d: %s restart seq %d: done=%v", i, idA, chunk.Seq, done)
			}
			if done {
				gotA = data
			}
		}
		if !bytes.Equal(gotA, payloadA) {
			t.Fatalf("iteration %d: restarted transfer %s reassembled %d bytes, want %d", i, idA, len(gotA), len(payloadA))
		}
	}
}

func FuzzReassemblerChunks(f *testing.F) {
	seedTwo := make([]byte, localsync.MaxChunkSize+17)
	for i := range seedTwo {
		seedTwo[i] = byte(i*31 + 7)
	}
	f.Add("x", []byte("hello"), []byte(nil))
	f.Add("t", seedTwo, []byte(nil))
	f.Add("t", seedTwo, []byte{0, 1})
	f.Add("t", seedTwo, []byte{1, 0})
	f.Add("t", seedTwo, []byte{0, 0, 1})
	f.Fuzz(func(t *testing.T, id string, payload []byte, order []byte) {
		if id == "" {
			id = "x"
		}
		if len(id) > localsync.MaxTransferIDLen {
			id = id[:localsync.MaxTransferIDLen]
		}
		if len(payload) > 4*localsync.MaxChunkSize {
			payload = payload[:4*localsync.MaxChunkSize]
		}
		if len(order) > 256 {
			order = order[:256]
		}
		chunks := localsync.SplitChunks(id, payload)
		r := &localsync.Reassembler{}
		if len(order) == 0 {
			var got []byte
			for i, chunk := range chunks {
				data, done, err := r.Add(chunk)
				if err != nil {
					t.Fatalf("in-order add seq %d: %v", chunk.Seq, err)
				}
				if done != (i == len(chunks)-1) {
					t.Fatalf("in-order add seq %d: done=%v, want %v", chunk.Seq, done, i == len(chunks)-1)
				}
				if done {
					got = data
				}
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("in-order reassembled %d bytes, want %d", len(got), len(payload))
			}
			return
		}
		var got []byte
		completed := false
		for step, key := range order {
			chunk := chunks[int(key)%len(chunks)]
			data, done, err := r.Add(chunk)
			if err != nil {
				if !errors.Is(err, localsync.ErrChunkOrder) && !errors.Is(err, localsync.ErrChunkLimit) {
					t.Fatalf("step %d key %d seq %d: unexpected error %v", step, key, chunk.Seq, err)
				}
				continue
			}
			if done {
				completed = true
				got = data
			}
		}
		if completed && !bytes.Equal(got, payload) {
			t.Fatalf("reassembled %d bytes, want %d", len(got), len(payload))
		}
	})
}
