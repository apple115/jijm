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
