package localsync_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

func TestSplitChunksBoundaries(t *testing.T) {
	max := localsync.MaxChunkSize
	cases := []struct {
		name   string
		size   int
		chunks int
	}{
		{"empty", 0, 1},
		{"one-byte", 1, 1},
		{"below-limit", max - 1, 1},
		{"exact-limit", max, 1},
		{"over-limit", max + 1, 2},
		{"two-limits", 2 * max, 2},
		{"over-two-limits", 2*max + 1, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte{0x5a}, tc.size)
			chunks := localsync.SplitChunks("transfer-1", payload)
			if len(chunks) != tc.chunks {
				t.Fatalf("split %d bytes into %d chunks, want %d", tc.size, len(chunks), tc.chunks)
			}
			total := 0
			for i, chunk := range chunks {
				if chunk.TransferID != "transfer-1" {
					t.Fatalf("chunk %d transfer id = %q", i, chunk.TransferID)
				}
				if chunk.Seq != uint64(i) {
					t.Fatalf("chunk %d seq = %d", i, chunk.Seq)
				}
				if chunk.Final != (i == len(chunks)-1) {
					t.Fatalf("chunk %d final = %v", i, chunk.Final)
				}
				if len(chunk.Data) > max {
					t.Fatalf("chunk %d is %d bytes, over the %d limit", i, len(chunk.Data), max)
				}
				total += len(chunk.Data)
			}
			if total != tc.size {
				t.Fatalf("chunks carry %d bytes, want %d", total, tc.size)
			}

			r := &localsync.Reassembler{}
			var got []byte
			for _, chunk := range chunks {
				data, done, err := r.Add(chunk)
				if err != nil {
					t.Fatalf("add seq %d: %v", chunk.Seq, err)
				}
				if done {
					got = data
				}
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("reassembled %d bytes, want %d", len(got), len(payload))
			}
		})
	}
}

func TestReassemblerRejectsOutOfOrderChunks(t *testing.T) {
	payload := bytes.Repeat([]byte{0x11}, localsync.MaxChunkSize+16)
	chunks := localsync.SplitChunks("t", payload)
	r := &localsync.Reassembler{}

	if _, _, err := r.Add(chunks[1]); !errors.Is(err, localsync.ErrChunkOrder) {
		t.Fatalf("first chunk seq 1 error = %v, want ErrChunkOrder", err)
	}
	// The failed transfer is dropped, so a clean start works.
	if _, done, err := r.Add(chunks[0]); err != nil || done {
		t.Fatalf("clean start: done=%v err=%v", done, err)
	}
	if _, _, err := r.Add(chunks[0]); !errors.Is(err, localsync.ErrChunkOrder) {
		t.Fatalf("duplicate chunk error = %v, want ErrChunkOrder", err)
	}
	// Restart after the duplicate dropped the transfer.
	if _, done, err := r.Add(chunks[0]); err != nil || done {
		t.Fatalf("restart: done=%v err=%v", done, err)
	}
	data, done, err := r.Add(chunks[1])
	if err != nil || !done {
		t.Fatalf("final chunk: done=%v err=%v", done, err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("reassembled %d bytes, want %d", len(data), len(payload))
	}
}

func TestReassemblerKeepsTransfersSeparate(t *testing.T) {
	a := bytes.Repeat([]byte{0xaa}, localsync.MaxChunkSize+8)
	b := bytes.Repeat([]byte{0xbb}, localsync.MaxChunkSize+8)
	aChunks := localsync.SplitChunks("a", a)
	bChunks := localsync.SplitChunks("b", b)
	if len(aChunks) != 2 || len(bChunks) != 2 {
		t.Fatalf("expected two chunks per transfer, got %d and %d", len(aChunks), len(bChunks))
	}

	r := &localsync.Reassembler{}
	if _, done, err := r.Add(aChunks[0]); err != nil || done {
		t.Fatalf("a0: done=%v err=%v", done, err)
	}
	if _, done, err := r.Add(bChunks[0]); err != nil || done {
		t.Fatalf("b0: done=%v err=%v", done, err)
	}
	if _, done, err := r.Add(aChunks[1]); err != nil || !done {
		t.Fatalf("a1: done=%v err=%v", done, err)
	}
	data, done, err := r.Add(bChunks[1])
	if err != nil || !done {
		t.Fatalf("b1: done=%v err=%v", done, err)
	}
	if !bytes.Equal(data, b) {
		t.Fatal("transfer b was mixed with transfer a")
	}
}

func TestEngineReassemblesChunkedSnapshot(t *testing.T) {
	aStore := newFakeStore()
	text := strings.Repeat("x", 700*1024)
	aStore.apply(t,
		chatOp(t, "c1", "dev-a", 1, 1000, "item.add", map[string]any{
			"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1000),
		}),
		chatOp(t, "c1", "dev-a", 2, 1001, "item.text", map[string]any{"id": "m1", "text": text}),
	)
	aStore.compact("chat-c1", doc.VV{"dev-a": 1})

	a := newEngine(aStore, "dev-a")
	bStore := newFakeStore()
	b := newEngine(bStore, "dev-b")

	responses := handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc:      "chat-c1",
		VV:       doc.VV{},
		MaxBytes: 64 * 1024,
	}))
	if len(responses) < 2 {
		t.Fatalf("large pull returned %d messages, want chunks", len(responses))
	}

	var ack *localsync.Ack
	for i, resp := range responses {
		if resp.Type != localsync.TypeChunk {
			t.Fatalf("response %d type = %q, want %q", i, resp.Type, localsync.TypeChunk)
		}
		chunk := decode[localsync.Chunk](t, resp)
		if chunk.Seq != uint64(i) {
			t.Fatalf("chunk %d seq = %d", i, chunk.Seq)
		}
		if chunk.Final != (i == len(responses)-1) {
			t.Fatalf("chunk %d final = %v", i, chunk.Final)
		}
		if len(chunk.Data) > 64*1024 {
			t.Fatalf("chunk %d is %d bytes, over MaxBytes", i, len(chunk.Data))
		}
		for _, out := range handle(t, b, resp) {
			if out.Type == localsync.TypeAck {
				got := decode[localsync.Ack](t, out)
				ack = &got
			}
		}
	}
	if ack == nil {
		t.Fatal("final chunk did not produce an ack")
	}
	if !sameVV(ack.VV, doc.VV{"dev-a": 2}) {
		t.Fatalf("ack vv = %v, want dev-a:2", ack.VV)
	}
	if got := bStore.chat("c1").Items["m1"].MaterializedText(); got != text {
		t.Fatalf("reassembled text length = %d, want %d", len(got), len(text))
	}
}
