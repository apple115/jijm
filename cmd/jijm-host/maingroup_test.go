package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/maingroup"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

func hostGroupFixture(t *testing.T) *hostRuntime {
	t.Helper()
	_, mobile := tempHostPaths(t)
	writeMobileFile(t, mobile, false, 0)
	ctx, cancel := context.WithCancel(context.Background())
	rt, _, err := startHostRuntime(ctx, io.Discard)
	if err != nil {
		cancel()
		t.Fatalf("startHostRuntime: %v", err)
	}
	t.Cleanup(func() {
		rt.stop()
		cancel()
	})
	// The delivery row is what this test inspects; the model executor is not
	// part of the host API contract and would spawn a real sidecar.
	rt.ChatRuntime.Stop()
	rt.ChatRuntime = mobilehost.NewChatRuntime(mobilehost.SessionConfig{})
	project := core.Project{
		ID: "91dd6eaf", Name: "Demo", Path: t.TempDir(),
		Bots: []core.Bot{
			{ID: "botA", ProjectID: "91dd6eaf", Name: "A", MemoryScope: core.BotMemoryScopeProject},
			{ID: "botB", ProjectID: "91dd6eaf", Name: "B", MemoryScope: core.BotMemoryScopeProject},
		},
	}
	if err := rt.docs.UpsertProject(project); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	return rt
}

func waitHostGroupItem(t *testing.T, rt *hostRuntime, id string, pred func(maingroup.Item) bool) maingroup.Item {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if item, ok := rt.group.Item(id); ok && pred(item) {
			return item
		}
		time.Sleep(5 * time.Millisecond)
	}
	item, _ := rt.group.Item(id)
	t.Fatalf("group item %s never matched; last=%+v", id, item)
	return maingroup.Item{}
}

func TestMainGroupHostSendSnapshotAndReplay(t *testing.T) {
	rt := hostGroupFixture(t)

	res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{ID: "m1", Text: "hello all"})
	if err != nil || !res.Accepted {
		t.Fatalf("plain send = %+v, %v", res, err)
	}
	targeted := remote.MainGroupSendParams{ID: "m2", Text: "do it", ProjectID: "91dd6eaf", BotID: "botA"}
	res, err = rt.MainGroupSend("phone-1", targeted)
	if err != nil || !res.Accepted {
		t.Fatalf("targeted send = %+v, %v", res, err)
	}
	item := waitHostGroupItem(t, rt, "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateQueued && item.ChatID != ""
	})
	if item.RowID != "mg-m2" {
		t.Fatalf("row id = %q", item.RowID)
	}
	chat, err := rt.docs.ChatDoc(item.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	row := chat.Items["mg-m2"]
	if row == nil || row.Author != "maingroup-delivery" {
		t.Fatalf("delivery row = %+v", row)
	}
	fields, found, err := rt.docs.ChatItemFields(item.ChatID, "mg-m2")
	if err != nil || !found {
		t.Fatalf("delivery fields: %v %v", found, err)
	}
	if got, _ := fields["main_group_message_id"].(string); got != "m2" {
		t.Fatalf("delivery source = %q", got)
	}

	// A second message to the same Bot is accepted while the first is still
	// queued; each row keeps its own id and target.
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ID: "m3", Text: "second task", ProjectID: "91dd6eaf", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("second send = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "m3", func(item maingroup.Item) bool { return item.State == maingroup.StateQueued })

	// Replaying the exact id and payload is accepted and appends nothing.
	if res, err := rt.MainGroupSend("phone-1", targeted); err != nil || !res.Accepted {
		t.Fatalf("replay = %+v, %v", res, err)
	}
	// Reusing the id with another body or target is refused.
	if res, _ := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{ID: "m2", Text: "other", ProjectID: "91dd6eaf", BotID: "botA"}); res.Accepted || res.Error == nil || res.Error.Code != "conflict" {
		t.Fatalf("mismatched replay = %+v", res)
	}
	// Unknown target membership is refused before the feed changes.
	if res, _ := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{ID: "m4", Text: "x", ProjectID: "91dd6eaf", BotID: "ghost"}); res.Accepted || res.Error == nil || res.Error.Code != "unknown_bot" {
		t.Fatalf("unknown bot = %+v", res)
	}

	snapshot, err := rt.MainGroupSnapshot(remote.MainGroupSnapshotParams{})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.WorkspaceID != rt.docs.WorkspaceID() {
		t.Fatalf("snapshot workspace = %q", snapshot.WorkspaceID)
	}
	if len(snapshot.Entries) != 3 {
		t.Fatalf("entries = %d, want 3: %+v", len(snapshot.Entries), snapshot.Entries)
	}
	if got := snapshot.Entries[0]; got.ID != "m1" || got.Text != "hello all" || got.Kind != "user" {
		t.Fatalf("first entry = %+v", got)
	}
	if got := snapshot.Entries[1]; got.ProjectID != "91dd6eaf" || got.BotID != "botA" || got.BotName != "A" || got.State == "" {
		t.Fatalf("targeted entry = %+v", got)
	}
	if len(snapshot.Members) != 2 {
		t.Fatalf("members = %+v, want two", snapshot.Members)
	}
}

func TestMainGroupHostMemoryFailureBlocksThenRecoversOnReplay(t *testing.T) {
	rt := hostGroupFixture(t)
	root, err := core.BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	// A regular file at the memory root makes the store fail without touching
	// any real user data.
	if err := os.WriteFile(root, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(root) })

	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ID: "m1", Text: "remember the API freeze", ProjectID: "91dd6eaf", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("send m1 = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "m1", func(item maingroup.Item) bool { return item.ChatID != "" })
	if res, err := rt.MainGroupRemember("phone-1", remote.MainGroupRememberParams{ID: "m1", Scope: "project"}); err != nil || !res.Accepted {
		t.Fatalf("remember m1 = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "m1", func(item maingroup.Item) bool { return item.MemoryState == maingroup.MemoryFailed })

	// A later task to the same Bot sees the durable failed prerequisite.
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ID: "m2", Text: "now implement it", ProjectID: "91dd6eaf", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("send m2 = %+v, %v", res, err)
	}
	blocked := waitHostGroupItem(t, rt, "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateError
	})
	if len(blocked.Requires) != 1 || blocked.Requires[0] != "m1" {
		t.Fatalf("m2 requires = %v", blocked.Requires)
	}
	// An invalid scope is refused, not silently widened.
	if res, _ := rt.MainGroupRemember("phone-1", remote.MainGroupRememberParams{ID: "m1", Scope: "global"}); res.Accepted || res.Error == nil || res.Error.Code != "invalid_scope" {
		t.Fatalf("global scope on a project Bot = %+v", res)
	}

	// Restoring the store and replaying m2 retries the prerequisite first.
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ID: "m2", Text: "now implement it", ProjectID: "91dd6eaf", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("replay m2 = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "m1", func(item maingroup.Item) bool { return item.MemoryState == maingroup.MemoryCommitted })
	recovered := waitHostGroupItem(t, rt, "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateQueued
	})
	if len(recovered.MemoryIDs) != 1 || strings.TrimSpace(recovered.MemoryIDs[0]) == "" {
		t.Fatalf("m2 memory refs = %v", recovered.MemoryIDs)
	}

	// Another device cannot attach a memory write to this device's message.
	if res, _ := rt.MainGroupRemember("phone-2", remote.MainGroupRememberParams{ID: "m1", Scope: "project"}); res.Accepted || res.Error == nil || res.Error.Code != "conflict" {
		t.Fatalf("cross-device remember = %+v", res)
	}
}
