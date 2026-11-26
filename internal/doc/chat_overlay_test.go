package doc

import (
	"reflect"
	"testing"
)

func TestVVUnionTakesComponentwiseMax(t *testing.T) {
	local := VV{"dev-a": 2, "dev-b": 1}
	peer := VV{"dev-a": 1, "dev-b": 2, "dev-c": 0}
	got := local.Union(peer)
	want := VV{"dev-a": 2, "dev-b": 2}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("union = %v, want %v", got, want)
	}
	if !got.Covers(local) || !got.Covers(peer) {
		t.Fatalf("union %v does not cover both inputs", got)
	}
	if !reflect.DeepEqual(local, VV{"dev-a": 2, "dev-b": 1}) {
		t.Fatalf("union mutated its receiver: %v", local)
	}
	if !reflect.DeepEqual(peer, VV{"dev-a": 1, "dev-b": 2, "dev-c": 0}) {
		t.Fatalf("union mutated its argument: %v", peer)
	}
}

func TestChatOverlayKeepsBothSidesItemsAndText(t *testing.T) {
	peer := NewChatDoc("c1")
	peer.Items["i1"] = &Item{
		ID: "i1", Kind: "user", Author: "dev-p", HLC: HLC{MS: 100}, CreatedMS: 1000,
		Text: []TextChunk{
			{Device: "dev-p", Seq: 1, HLC: HLC{MS: 101}, Text: "hello "},
			{Device: "dev-p", Seq: 2, HLC: HLC{MS: 103}, Text: "world"},
		},
	}
	peer.Items["i3"] = &Item{ID: "i3", Kind: "user", Author: "dev-p", HLC: HLC{MS: 200}, CreatedMS: 2000}

	local := NewChatDoc("c1")
	local.Items["i1"] = &Item{
		ID: "i1", Kind: "user", Author: "dev-p", HLC: HLC{MS: 100}, CreatedMS: 1000,
		Text: []TextChunk{
			{Device: "dev-p", Seq: 2, HLC: HLC{MS: 103}, Text: "world"},
			{Device: "dev-l", Seq: 1, HLC: HLC{MS: 102}, Text: "there "},
		},
	}
	local.Items["i2"] = &Item{ID: "i2", Kind: "tool", Author: "dev-l", HLC: HLC{MS: 150}, CreatedMS: 1500}

	peer.OverlayLocalState(local)

	if len(peer.Items) != 3 || peer.Items["i2"] == nil || peer.Items["i3"] == nil {
		t.Fatalf("items after overlay = %v, want i1, i2, i3", peer.Items)
	}
	if got := peer.Items["i1"].Text; len(got) != 3 {
		t.Fatalf("i1 text chunks = %+v, want 3", got)
	}
	if got := peer.Items["i1"].MaterializedText(); got != "hello there world" {
		t.Fatalf("i1 text = %q, want %q", got, "hello there world")
	}
	if len(local.Items["i1"].Text) != 2 {
		t.Fatalf("overlay changed the local item: %+v", local.Items["i1"].Text)
	}
}

func TestChatOverlayKeepsItemValuesThePeerCannotCarry(t *testing.T) {
	stamp := Stamp{HLC: HLC{MS: 500}, Device: "dev-l"}
	peer := NewChatDoc("c1")
	peer.Items["i1"] = &Item{
		ID:     "i1",
		Fields: map[string]Field{"done": {Stamp: stamp}},
	}
	local := NewChatDoc("c1")
	local.Items["i1"] = &Item{
		ID: "i1", Kind: "user", Author: "dev-l", HLC: HLC{MS: 400}, CreatedMS: 4000,
		Fields: map[string]Field{"done": {Value: true, Stamp: stamp}},
	}

	peer.OverlayLocalState(local)

	item := peer.Items["i1"]
	if item.Kind != "user" || item.Author != "dev-l" {
		t.Fatalf("item = %+v, want the local kind and author", item)
	}
	if item.HLC != (HLC{MS: 400}) || item.CreatedMS != 4000 {
		t.Fatalf("item = %+v, want the local stamp and created_ms", item)
	}
	if got, ok := item.Fields["done"].Value.(bool); !ok || !got {
		t.Fatalf("done = %#v, want the local true", item.Fields["done"].Value)
	}
}

func TestChatOverlayFieldsFollowStampOrder(t *testing.T) {
	peer := NewChatDoc("c1")
	peer.Items["i1"] = &Item{ID: "i1", Fields: map[string]Field{
		"newer_peer":  {Value: "peer", Stamp: Stamp{HLC: HLC{MS: 300}, Device: "dev-p"}},
		"newer_local": {Value: "peer", Stamp: Stamp{HLC: HLC{MS: 100}, Device: "dev-p"}},
	}}
	local := NewChatDoc("c1")
	local.Items["i1"] = &Item{ID: "i1", Fields: map[string]Field{
		"newer_peer":  {Value: "local", Stamp: Stamp{HLC: HLC{MS: 200}, Device: "dev-l"}},
		"newer_local": {Value: "local", Stamp: Stamp{HLC: HLC{MS: 400}, Device: "dev-l"}},
	}}

	peer.OverlayLocalState(local)

	if got := peer.Items["i1"].Fields["newer_peer"].Value; got != "peer" {
		t.Fatalf("newer_peer = %#v, want the peer value", got)
	}
	field := peer.Items["i1"].Fields["newer_local"]
	if field.Value != "local" || field.Stamp.Device != "dev-l" {
		t.Fatalf("newer_local = %+v, want the local value and stamp", field)
	}
}

func TestChatOverlayUnionsBlobsAndTakesNewestExec(t *testing.T) {
	peer := NewChatDoc("c1")
	peer.Items["i1"] = &Item{
		ID:    "i1",
		Blobs: []BlobRef{{BlobID: "b1", Name: "x.png"}},
		Exec:  &Exec{State: "done", Attempt: 2, Stamp: Stamp{HLC: HLC{MS: 300}, Device: "host"}},
	}
	peer.Items["i2"] = &Item{
		ID:   "i2",
		Exec: &Exec{State: "running", Attempt: 1, Stamp: Stamp{HLC: HLC{MS: 100}, Device: "host"}},
	}
	local := NewChatDoc("c1")
	local.Items["i1"] = &Item{
		ID:    "i1",
		Blobs: []BlobRef{{BlobID: "b1", Name: "x.png"}, {BlobID: "b2", Name: "y.png"}},
		Exec:  &Exec{State: "queued", Attempt: 1, Stamp: Stamp{HLC: HLC{MS: 400}, Device: "dev-l"}},
	}
	local.Items["i2"] = &Item{
		ID:   "i2",
		Exec: &Exec{State: "queued", Attempt: 2, Stamp: Stamp{HLC: HLC{MS: 200}, Device: "dev-l"}},
	}

	peer.OverlayLocalState(local)

	if got := peer.Items["i1"].Blobs; len(got) != 2 {
		t.Fatalf("i1 blobs = %+v, want both", got)
	}
	if got := peer.Items["i1"].Exec; got == nil || got.State != "done" || got.Attempt != 2 {
		t.Fatalf("i1 exec = %+v, want the peer done attempt 2", got)
	}
	if got := peer.Items["i2"].Exec; got == nil || got.State != "queued" || got.Attempt != 2 {
		t.Fatalf("i2 exec = %+v, want the local queued attempt 2", got)
	}
}
