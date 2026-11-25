package app

import (
	"encoding/json"
	"testing"
)

// seedWipedBinding writes the history the stale host produced: the project
// and its chat first, then the empty project_id it synced back after seeing
// an unknown id in its old list.
func seedWipedBinding(t *testing.T, svc *localDocsService, projectID, chatID string) {
	t.Helper()
	writeLocalProjects(t, svc, []Project{{ID: projectID, Name: "Work", Path: "/home/u/Work"}})
	writeLocalChats(t, svc, []Chat{{ID: chatID, Title: "上传了", ProjectID: projectID}})
	writeLocalChats(t, svc, []Chat{{ID: chatID, Title: "上传了"}})
}

// TestRepairChatProjectBindingsRestoresTheWipedBinding is the recovery for
// the chats a stale host ungrouped. The most recent non-empty project_id in
// the workspace history wins, and the repair is a normal chat.upsert, so a
// second launch has nothing left to do.
func TestRepairChatProjectBindingsRestoresTheWipedBinding(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		projectID = "6af8fec1"
		chatID    = "9a1b401f"
	)
	seedWipedBinding(t, svc, projectID, chatID)
	flushLocalDocs(t, svc)
	before := len(readWorkspaceOpsFile(t, dir))

	repaired, err := svc.RepairChatProjectBindings()
	if err != nil {
		t.Fatalf("RepairChatProjectBindings: %v", err)
	}
	if repaired != 1 {
		t.Fatalf("repaired = %d, want 1", repaired)
	}
	chats := svc.ChatList()
	if len(chats) != 1 || chats[0].ProjectID != projectID {
		t.Fatalf("chats after the repair = %+v, want the project restored", chats)
	}
	flushLocalDocs(t, svc)
	ops := readWorkspaceOpsFile(t, dir)
	if len(ops) != before+1 {
		t.Fatalf("workspace ops = %d, want one repair op", len(ops)-before)
	}
	var payload localChatUpsert
	if err := json.Unmarshal(ops[len(ops)-1].Payload, &payload); err != nil {
		t.Fatalf("decode the repair op: %v", err)
	}
	if ops[len(ops)-1].Type != "chat.upsert" || payload.ID != chatID ||
		payload.ProjectID == nil || *payload.ProjectID != projectID {
		t.Fatalf("the repair op = %+v %+v", ops[len(ops)-1], payload)
	}

	repaired, err = svc.RepairChatProjectBindings()
	if err != nil || repaired != 0 {
		t.Fatalf("second run repaired %d, err %v; want a no-op", repaired, err)
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != len(ops) {
		t.Fatalf("the second run wrote %d ops", after-len(ops))
	}
}

// TestRepairSkipsAProjectThatIsGone covers history whose last binding names
// a project the person has since deleted: the chat stays ungrouped.
func TestRepairSkipsAProjectThatIsGone(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		projectID = "6af8fec1"
		chatID    = "9a1b401f"
	)
	seedWipedBinding(t, svc, projectID, chatID)
	writeLocalProjects(t, svc, nil) // project.delete
	before := len(readWorkspaceOpsFile(t, dir))

	repaired, err := svc.RepairChatProjectBindings()
	if err != nil {
		t.Fatalf("RepairChatProjectBindings: %v", err)
	}
	if repaired != 0 {
		t.Fatalf("repaired = %d, want 0 for a deleted project", repaired)
	}
	if chats := svc.ChatList(); len(chats) != 1 || chats[0].ProjectID != "" {
		t.Fatalf("chats after the repair = %+v, want the chat ungrouped", chats)
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("the repair wrote %d ops", after-before)
	}
}

// TestRepairLeavesAGenuinelyUngroupedChat covers a chat that never had a
// project (the host-created "chat 1"): its history has no non-empty binding,
// so the repair must not invent one.
func TestRepairLeavesAGenuinelyUngroupedChat(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const chatID = "06ded7ac"
	writeLocalChats(t, svc, []Chat{{ID: chatID, Title: "chat 1"}})
	before := len(readWorkspaceOpsFile(t, dir))

	repaired, err := svc.RepairChatProjectBindings()
	if err != nil {
		t.Fatalf("RepairChatProjectBindings: %v", err)
	}
	if repaired != 0 {
		t.Fatalf("repaired = %d, want 0 for a chat with no history", repaired)
	}
	if chats := svc.ChatList(); len(chats) != 1 || chats[0].ProjectID != "" {
		t.Fatalf("chats after the repair = %+v, want the chat untouched", chats)
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("the repair wrote %d ops", after-before)
	}
}

// TestOpenLocalDocumentsRunsTheBindingRepair proves the startup wiring: a
// launch over the same document directory restores the binding before the
// UI reads the list.
func TestOpenLocalDocumentsRunsTheBindingRepair(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		projectID = "6af8fec1"
		chatID    = "9a1b401f"
	)
	seedWipedBinding(t, svc, projectID, chatID)
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	t.Setenv("JIJM_DOCS", dir)
	a := New("")
	if err := a.openLocalDocuments(); err != nil {
		t.Fatalf("openLocalDocuments: %v", err)
	}
	chats := a.localDocs.ChatList()
	if len(chats) != 1 || chats[0].ProjectID != projectID {
		t.Fatalf("chats after startup = %+v, want the project restored", chats)
	}
}
