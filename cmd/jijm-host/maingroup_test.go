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
	for _, project := range []core.Project{
		{
			ID: "91dd6eaf", Name: "Demo", Path: t.TempDir(),
			Bots: []core.Bot{
				{ID: "botA", ProjectID: "91dd6eaf", Name: "A", MemoryScope: core.BotMemoryScopeProject},
				{ID: "botB", ProjectID: "91dd6eaf", Name: "B", MemoryScope: core.BotMemoryScopeProject},
			},
		},
		{
			ID: "82cc5dbe", Name: "Other", Path: t.TempDir(),
			Bots: []core.Bot{
				{ID: "botA", ProjectID: "82cc5dbe", Name: "A", MemoryScope: core.BotMemoryScopeProject},
			},
		},
	} {
		if err := rt.docs.UpsertProject(project); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	return rt
}

func hostGroupService(t *testing.T, rt *hostRuntime, projectID string) *maingroup.Service {
	t.Helper()
	svc, err := rt.group.forProject(projectID)
	if err != nil {
		t.Fatalf("forProject(%s): %v", projectID, err)
	}
	return svc
}

func waitHostGroupItem(t *testing.T, rt *hostRuntime, projectID, id string, pred func(maingroup.Item) bool) maingroup.Item {
	t.Helper()
	svc := hostGroupService(t, rt, projectID)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if item, ok := svc.Item(id); ok && pred(item) {
			return item
		}
		time.Sleep(5 * time.Millisecond)
	}
	item, _ := svc.Item(id)
	t.Fatalf("group item %s/%s never matched; last=%+v", projectID, id, item)
	return maingroup.Item{}
}

func TestMainGroupHostKeepsProjectsIsolatedWithSameNamedBots(t *testing.T) {
	rt := hostGroupFixture(t)

	// The two projects use the same message id and the same Bot name. They are
	// separate feeds, so neither identity may collide or leak.
	for _, send := range []remote.MainGroupSendParams{
		{ProjectID: "91dd6eaf", ID: "shared", Text: "from project one", BotID: "botA"},
		{ProjectID: "82cc5dbe", ID: "shared", Text: "from project two", BotID: "botA"},
	} {
		res, err := rt.MainGroupSend("phone-1", send)
		if err != nil || !res.Accepted {
			t.Fatalf("send %+v = %+v, %v", send, res, err)
		}
	}
	one := waitHostGroupItem(t, rt, "91dd6eaf", "shared", func(item maingroup.Item) bool {
		return item.State == maingroup.StateQueued && item.ChatID != ""
	})
	two := waitHostGroupItem(t, rt, "82cc5dbe", "shared", func(item maingroup.Item) bool {
		return item.State == maingroup.StateQueued && item.ChatID != ""
	})
	if one.ChatID == two.ChatID {
		t.Fatalf("two projects delivered into one Bot chat: %q", one.ChatID)
	}
	if meta, ok := rt.docs.ChatMeta(one.ChatID); !ok || meta.ProjectID != "91dd6eaf" {
		t.Fatalf("project one Bot chat = %+v", meta)
	}
	if meta, ok := rt.docs.ChatMeta(two.ChatID); !ok || meta.ProjectID != "82cc5dbe" {
		t.Fatalf("project two Bot chat = %+v", meta)
	}

	// Unaddressed text belongs to the project that received it.
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ProjectID: "82cc5dbe", ID: "note", Text: "only project two",
	}); err != nil || !res.Accepted {
		t.Fatalf("plain project-two send = %+v, %v", res, err)
	}
	snapOne, err := rt.MainGroupSnapshot(remote.MainGroupSnapshotParams{ProjectID: "91dd6eaf"})
	if err != nil {
		t.Fatal(err)
	}
	snapTwo, err := rt.MainGroupSnapshot(remote.MainGroupSnapshotParams{ProjectID: "82cc5dbe"})
	if err != nil {
		t.Fatal(err)
	}
	if snapOne.ProjectID != "91dd6eaf" || len(snapOne.Entries) != 1 || snapOne.Entries[0].Text != "from project one" {
		t.Fatalf("project one snapshot = %+v", snapOne)
	}
	if snapTwo.ProjectID != "82cc5dbe" || len(snapTwo.Entries) != 2 ||
		snapTwo.Entries[0].Text != "from project two" || snapTwo.Entries[1].Text != "only project two" {
		t.Fatalf("project two snapshot = %+v", snapTwo)
	}
	if len(snapOne.Members) != 2 || len(snapTwo.Members) != 1 {
		t.Fatalf("members leaked across projects: one=%+v two=%+v", snapOne.Members, snapTwo.Members)
	}
	for _, member := range snapOne.Members {
		if member.ProjectID != "91dd6eaf" {
			t.Fatalf("project one member from another project: %+v", member)
		}
	}
	for _, member := range snapTwo.Members {
		if member.ProjectID != "82cc5dbe" {
			t.Fatalf("project two member from another project: %+v", member)
		}
	}

	// A message that exists only in project two cannot be remembered through
	// project one.
	if res, _ := rt.MainGroupRemember("phone-1", remote.MainGroupRememberParams{
		ProjectID: "91dd6eaf", ID: "note", Scope: "project",
	}); res.Accepted || res.Error == nil || res.Error.Code != "unknown_message" {
		t.Fatalf("cross-project remember = %+v", res)
	}
	// A project id is mandatory even for a plain message.
	if res, _ := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{ID: "bare", Text: "no project"}); res.Accepted || res.Error == nil || res.Error.Code != "bad_request" {
		t.Fatalf("send without project = %+v", res)
	}
}

func TestMainGroupHostMemoryFailureBlocksOnlyThatProject(t *testing.T) {
	rt := hostGroupFixture(t)
	root, err := core.BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(root) })

	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ProjectID: "91dd6eaf", ID: "m1", Text: "remember one", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("send m1 = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "91dd6eaf", "m1", func(item maingroup.Item) bool { return item.ChatID != "" })
	if res, err := rt.MainGroupRemember("phone-1", remote.MainGroupRememberParams{
		ProjectID: "91dd6eaf", ID: "m1", Scope: "project",
	}); err != nil || !res.Accepted {
		t.Fatalf("remember m1 = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "91dd6eaf", "m1", func(item maingroup.Item) bool {
		return item.MemoryState == maingroup.MemoryFailed
	})
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ProjectID: "91dd6eaf", ID: "m2", Text: "blocked task", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("send m2 = %+v, %v", res, err)
	}
	blocked := waitHostGroupItem(t, rt, "91dd6eaf", "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateError
	})
	if len(blocked.Requires) != 1 || blocked.Requires[0] != "m1" {
		t.Fatalf("blocked task requires = %v", blocked.Requires)
	}

	// The other project's Bot runs through the same outage.
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ProjectID: "82cc5dbe", ID: "m2", Text: "independent task", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("project-two send = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "82cc5dbe", "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateQueued
	})

	// Fixing the store and replaying the blocked id retries only project one.
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ProjectID: "91dd6eaf", ID: "m2", Text: "blocked task", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("replay m2 = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "91dd6eaf", "m1", func(item maingroup.Item) bool {
		return item.MemoryState == maingroup.MemoryCommitted
	})
	waitHostGroupItem(t, rt, "91dd6eaf", "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateQueued
	})
}

func TestMainGroupHostSendSnapshotAndReplay(t *testing.T) {
	rt := hostGroupFixture(t)

	res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{ProjectID: "91dd6eaf", ID: "m1", Text: "hello all"})
	if err != nil || !res.Accepted {
		t.Fatalf("plain send = %+v, %v", res, err)
	}
	targeted := remote.MainGroupSendParams{ID: "m2", Text: "do it", ProjectID: "91dd6eaf", BotID: "botA"}
	res, err = rt.MainGroupSend("phone-1", targeted)
	if err != nil || !res.Accepted {
		t.Fatalf("targeted send = %+v, %v", res, err)
	}
	item := waitHostGroupItem(t, rt, "91dd6eaf", "m2", func(item maingroup.Item) bool {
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
	waitHostGroupItem(t, rt, "91dd6eaf", "m3", func(item maingroup.Item) bool { return item.State == maingroup.StateQueued })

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

	snapshot, err := rt.MainGroupSnapshot(remote.MainGroupSnapshotParams{ProjectID: "91dd6eaf"})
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
	waitHostGroupItem(t, rt, "91dd6eaf", "m1", func(item maingroup.Item) bool { return item.ChatID != "" })
	if res, err := rt.MainGroupRemember("phone-1", remote.MainGroupRememberParams{ProjectID: "91dd6eaf", ID: "m1", Scope: "project"}); err != nil || !res.Accepted {
		t.Fatalf("remember m1 = %+v, %v", res, err)
	}
	waitHostGroupItem(t, rt, "91dd6eaf", "m1", func(item maingroup.Item) bool { return item.MemoryState == maingroup.MemoryFailed })

	// A later task to the same Bot sees the durable failed prerequisite.
	if res, err := rt.MainGroupSend("phone-1", remote.MainGroupSendParams{
		ID: "m2", Text: "now implement it", ProjectID: "91dd6eaf", BotID: "botA",
	}); err != nil || !res.Accepted {
		t.Fatalf("send m2 = %+v, %v", res, err)
	}
	blocked := waitHostGroupItem(t, rt, "91dd6eaf", "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateError
	})
	if len(blocked.Requires) != 1 || blocked.Requires[0] != "m1" {
		t.Fatalf("m2 requires = %v", blocked.Requires)
	}
	// An invalid scope is refused, not silently widened.
	if res, _ := rt.MainGroupRemember("phone-1", remote.MainGroupRememberParams{ProjectID: "91dd6eaf", ID: "m1", Scope: "global"}); res.Accepted || res.Error == nil || res.Error.Code != "invalid_scope" {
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
	waitHostGroupItem(t, rt, "91dd6eaf", "m1", func(item maingroup.Item) bool { return item.MemoryState == maingroup.MemoryCommitted })
	recovered := waitHostGroupItem(t, rt, "91dd6eaf", "m2", func(item maingroup.Item) bool {
		return item.State == maingroup.StateQueued
	})
	if len(recovered.MemoryIDs) != 1 || strings.TrimSpace(recovered.MemoryIDs[0]) == "" {
		t.Fatalf("m2 memory refs = %v", recovered.MemoryIDs)
	}

	// Another device cannot attach a memory write to this device's message.
	if res, _ := rt.MainGroupRemember("phone-2", remote.MainGroupRememberParams{ProjectID: "91dd6eaf", ID: "m1", Scope: "project"}); res.Accepted || res.Error == nil || res.Error.Code != "conflict" {
		t.Fatalf("cross-device remember = %+v", res)
	}
}
