package remote

import (
	"strings"
	"testing"
)

func TestTrimOldestSkipsOversizedItems(t *testing.T) {
	items := []int{0, 1, 2, 3, 4}
	kept := trimOldest(items, 6)
	if len(kept) != 3 || kept[0] != 2 || kept[1] != 3 || kept[2] != 4 {
		t.Fatalf("trimOldest = %v", kept)
	}
	if kept := trimOldest(items, 1); len(kept) != 0 {
		t.Fatalf("trimOldest with single-byte budget = %v", kept)
	}
	if kept := trimOldest(items, 0); len(kept) != 0 {
		t.Fatalf("trimOldest with zero budget = %v", kept)
	}
}

func TestCompleteChatSnapshotKeepsHistoryBesideOversizedItem(t *testing.T) {
	oldItem := ChatItem{ID: "old", Kind: "assistant", Text: "earlier answer"}
	giant := ChatItem{
		ID:       "giant",
		Kind:     "tool",
		ToolName: "Bash",
		Files: []ChatFileRef{{
			Path:  "big.go",
			Patch: strings.Repeat("a", maxEventBodyBytes+1024),
		}},
	}
	snapshot := ChatSnapshot{Version: 7, Items: []ChatItem{oldItem, giant}}
	got := completeChatSnapshot("c1", snapshot, nil)
	if !got.Truncated {
		t.Fatal("snapshot with dropped oversized item must be marked truncated")
	}
	if len(got.Items) != 1 || got.Items[0].ID != "old" {
		t.Fatalf("items = %+v, want the earlier item kept", got.Items)
	}
}

func TestTrimOldestStopsAtBudgetWithoutPackingAncientSmallItems(t *testing.T) {
	items := []ChatItem{
		{ID: "ancient1", Kind: "user", Text: "old"},
		{ID: "ancient2", Kind: "user", Text: "old2"},
		{ID: "mid_big", Kind: "tool", Text: strings.Repeat("x", 400)},
		{ID: "recent", Kind: "assistant", Text: strings.Repeat("y", 200)},
	}
	// Budget fits "recent" (~350B) and would also fit "ancient1"+"ancient2",
	// but NOT "mid_big" (~550B). trimOldest must stop at "mid_big" and NOT skip
	// past it to cherry-pick ancient small items into leftover bytes.
	kept := trimOldest(items, 750)
	if len(kept) != 1 || kept[0].ID != "recent" {
		t.Fatalf("trimOldest cherry-picked across boundary: got %+v, want only [recent]", kept)
	}
}

func TestBuildChatDeltaForcesResetWhenOrderChangesOrOldItemEnters(t *testing.T) {
	prev := deviceChatSeen{
		version: 1,
		items: []ChatItem{
			{ID: "u1", Kind: "user", Text: "first"},
			{ID: "u2", Kind: "user", Text: "second"},
		},
	}
	// Reply to u1 inserted before u2 must trigger Reset so client doesn't append it after u2.
	next := ChatSnapshot{
		Version:   2,
		Truncated: true,
		Items: []ChatItem{
			{ID: "u1", Kind: "user", Text: "first"},
			{ID: "a1", ReplyTo: "u1", Kind: "assistant", Text: "reply to first"},
			{ID: "u2", Kind: "user", Text: "second"},
		},
	}
	delta := buildChatDelta("c1", prev, next)
	if !delta.Reset {
		t.Fatalf("expected Reset=true when new item appears before existing item, got delta=%+v", delta)
	}
	if !delta.Truncated {
		t.Fatalf("expected Truncated=true preserved on delta reset")
	}
	if len(delta.Upsert) != 3 || delta.Upsert[1].ID != "a1" {
		t.Fatalf("delta.Upsert = %+v, want full ordered snapshot", delta.Upsert)
	}
}
