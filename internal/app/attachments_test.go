package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/blobstore"
	"jijm/internal/remote"
)

func TestAddAttachmentPathsStoresOriginalBlob(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	data := []byte("%PDF-1.4 original report bytes")
	path := filepath.Join(t.TempDir(), "季度报告.pdf")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	a.addAttachmentPaths([]string{path})
	if len(a.draftAttachments) != 1 {
		t.Fatalf("draft attachments = %d, notices = %+v", len(a.draftAttachments), a.notices)
	}
	att := a.draftAttachments[0]
	if att.Name != "季度报告.pdf" || att.Size != int64(len(data)) || att.BlobID != blobstore.ID(data) || !bytes.Equal(att.Data, data) {
		t.Fatalf("attachment = %+v", att)
	}
	a.appendUserDocFor(c, "看看这个文件", nil, a.draftAttachments, "")
	items, err := a.localDocs.LoadChatItems(c.meta.ID)
	if err != nil || len(items) != 1 || len(items[0].Attachments) != 1 || len(items[0].Images) != 0 {
		t.Fatalf("stored items = %+v, err = %v", items, err)
	}
	stored := items[0].Attachments[0]
	if stored.BlobID != att.BlobID || stored.Name != att.Name || stored.Size != att.Size {
		t.Fatalf("stored attachment = %+v", stored)
	}
	got, missing, err := readChatBlobBytes(a.localDocs, stored.BlobID)
	if err != nil || missing || !bytes.Equal(got, data) {
		t.Fatalf("stored blob = %q missing=%v err=%v", got, missing, err)
	}
}

func TestAddAttachmentPathsCapsAtHostLimit(t *testing.T) {
	a := New("")
	activeChat(t, a)
	paths := make([]string, remote.MaxChatAttachments+1)
	for i := range paths {
		paths[i] = filepath.Join(t.TempDir(), "note"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(paths[i], []byte("hello "+string(rune('a'+i))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a.addAttachmentPaths(paths)
	if len(a.draftAttachments) != remote.MaxChatAttachments {
		t.Fatalf("draft attachments = %d, want %d", len(a.draftAttachments), remote.MaxChatAttachments)
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "最多添加") {
		t.Fatalf("notices = %+v", a.notices)
	}
}

func TestPickedAttachmentsStayWithTheChatThatOpenedTheDialog(t *testing.T) {
	a := New("")
	first := newChatState("first", "")
	second := newChatState("second", "")
	a.chats = []*chatState{first, second}
	a.loadActiveMirror(second)
	a.installPickedAttachments("first", []attachmentLoad{{
		name: "report.pdf", mediaType: "application/pdf", size: 4, data: []byte("data"),
	}})
	if len(a.draftAttachments) != 0 || len(second.attachments) != 0 || len(first.attachments) != 0 {
		t.Fatal("a picked file landed after a chat switch")
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "已切换会话") {
		t.Fatalf("notices = %+v", a.notices)
	}
}
