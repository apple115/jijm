package localstore

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
)

func TestLargeChatLocalFirstPaginationSearchTurnsAndChanges(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer svc.Close()

	const chatID = "large001"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "large", Created: 1000, Updated: 1000}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}

	b0, err := svc.PutBlob([]byte("line1\nline2\nline3\n"))
	if err != nil {
		t.Fatalf("PutBlob b0: %v", err)
	}
	b1, err := svc.PutBlob([]byte("line1\nline2-mod\nline3\nline4\n"))
	if err != nil {
		t.Fatalf("PutBlob b1: %v", err)
	}
	b2, err := svc.PutBlob([]byte("line1\nline2-final\nline3\nline4\nline5\n"))
	if err != nil {
		t.Fatalf("PutBlob b2: %v", err)
	}

	var wantIDs []string
	// Seed 120 turns (240 items: user + tool/assistant), including an early unique keyword
	// and two edits to the same file across early and late turns.
	for turn := 0; turn < 120; turn++ {
		text := fmt.Sprintf("user turn %03d", turn)
		if turn == 2 {
			text = "early needle-keyword in turn 2"
		}
		uid, err := svc.AppendChatItem(chatID, core.ChatItem{
			Kind: core.ChatUser,
			Text: text,
			Time: time.UnixMilli(int64(10_000 + turn*100)),
		})
		if err != nil {
			t.Fatalf("AppendChatItem user %d: %v", turn, err)
		}
		wantIDs = append(wantIDs, uid)

		var second core.ChatItem
		switch turn {
		case 1:
			second = core.ChatItem{
				Kind:       core.ChatTool,
				ReplyTo:    uid,
				ToolName:   "edit_file",
				ToolDetail: "app.go",
				ToolDone:   true,
				ToolOK:     true,
				Time:       time.UnixMilli(int64(10_000 + turn*100 + 10)),
				Files: []core.ChatFileRef{{
					Path:           "app.go",
					Tool:           true,
					Counted:        true,
					Added:          2,
					Deleted:        1,
					Patch:          "--- a/app.go\n+++ b/app.go\n@@ -1,3 +1,4 @@\n line1\n-line2\n+line2-mod\n line3\n+line4\n",
					BeforeSnapshot: b0,
					AfterSnapshot:  b1,
					Confidence:     "exact",
				}},
			}
		case 118:
			second = core.ChatItem{
				Kind:       core.ChatTool,
				ReplyTo:    uid,
				ToolName:   "edit_file",
				ToolDetail: "app.go",
				ToolDone:   true,
				ToolOK:     true,
				Time:       time.UnixMilli(int64(10_000 + turn*100 + 10)),
				Files: []core.ChatFileRef{{
					Path:           "app.go",
					Tool:           true,
					Counted:        true,
					Added:          2,
					Deleted:        1,
					Patch:          "--- a/app.go\n+++ b/app.go\n@@ -1,4 +1,5 @@\n line1\n-line2-mod\n+line2-final\n line3\n line4\n+line5\n",
					BeforeSnapshot: b1,
					AfterSnapshot:  b2,
					Confidence:     "exact",
				}},
			}
		default:
			second = core.ChatItem{
				Kind:    core.ChatAssistant,
				ReplyTo: uid,
				Text:    fmt.Sprintf("reply %03d %s", turn, strings.Repeat("a", 500)),
				Time:    time.UnixMilli(int64(10_000 + turn*100 + 10)),
			}
		}
		aid, err := svc.AppendChatItem(chatID, second)
		if err != nil {
			t.Fatalf("AppendChatItem reply %d: %v", turn, err)
		}
		wantIDs = append(wantIDs, aid)
	}

	// 1. Walk pages backwards from latest to oldest and verify strict contiguous order + wire budget.
	var collected []core.ChatItem
	before := -1
	pages := 0
	for {
		page, err := svc.LoadChatItemsPage(chatID, before, core.DefaultChatPageSize)
		if err != nil {
			t.Fatalf("LoadChatItemsPage(before=%d): %v", before, err)
		}
		if page.Total != len(wantIDs) {
			t.Fatalf("page.Total = %d, want %d", page.Total, len(wantIDs))
		}
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatalf("marshal page: %v", err)
		}
		if len(raw) > maxChatPageWireBytes+64*1024 {
			t.Fatalf("page wire bytes = %d exceeds safe single-frame budget", len(raw))
		}
		pages++
		collected = append(page.Items, collected...)
		if !page.HasMoreBefore {
			if page.StartIndex != 0 {
				t.Fatalf("final page StartIndex = %d, want 0", page.StartIndex)
			}
			break
		}
		before = page.StartIndex
	}
	if pages < 3 {
		t.Fatalf("expected >= 3 pages for 240 items, got %d", pages)
	}
	if len(collected) != len(wantIDs) {
		t.Fatalf("collected = %d items, want %d", len(collected), len(wantIDs))
	}
	for i, want := range wantIDs {
		if collected[i].DocID != want {
			t.Fatalf("collected[%d].DocID = %q, want %q", i, collected[i].DocID, want)
		}
	}

	// 2. Full-chat local search finds unloaded early item.
	hits, err := svc.SearchChatItemsInChat(chatID, "needle-keyword", 50)
	if err != nil {
		t.Fatalf("SearchChatItemsInChat: %v", err)
	}
	if len(hits) != 1 || hits[0].Index != 4 || hits[0].DocID != wantIDs[4] {
		t.Fatalf("search hits = %+v, want index 4 doc %s", hits, wantIDs[4])
	}

	// 3. Full-chat turn summaries returns all 120 user turns.
	turns, err := svc.ChatTurnSummaries(chatID)
	if err != nil {
		t.Fatalf("ChatTurnSummaries: %v", err)
	}
	if len(turns) != 120 || turns[2].Index != 4 || !strings.Contains(turns[2].Preview, "needle-keyword") {
		t.Fatalf("turns len=%d turn[2]=%+v", len(turns), turns[2])
	}

	// 4. Full-chat file changes aggregates early + late edits with exact net diff from blobstore.
	changes, err := svc.ChatFileChanges(chatID)
	if err != nil {
		t.Fatalf("ChatFileChanges: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want 1 file", changes)
	}
	ch := changes[0]
	if ch.Path != "app.go" || ch.BeforeSnapshot != b0 || ch.AfterSnapshot != b2 || !ch.Counted || ch.Added != 3 || ch.Deleted != 1 {
		t.Fatalf("aggregated file change = %+v, want net +3/-1 from b0->b2", ch)
	}

	// 5. LoadChatSnapshot reads snapshot bytes from local blobstore.
	gotB0, ok, err := svc.LoadChatSnapshot(chatID, b0)
	if err != nil || !ok || string(gotB0) != "line1\nline2\nline3\n" {
		t.Fatalf("LoadChatSnapshot(b0) = %q ok=%v err=%v", gotB0, ok, err)
	}
}
