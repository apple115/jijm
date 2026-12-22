package localstore

import (
	"testing"
	"time"

	"jijm/internal/core"
)

func TestChatTitleLockedPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	meta := core.Chat{
		ID: "a1b2c3d4", Title: "手动命名", TitleLocked: true,
		Created: time.Now().Unix(), Updated: time.Now().UnixMilli(),
	}
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if got := svc.ChatList()[0]; !got.TitleLocked {
		t.Fatalf("projection lock = %v, want true", got.TitleLocked)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := OpenService(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	got, ok := reopened.ChatMeta("a1b2c3d4")
	if !ok || !got.TitleLocked || got.Title != "手动命名" {
		t.Fatalf("reopened meta = %+v, ok=%v", got, ok)
	}
}
