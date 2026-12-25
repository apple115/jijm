package app

import (
	"fmt"
	"testing"
	"time"

	"jijm/internal/core"
)

func TestLargeChatPaginatedLoadSearchAndLazyBlobDiff(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	chatID := c.meta.ID

	b0, err := svc.PutBlob([]byte("alpha\nbeta\n"))
	if err != nil {
		t.Fatal(err)
	}
	b1, err := svc.PutBlob([]byte("alpha\nbeta-edited\ngamma\n"))
	if err != nil {
		t.Fatal(err)
	}

	// Seed 130 items (> DefaultChatPageSize=80) in localstore.
	for i := 0; i < 65; i++ {
		txt := fmt.Sprintf("turn %02d prompt", i)
		if i == 1 {
			txt = "find-me-in-unloaded-page"
		}
		uid, err := svc.AppendChatItem(chatID, ChatItem{
			Kind: ChatUser, Text: txt, Time: time.UnixMilli(int64(1000 + i*10)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			_, err = svc.AppendChatItem(chatID, ChatItem{
				Kind: ChatTool, ReplyTo: uid, ToolName: "edit_file", ToolDetail: "early.go",
				ToolDone: true, ToolOK: true, Time: time.UnixMilli(int64(1005 + i*10)),
				Files: []ChatFileRef{{
					Path: "early.go", Tool: true, Counted: true, Added: 2, Deleted: 1,
					Patch:          "--- a/early.go\n+++ b/early.go\n@@ -1,2 +1,3 @@\n alpha\n-beta\n+beta-edited\n+gamma\n",
					BeforeSnapshot: b0, AfterSnapshot: b1, Confidence: "exact",
				}},
			})
		} else {
			_, err = svc.AppendChatItem(chatID, ChatItem{
				Kind: ChatAssistant, ReplyTo: uid, Text: fmt.Sprintf("reply %02d", i),
				Time: time.UnixMilli(int64(1005 + i*10)),
			})
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	// 1. Replay loads only the latest page (80 of 130), preserving HasMoreBefore and full-chat summaries.
	a.replayChatDocHistory(c)
	drainAllMemoryPosts(posted, 150*time.Millisecond)

	if len(c.items) != core.DefaultChatPageSize {
		t.Fatalf("initial loaded items = %d, want %d", len(c.items), core.DefaultChatPageSize)
	}
	if !c.docHasMoreBefore || c.docLoadedStart != 50 || c.docTotal != 130 {
		t.Fatalf("pagination state = hasMore:%v start:%d total:%d, want true/50/130", c.docHasMoreBefore, c.docLoadedStart, c.docTotal)
	}
	if !c.docTurnsLoaded || len(c.docTurns) != 65 {
		t.Fatalf("docTurns = loaded:%v len:%d, want true/65", c.docTurnsLoaded, len(c.docTurns))
	}
	if !c.docChangesLoaded || len(c.docFileChanges) != 1 || c.docFileChanges[0].Path != "early.go" {
		t.Fatalf("docFileChanges = loaded:%v files:%+v", c.docChangesLoaded, c.docFileChanges)
	}

	// 2. Agent Changes shows the early file even while paginated, and lazily loads blob diff on demand.
	files := a.agentChangeFiles()
	if len(files) != 1 || files[0].Path != "early.go" || !files[0].HasSnapshot {
		t.Fatalf("agentChangeFiles while paginated = %+v", files)
	}
	if add, del := a.agentChangeCounts(files[0]); add != 2 || del != 1 {
		t.Fatalf("agentChangeCounts before blob load = +%d/-%d, want +2/-1", add, del)
	}
	a.loadAgentChangeFile(files[0])
	drainAllMemoryPosts(posted, 150*time.Millisecond)
	gotContent := a.agentChanges.files[files[0].key()]
	if !gotContent.loaded || gotContent.err != "" || gotContent.before != "alpha\nbeta\n" || gotContent.text != "alpha\nbeta-edited\ngamma\n" {
		t.Fatalf("lazy blob diff content = %+v", gotContent)
	}

	// 3. In-chat search finds unloaded early item and stepping to it loads older pages automatically.
	a.chatSearch.open = true
	a.chatSearch.query = "find-me-in-unloaded-page"
	rows, _ := a.activeChatRowsAndKeys()
	a.refreshChatSearch(rows)
	drainAllMemoryPosts(posted, 150*time.Millisecond)
	if len(a.chatSearch.matches) != 1 || a.chatSearch.matches[0].docIndex != 2 {
		t.Fatalf("full-chat search matches = %+v, want 1 match at docIndex 2", a.chatSearch.matches)
	}
	a.chatSearchStep(1)
	drainAllMemoryPosts(posted, 150*time.Millisecond)
	if c.docHasMoreBefore || c.docLoadedStart != 0 || len(c.items) != 130 {
		t.Fatalf("after jump to unloaded search match: hasMore=%v start=%d len=%d, want false/0/130",
			c.docHasMoreBefore, c.docLoadedStart, len(c.items))
	}

	// 4. Subsequent doc refresh after appending a new message keeps all loaded older items intact!
	if _, err := svc.AppendChatItem(chatID, ChatItem{Kind: ChatUser, Text: "newest after load", Time: time.UnixMilli(99999)}); err != nil {
		t.Fatal(err)
	}
	a.refreshChatDocProjection(chatID)
	drainAllMemoryPosts(posted, 150*time.Millisecond)
	if len(c.items) != 131 || c.docLoadedStart != 0 || c.items[0].Text != "turn 00 prompt" || c.items[130].Text != "newest after load" {
		t.Fatalf("after doc refresh: len=%d start=%d first=%q last=%q",
			len(c.items), c.docLoadedStart, c.items[0].Text, c.items[len(c.items)-1].Text)
	}
}
