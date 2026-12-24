package localstore

import (
	"context"
	"encoding/json"
	"testing"

	"jijm/internal/core"
	"jijm/internal/doc"
)

// TestDocGetChatDocumentServesSnapshot covers the chat- branch of
// DocGet that the desktop proxy's LoadChatItems rides since
// chat.mirror retired: a live chat returns its ChatDoc snapshot JSON,
// an unknown chat is not_found, and the list documents are unaffected.
func TestDocGetChatDocumentServesSnapshot(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := context.Background()

	chat := core.Chat{ID: "c1a2b3d4", Title: "snap", Created: 1000, Updated: 1000}
	if err := svc.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chat.ID, core.ChatItem{Kind: core.ChatUser, Text: "hello docget"}); err != nil {
		t.Fatal(err)
	}

	raw, version, err := svc.DocGet(ctx, "chat-"+chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if version == 0 {
		t.Fatal("DocGet chat version = 0, want the snapshot VV total")
	}
	var decoded doc.ChatDoc
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ChatID != chat.ID || len(decoded.Items) != 1 {
		t.Fatalf("chat doc = %+v, want %s with one item", decoded, chat.ID)
	}
	for _, item := range decoded.Items {
		if got := core.DocItemText(item); got != "hello docget" {
			t.Fatalf("item text = %q, want %q", got, "hello docget")
		}
	}

	if _, _, err := svc.DocGet(ctx, "chat-00000000"); err == nil {
		t.Fatal("DocGet unknown chat succeeded, want not_found")
	} else if !core.IsNotFound(err) {
		t.Fatalf("DocGet unknown chat err = %v, want IsNotFound", err)
	}
	if _, _, err := svc.DocGet(ctx, "jijm.unknown"); !core.IsNotFound(err) {
		t.Fatalf("DocGet unknown name err = %v, want IsNotFound", err)
	}
}
