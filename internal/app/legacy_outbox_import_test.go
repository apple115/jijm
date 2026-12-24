package app

import (
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/core"
)

// seedLegacyOutboxRow inserts one outbox row exactly as an older
// build's projection AppendChatItem left it.
func seedLegacyOutboxRow(t *testing.T, p *projectionStore, entry projectionOutboxEntry) {
	t.Helper()
	images, err := json.Marshal(entry.Images)
	if err != nil {
		t.Fatal(err)
	}
	attachments, err := json.Marshal(entry.Attachments)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.db.Exec(`INSERT INTO outbox (id, chat_id, host_id, project_id, item_id, text, images, attachments, created_ms, state, error, attempt)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.ChatID, entry.HostID, entry.ProjectID, entry.ItemID, entry.Text,
		string(images), string(attachments), entry.CreatedMS, entry.State, entry.Error, entry.Attempt); err != nil {
		t.Fatal(err)
	}
}

// TestImportLegacyOutboxRows lands older builds' queued sends in the
// document library once: queued rows become queued deposits, failed
// rows plain history, sent rows are dropped, and a turn the old pump
// already executed is not imported twice.
func TestImportLegacyOutboxRows(t *testing.T) {
	projDir := t.TempDir()
	proj, err := openProjectionStore(projDir)
	if err != nil {
		t.Fatal(err)
	}
	defer proj.Close()
	const (
		projectID = "1111111111111111"
		chatID    = "2222222222222222"
		hostID    = "3333333333333333"
	)
	if err := proj.UpsertProject(core.Project{ID: projectID, Name: "p"}); err != nil {
		t.Fatal(err)
	}
	meta := core.Chat{ID: chatID, ProjectID: projectID, Title: "legacy chat", HostID: hostID,
		Created: 1762764000, Updated: 1762764000000}
	if err := proj.CreateChatRow(meta); err != nil {
		t.Fatal(err)
	}

	svc := mustOpenLocalDocs(t, t.TempDir())
	defer svc.Close()
	// One turn the old pump already executed before a crash: the doc
	// holds it done, so its queued entry must not import again.
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatal(err)
	}
	doneID, err := svc.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "already sent", ExecState: "queued",
		Time: time.UnixMilli(1762764001000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetChatItemExec(chatID, doneID, "done", 1, ""); err != nil {
		t.Fatal(err)
	}

	seedLegacyOutboxRow(t, proj, projectionOutboxEntry{
		ID: "aaaaaaaabbbbbbbb", ChatID: chatID, HostID: hostID, ProjectID: projectID,
		ItemID: outboxItemPrefix + "aaaaaaaabbbbbbbb", Text: "still queued",
		CreatedMS: 1762764002000, State: outboxQueued,
	})
	seedLegacyOutboxRow(t, proj, projectionOutboxEntry{
		ID: "ccccccccdddddddd", ChatID: chatID, HostID: hostID, ProjectID: projectID,
		ItemID: outboxItemPrefix + "ccccccccdddddddd", Text: "failed before",
		CreatedMS: 1762764003000, State: outboxFailed, Error: "boom",
	})
	seedLegacyOutboxRow(t, proj, projectionOutboxEntry{
		ID: "eeeeeeeeffffffff", ChatID: chatID, HostID: hostID, ProjectID: projectID,
		ItemID: outboxItemPrefix + "eeeeeeeeffffffff", Text: "already sent",
		CreatedMS: 1762764004000, State: outboxQueued,
	})
	seedLegacyOutboxRow(t, proj, projectionOutboxEntry{
		ID: "1111222233334444", ChatID: chatID, HostID: hostID, ProjectID: projectID,
		ItemID: outboxItemPrefix + "1111222233334444", Text: "sent long ago",
		CreatedMS: 1762764005000, State: outboxSent,
	})

	a := &App{projection: proj, localDocs: svc}
	a.importLegacyOutboxRows()

	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatal(err)
	}
	byText := map[string]core.ChatItem{}
	for _, item := range items {
		if item.Kind == core.ChatUser {
			byText[item.Text] = item
		}
	}
	if got := byText["still queued"]; got.ExecState != "queued" || got.DocID != outboxItemPrefix+"aaaaaaaabbbbbbbb" {
		t.Fatalf("queued import = %+v, want queued deposit with legacy DocID", got)
	}
	if got, ok := byText["failed before"]; !ok || got.ExecState != "" {
		t.Fatalf("failed import = %+v ok=%v, want plain history row", got, ok)
	}
	if _, ok := byText["sent long ago"]; ok {
		t.Fatalf("sent row imported, want dropped")
	}
	userRows := 0
	for _, item := range items {
		if item.Kind == core.ChatUser && item.Text == "already sent" {
			userRows++
		}
	}
	if userRows != 1 {
		t.Fatalf("already-sent rows = %d, want exactly the pre-existing done row", userRows)
	}
	if left := proj.LegacyOutboxEntries(); len(left) != 0 {
		t.Fatalf("legacy entries left = %+v, want all consumed", left)
	}

	// Second startup import is a no-op.
	a.importLegacyOutboxRows()
	items2, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items2) != len(items) {
		t.Fatalf("second import changed rows: %d -> %d", len(items), len(items2))
	}
}
