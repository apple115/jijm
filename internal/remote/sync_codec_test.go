package remote

import (
	"strings"
	"testing"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

func TestSyncMessagesZstdRoundTripAndThresholds(t *testing.T) {
	// Tiny payload should not be compressed.
	tiny, err := localsync.NewMessage(localsync.TypeAck, localsync.Ack{
		Doc: "chat-1",
		VV:  doc.VV{"host": 1},
	})
	if err != nil {
		t.Fatalf("NewMessage tiny: %v", err)
	}
	if _, ok, err := EncodeSyncMessagesZstd([]localsync.Message{tiny}); err != nil || ok {
		t.Fatalf("EncodeSyncMessagesZstd(tiny) = ok:%v err:%v, want false, nil", ok, err)
	}

	// Realistic multi-KB chat ops should compress significantly and round-trip cleanly.
	var msgs []localsync.Message
	for i := 0; i < 20; i++ {
		op, err := doc.NewOp("chat-1", "mac", uint64(i+1), doc.HLC{MS: int64(1000 + i)}, "item.text", map[string]any{
			"id":     "m1",
			"device": "mac",
			"seq":    uint64(i + 1),
			"hlc":    doc.HLC{MS: int64(1000 + i)},
			"text":   strings.Repeat("func handleSync(ctx context.Context) error { return nil }\n", 8),
		})
		if err != nil {
			t.Fatalf("NewOp: %v", err)
		}
		m, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "chat-1", Ops: []doc.Op{op}})
		if err != nil {
			t.Fatalf("NewMessage push: %v", err)
		}
		msgs = append(msgs, m)
	}
	compressed, ok, err := EncodeSyncMessagesZstd(msgs)
	if err != nil || !ok {
		t.Fatalf("EncodeSyncMessagesZstd(large) = ok:%v err:%v, want true, nil", ok, err)
	}
	decoded, err := DecodeSyncMessagesZstd(compressed)
	if err != nil {
		t.Fatalf("DecodeSyncMessagesZstd: %v", err)
	}
	if len(decoded) != len(msgs) {
		t.Fatalf("decoded len = %d, want %d", len(decoded), len(msgs))
	}
	for i := range msgs {
		if decoded[i].Type != msgs[i].Type || string(decoded[i].Payload) != string(msgs[i].Payload) {
			t.Fatalf("message %d mismatch after zstd round-trip", i)
		}
	}

	// Corrupt zstd bytes must be rejected.
	if _, err := DecodeSyncMessagesZstd([]byte("not-valid-zstd-data")); err == nil {
		t.Fatal("DecodeSyncMessagesZstd accepted corrupt bytes")
	}
}
