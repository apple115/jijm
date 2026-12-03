package core

import "testing"

func TestInsertTurnOrderedItem(t *testing.T) {
	items := []ChatItem{
		{ID: "u1", DocID: "m1", Kind: ChatUser, Text: "first"},
		{ID: "t1", DocID: "d-t1", Kind: ChatTool, ReplyTo: "m1"},
		{ID: "u2", DocID: "m2", Kind: ChatUser, Text: "second"},
		{ID: "a2", DocID: "d-a2", Kind: ChatAssistant, Text: "second reply", ReplyTo: "m2"},
	}

	items = InsertTurnOrderedItem(items, ChatItem{
		ID: "a1", DocID: "d-a1", Kind: ChatAssistant, Text: "first reply", ReplyTo: "m1",
	})
	want := []string{"u1", "t1", "a1", "u2", "a2"}
	if len(items) != len(want) {
		t.Fatalf("len(items) = %d, want %d", len(items), len(want))
	}
	for i, id := range want {
		if items[i].ID != id {
			t.Fatalf("items[%d].ID = %q, want %q (all=%+v)", i, items[i].ID, id, items)
		}
	}

	// User messages and items without ReplyTo append at the end.
	items = InsertTurnOrderedItem(items, ChatItem{ID: "u3", DocID: "m3", Kind: ChatUser, Text: "third"})
	if items[len(items)-1].ID != "u3" {
		t.Fatalf("last item = %q, want u3", items[len(items)-1].ID)
	}
}
