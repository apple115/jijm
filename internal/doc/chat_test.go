package doc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChatApplyItemsTextAndExec(t *testing.T) {
	c := NewChatDoc("c1")
	apply := func(device string, seq uint64, hlc HLC, typ string, payload any) {
		t.Helper()
		op, err := NewOp("chat-c1", device, seq, hlc, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		if err := c.Apply(op); err != nil {
			t.Fatalf("Apply(%s seq %d): %v", typ, seq, err)
		}
	}

	apply("a", 1, HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "user", "author": "a", "created_ms": int64(1000),
	})
	apply("a", 2, HLC{MS: 101}, "item.text", map[string]any{
		"id": "i1", "device": "a", "seq": uint64(1), "hlc": HLC{MS: 101}, "text": "hello ",
	})

	apply("a", 3, HLC{MS: 103}, "item.text", map[string]any{
		"id": "i1", "device": "a", "seq": uint64(3), "hlc": HLC{MS: 103}, "text": "world",
	})
	apply("a", 4, HLC{MS: 102}, "item.text", map[string]any{
		"id": "i1", "device": "a", "seq": uint64(2), "hlc": HLC{MS: 102}, "text": "there ",
	})

	apply("a", 5, HLC{MS: 104}, "item.text", map[string]any{
		"id": "i1", "device": "a", "seq": uint64(3), "hlc": HLC{MS: 103}, "text": "world",
	})
	if got := c.Items["i1"].MaterializedText(); got != "hello there world" {
		t.Fatalf("text = %q, want %q", got, "hello there world")
	}

	apply("a", 6, HLC{MS: 105}, "item.field", map[string]any{
		"id": "i1", "field": "done", "value": true,
	})
	apply("a", 7, HLC{MS: 99}, "item.field", map[string]any{
		"id": "i1", "field": "done", "value": false,
	})
	if got, ok := c.Items["i1"].Fields["done"].Value.(bool); !ok || !got {
		t.Fatalf("done = %#v, want true", c.Items["i1"].Fields["done"].Value)
	}

	apply("a", 8, HLC{MS: 106}, "item.blob", map[string]any{
		"id": "i1", "blob_id": "b1", "name": "x.png", "media_type": "image/png", "w": 10, "h": 20,
	})
	apply("a", 9, HLC{MS: 107}, "item.blob", map[string]any{
		"id": "i1", "blob_id": "b1", "name": "x.png", "media_type": "image/png", "w": 10, "h": 20,
	})
	if len(c.Items["i1"].Blobs) != 1 {
		t.Fatalf("blobs = %+v, want one", c.Items["i1"].Blobs)
	}

	apply("a", 10, HLC{MS: 108}, "item.exec", map[string]any{
		"item_id": "i1", "state": "done", "host_id": "h1", "attempt": 1,
	})
	apply("a", 11, HLC{MS: 100}, "item.exec", map[string]any{
		"item_id": "i1", "state": "running", "host_id": "h1", "attempt": 1,
	})
	if got := c.Items["i1"].Exec; got == nil || got.State != "done" {
		t.Fatalf("exec = %+v, want done", got)
	}
	apply("a", 12, HLC{MS: 109}, "item.retry", map[string]any{
		"item_id": "i1", "attempt": 2,
	})
	if got := c.Items["i1"].Exec; got == nil || got.State != "queued" || got.Attempt != 2 {
		t.Fatalf("exec after retry = %+v, want queued attempt 2", got)
	}

	apply("b", 2, HLC{MS: 200}, "item.text", map[string]any{
		"id": "i2", "device": "b", "seq": uint64(1), "hlc": HLC{MS: 200}, "text": "later",
	})
	if _, ok := c.Items["i2"]; ok {
		t.Fatal("buffered item i2 was applied before its gap")
	}
	apply("b", 1, HLC{MS: 199}, "item.add", map[string]any{
		"id": "i2", "kind": "user", "author": "b", "created_ms": int64(2000),
	})
	if got := c.Items["i2"]; got == nil || got.MaterializedText() != "later" {
		t.Fatalf("item i2 = %+v, want text later", got)
	}

	if c.VV["a"] != 12 || c.VV["b"] != 2 {
		t.Fatalf("vv = %+v, want a:12 b:2", c.VV)
	}
}

func TestChatFieldNumberCanonicalization(t *testing.T) {
	c := NewChatDoc("c1")
	add := mustOp(t, "chat-c1", "a", 1, HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "tool", "author": "a", "created_ms": int64(1000),
	})
	if err := c.Apply(add); err != nil {
		t.Fatal(err)
	}
	field := Op{
		V: 1, Doc: "chat-c1", Device: "a", Seq: 2, HLC: HLC{MS: 101},
		Type:    "item.field",
		Payload: json.RawMessage(`{"id":"i1","field":"n","value":1.0}`),
	}
	if err := c.Apply(field); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(c.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, `"value":1`) || strings.Contains(got, `"value":1.0`) {
		t.Fatalf("snapshot = %s, want canonical value 1", got)
	}
}

func TestChatReferencedBlobIDsIncludesBufferedOps(t *testing.T) {
	c := NewChatDoc("c1")
	apply := func(typ string, payload any) {
		t.Helper()
		op, err := NewOp("chat-c1", "a", c.VV["a"]+1, HLC{MS: 100}, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		if err := c.Apply(op); err != nil {
			t.Fatalf("Apply(%s): %v", typ, err)
		}
	}
	apply("item.add", map[string]any{"id": "i1", "kind": "user"})
	apply("item.blob", map[string]any{"id": "i1", "blob_id": "b1"})
	apply("item.blob", map[string]any{"id": "i1", "blob_id": "b1"})

	op, err := NewOp("chat-c1", "b", 2, HLC{MS: 200}, "item.blob", map[string]any{
		"id": "i2", "blob_id": "b2",
	})
	if err != nil {
		t.Fatalf("NewOp buffered: %v", err)
	}
	if err := c.Apply(op); err != nil {
		t.Fatalf("Apply buffered: %v", err)
	}
	got := c.ReferencedBlobIDs()
	if len(got) != 2 || got[0] != "b1" || got[1] != "b2" {
		t.Fatalf("ReferencedBlobIDs = %v, want [b1 b2]", got)
	}
}

func TestChatReferencedBlobIDsIncludesFileSnapshots(t *testing.T) {
	c := NewChatDoc("c2")
	b1 := strings.Repeat("a", 64)
	b2 := strings.Repeat("b", 64)
	apply := func(typ string, payload any) {
		t.Helper()
		op, err := NewOp("chat-c2", "a", c.VV["a"]+1, HLC{MS: 100}, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		if err := c.Apply(op); err != nil {
			t.Fatalf("Apply(%s): %v", typ, err)
		}
	}
	apply("item.add", map[string]any{"id": "t1", "kind": "tool"})
	apply("item.field", map[string]any{
		"id":    "t1",
		"field": "files",
		"value": []map[string]any{
			{"path": "a.go", "before_snapshot": "missing", "after_snapshot": b1},
			{"path": "b.go", "before_snapshot": b1, "after_snapshot": b2},
		},
	})
	got := c.ReferencedBlobIDs()
	if len(got) != 2 || got[0] != b1 || got[1] != b2 {
		t.Fatalf("ReferencedBlobIDs = %v, want [%s %s]", got, b1, b2)
	}
}
