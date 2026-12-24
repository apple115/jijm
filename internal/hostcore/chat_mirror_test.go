package hostcore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"jijm/internal/core"
	"jijm/internal/model"
)

// newMirrorRuntime builds a runtime that was never started and never opened
// the chat: chat.mirror must serve the document store without a live
// session, so r.chats stays empty throughout these tests.
func newMirrorRuntime(t *testing.T, docs core.DocService) *ChatRuntime {
	t.Helper()
	return NewChatRuntime(SessionConfig{
		Docs:     docs,
		Context:  context.Background(),
		Post:     func(fn func()) { fn() },
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
	})
}

func seedMirrorItems(t *testing.T, svc interface {
	AppendChatItem(string, core.ChatItem) (string, error)
}, chatID string, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		if _, err := svc.AppendChatItem(chatID, core.ChatItem{
			Kind: core.ChatUser,
			Text: fmt.Sprintf("item-%03d", i),
		}); err != nil {
			t.Fatalf("AppendChatItem %d: %v", i, err)
		}
	}
}

func TestFullChatItemsPagesPastLiveWindow(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-mirror")
	seedMirrorItems(t, svc, meta.ID, 250)
	r := newMirrorRuntime(t, svc)

	var stitched []string
	for offset := 0; ; offset += 100 {
		page, total, err := r.FullChatItems(meta.ID, offset, 100)
		if err != nil {
			t.Fatalf("FullChatItems(offset=%d): %v", offset, err)
		}
		if total != 250 {
			t.Fatalf("offset=%d total=%d, want 250", offset, total)
		}
		if page == nil {
			t.Fatalf("offset=%d returned a nil page", offset)
		}
		for _, item := range page {
			stitched = append(stitched, item.Text)
		}
		if offset+100 >= total {
			break
		}
	}
	if len(stitched) != 250 {
		t.Fatalf("stitched %d items, want 250", len(stitched))
	}
	for i, text := range stitched {
		if want := fmt.Sprintf("item-%03d", i); text != want {
			t.Fatalf("stitched[%d]=%q, want %q", i, text, want)
		}
	}
	if len(r.chats) != 0 {
		t.Fatalf("mirror opened a live session: %d chats resident, want 0", len(r.chats))
	}
}

func TestFullChatItemsClampsOffsetAndLimit(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-mirror-clamp")
	seedMirrorItems(t, svc, meta.ID, 250)
	r := newMirrorRuntime(t, svc)

	cases := []struct {
		name      string
		offset    int
		limit     int
		wantLen   int
		wantFirst string
		wantLast  string
	}{
		{name: "limit zero means 50", offset: 0, limit: 0, wantLen: 50, wantFirst: "item-000", wantLast: "item-049"},
		{name: "negative limit means 50", offset: 0, limit: -7, wantLen: 50, wantFirst: "item-000", wantLast: "item-049"},
		{name: "negative offset means 0", offset: -5, limit: 3, wantLen: 3, wantFirst: "item-000", wantLast: "item-002"},
		{name: "limit over 200 truncates", offset: 0, limit: 999, wantLen: 200, wantFirst: "item-000", wantLast: "item-199"},
		{name: "last partial page", offset: 249, limit: 50, wantLen: 1, wantFirst: "item-249", wantLast: "item-249"},
		{name: "offset at total is empty", offset: 250, limit: 50, wantLen: 0},
		{name: "offset past total is empty", offset: 999, limit: 10, wantLen: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, total, err := r.FullChatItems(meta.ID, tc.offset, tc.limit)
			if err != nil {
				t.Fatalf("FullChatItems: %v", err)
			}
			if total != 250 {
				t.Fatalf("total=%d, want 250", total)
			}
			if page == nil {
				t.Fatal("page is nil, want a non-nil slice")
			}
			if len(page) != tc.wantLen {
				t.Fatalf("len(page)=%d, want %d", len(page), tc.wantLen)
			}
			if tc.wantLen > 0 && (page[0].Text != tc.wantFirst || page[len(page)-1].Text != tc.wantLast) {
				t.Fatalf("page span %q..%q, want %q..%q", page[0].Text, page[len(page)-1].Text, tc.wantFirst, tc.wantLast)
			}
		})
	}

	empty := createRuntimeChat(t, svc, "c-mirror-empty")
	page, total, err := r.FullChatItems(empty.ID, 0, 0)
	if err != nil || total != 0 || page == nil || len(page) != 0 {
		t.Fatalf("empty chat = %v total=%d page=%#v, want non-nil empty page", err, total, page)
	}
}

func TestFullChatItemsUnknownDeletedAndNotReady(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-mirror-gone")
	seedMirrorItems(t, svc, meta.ID, 1)
	if err := svc.RemoveChat(meta.ID); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	r := newMirrorRuntime(t, svc)

	for _, chatID := range []string{"c-missing", meta.ID} {
		if _, _, err := r.FullChatItems(chatID, 0, 10); !errors.Is(err, model.ErrRemoteUnknownChat) {
			t.Fatalf("FullChatItems(%q) err=%v, want ErrRemoteUnknownChat", chatID, err)
		}
	}

	noDocs := newMirrorRuntime(t, nil)
	if _, _, err := noDocs.FullChatItems(meta.ID, 0, 10); !errors.Is(err, model.ErrNotReady) {
		t.Fatalf("nil Docs err=%v, want ErrNotReady", err)
	}
	var nilRuntime *ChatRuntime
	if _, _, err := nilRuntime.FullChatItems(meta.ID, 0, 10); !errors.Is(err, model.ErrNotReady) {
		t.Fatalf("nil runtime err=%v, want ErrNotReady", err)
	}
}

func TestFullChatItemsAssistantImageRefsOnPage(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-mirror-img")
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, encodeTestPNG(t, 24, 16), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(meta.ID, core.ChatItem{Kind: core.ChatUser, Text: "hi"}); err != nil {
		t.Fatalf("AppendChatItem user: %v", err)
	}
	if _, err := svc.AppendChatItem(meta.ID, core.ChatItem{
		Kind: core.ChatAssistant,
		Text: "before\n\n![shot](" + path + ")",
	}); err != nil {
		t.Fatalf("AppendChatItem assistant: %v", err)
	}
	r := newMirrorRuntime(t, svc)

	page, total, err := r.FullChatItems(meta.ID, 0, 50)
	if err != nil {
		t.Fatalf("FullChatItems: %v", err)
	}
	if total != 2 || len(page) != 2 {
		t.Fatalf("total=%d len=%d, want 2 and 2", total, len(page))
	}
	refs := page[1].Images
	if len(refs) != 1 || refs[0].Name != "shot.png" || refs[0].MediaType != "image/png" {
		t.Fatalf("assistant images=%+v, want one shot.png png ref", refs)
	}
}
