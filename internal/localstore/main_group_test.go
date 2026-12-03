package localstore

import (
	"testing"
	"time"

	"jijm/internal/core"
)

func TestMainGroupIsNeverAChatExecCandidate(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	groupID := svc.MainGroupChatID("p1")
	if !IsMainGroupChatID(groupID) {
		t.Fatalf("group id %q is not recognized", groupID)
	}
	// A synced peer row would normally be an executor candidate; the feed
	// prefix must exclude it before any claim.
	if err := svc.AppendChatOp(groupID, "item.add", chatItemAdd{
		ID: "g1", Kind: "user", Author: "peer", CreatedMS: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.AppendChatOp(groupID, "item.text", chatTextChunk{
		ID: "g1", Device: "peer", Seq: 1, Text: "a feed message",
	}); err != nil {
		t.Fatal(err)
	}
	if candidates, bound, err := svc.ChatExecCandidates(groupID); err != nil || bound || len(candidates) != 0 {
		t.Fatalf("ChatExecCandidates(group) = %v, %v, %v", candidates, bound, err)
	}
	if _, _, ok, err := svc.ClaimChatExec(groupID, "g1", 0); err != nil || ok {
		t.Fatalf("ClaimChatExec(group) ok=%v err=%v", ok, err)
	}
	for _, id := range svc.ExecChatIDs() {
		if id == groupID {
			t.Fatalf("ExecChatIDs listed the main group: %v", svc.ExecChatIDs())
		}
	}
	if candidates, err := svc.StartupChatExecScan(); err != nil {
		t.Fatal(err)
	} else {
		for _, id := range candidates {
			if id == groupID {
				t.Fatalf("StartupChatExecScan adopted the main group: %v", candidates)
			}
		}
	}
	// The scan must also leave the feed row alone, not rewrite it interrupted.
	chat, err := svc.ChatDoc(groupID)
	if err != nil {
		t.Fatal(err)
	}
	if item := chat.Items["g1"]; item == nil || item.Exec != nil {
		t.Fatalf("feed row was touched by the executor: %+v", item)
	}
}

func TestMainGroupRowsAndDeliveryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	rowID, created, err := svc.AppendMainGroupRow("p1", "m1", "user", "hello", map[string]any{
		"main_state": "pending",
		"main_target": map[string]any{
			"project_id": "p1", "bot_id": "botA", "bot_name": "A",
		},
	})
	if err != nil || !created || rowID != "m1" {
		t.Fatalf("AppendMainGroupRow = %q %v %v", rowID, created, err)
	}
	if _, created, err := svc.AppendMainGroupRow("p1", "m1", "user", "hello", map[string]any{"main_state": "queued"}); err != nil || created {
		t.Fatalf("replay created a second row: created=%v err=%v", created, err)
	}
	rows, err := svc.MainGroupRows("p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Text != "hello" || rows[0].Fields["main_state"] != "queued" {
		t.Fatalf("rows = %+v", rows)
	}

	// A delivered prompt lands in the Bot chat under the synthetic author, so
	// the ordinary executor owns it.
	if err := svc.CreateChatRow(core.Chat{ID: "botchat", Title: "Bot", Role: "bot",
		ProjectID: "p1", BotID: "botA", Created: time.Now().Unix()}); err != nil {
		t.Fatal(err)
	}
	created, err = svc.AppendMainGroupDelivery("botchat", "mg-m1", "prompt", map[string]any{
		"main_group_message_id": "m1",
	})
	if err != nil || !created {
		t.Fatalf("AppendMainGroupDelivery created=%v err=%v", created, err)
	}
	if created, err := svc.AppendMainGroupDelivery("botchat", "mg-m1", "prompt", nil); err != nil || created {
		t.Fatalf("delivery replay duplicated the row: created=%v err=%v", created, err)
	}
	if _, err := svc.AppendMainGroupDelivery("botchat", "mg-m2", "second", nil); err != nil {
		t.Fatal(err)
	}
	chat, err := svc.ChatDoc("botchat")
	if err != nil {
		t.Fatal(err)
	}
	if item := chat.Items["mg-m1"]; item == nil || item.Author != MainGroupDeliveryAuthor {
		t.Fatalf("delivery row = %+v", item)
	}
	candidates, bound, err := svc.ChatExecCandidates("botchat")
	if err != nil || !bound {
		t.Fatalf("ChatExecCandidates(botchat) bound=%v err=%v", bound, err)
	}
	if len(candidates) != 2 || candidates[0].ItemID != "mg-m1" || candidates[0].Text != "prompt" ||
		candidates[1].ItemID != "mg-m2" {
		t.Fatalf("candidates = %+v", candidates)
	}
	if _, _, ok, err := svc.ClaimChatExec("botchat", "mg-m1", 0); err != nil || !ok {
		t.Fatalf("ClaimChatExec ok=%v err=%v", ok, err)
	}

	_ = svc.Close()
	reopened, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	rows, err = reopened.MainGroupRows("p1")
	if err != nil || len(rows) != 1 || rows[0].ID != "m1" {
		t.Fatalf("reopened rows = %+v, %v", rows, err)
	}
	chat, err = reopened.ChatDoc("botchat")
	if err != nil {
		t.Fatal(err)
	}
	if item := chat.Items["mg-m1"]; item == nil || item.Author != MainGroupDeliveryAuthor {
		t.Fatalf("reopened delivery row = %+v", item)
	}
}

func TestMainGroupRowFieldsReachTheDoc(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if _, _, err := svc.AppendMainGroupRow("p1", "m1", "user", "hello", map[string]any{
		"main_state": "pending",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateMainGroupRow("p1", "m1", map[string]any{
		"main_state": "error",
		"main_error": "boom",
	}); err != nil {
		t.Fatal(err)
	}
	fields, ok, err := svc.ChatItemFields(svc.MainGroupChatID("p1"), "m1")
	if err != nil || !ok {
		t.Fatalf("ChatItemFields ok=%v err=%v", ok, err)
	}
	if fields["main_state"] != "error" || fields["main_error"] != "boom" {
		t.Fatalf("fields = %+v", fields)
	}
	if err := svc.UpdateMainGroupRow("p1", "missing", map[string]any{"main_state": "error"}); err == nil {
		t.Fatal("updating a missing group row succeeded")
	}
}

// The group document is a chat document for storage purposes; keep its
// explicit document id out of the executor's startup list even when it has
// the same shape as one.
func TestMainGroupDocIDIsStablePerProject(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if got, want := svc.MainGroupChatID("p1"), MainGroupChatID(svc.WorkspaceID(), "p1"); got != want {
		t.Fatalf("group id = %q, want %q", got, want)
	}
	if svc.MainGroupChatID("p1") == svc.MainGroupChatID("p2") {
		t.Fatal("two projects share one feed document")
	}
	if svc.LegacyMainGroupChatID() == svc.MainGroupChatID("p1") {
		t.Fatal("a project feed reused the legacy workspace document")
	}
	// The same row id in two projects is two independent rows.
	if _, _, err := svc.AppendMainGroupRow("p1", "same", "user", "project one", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.AppendMainGroupRow("p2", "same", "user", "project two", nil); err != nil {
		t.Fatal(err)
	}
	rowsOne, err := svc.MainGroupRows("p1")
	if err != nil || len(rowsOne) != 1 || rowsOne[0].Text != "project one" {
		t.Fatalf("project one rows = %+v, %v", rowsOne, err)
	}
	rowsTwo, err := svc.MainGroupRows("p2")
	if err != nil || len(rowsTwo) != 1 || rowsTwo[0].Text != "project two" {
		t.Fatalf("project two rows = %+v, %v", rowsTwo, err)
	}
	if !IsMainGroupChatID(svc.MainGroupChatID("p1")) || !IsMainGroupChatID(svc.LegacyMainGroupChatID()) ||
		IsMainGroupChatID("abcdef1234567890") {
		t.Fatal("main group id predicate is wrong")
	}
}
