package app

import (
	"context"
	"testing"

	"jijm/internal/doc"
)

// TestRepairLostBotNames covers the one-time recovery: only a primary bot
// that still carries the exact reset signature is renamed, the repair is an
// ordinary project.upsert through the app's write path, and a second run (or
// the next startup) changes nothing.
func TestRepairLostBotNames(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	svc := mustOpenLocalDocs(t, dir)

	reset := func(projectID string) Project {
		return Project{
			ID: projectID, Name: "p-" + projectID, Path: "/tmp/" + projectID, Created: 1762764000,
			Bots: []Bot{{
				ID: projectID, ProjectID: projectID, Name: BotDefaultName,
				MemoryScope: BotMemoryScopeProject, ProactiveLevel: BotProactiveQuiet,
				Created: lostBotDefaultCreated,
			}},
		}
	}
	kept := Project{
		ID: "cea6ac29", Name: "kept", Path: "/tmp/kept", Created: 1762764001,
		Bots: []Bot{{
			ID: "cea6ac29", ProjectID: "cea6ac29", Name: "Bot",
			MemoryScope: BotMemoryScopeProject, ProactiveLevel: BotProactiveQuiet,
			// A different creation second: not the 18:16 reset batch.
			Created: 1762764100,
		}},
	}
	named := Project{
		ID: "b2b46984", Name: "named", Path: "/tmp/named", Created: 1762764002,
		Bots: []Bot{{
			ID: "b2b46984", ProjectID: "b2b46984", Name: "ShareCursor Bot",
			MemoryScope: BotMemoryScopeProject, ProactiveLevel: BotProactiveQuiet,
			Created: lostBotDefaultCreated,
		}},
	}
	if _, err := SaveProjects(ctx, svc, []Project{reset("1862dd32"), reset("6af8fec1"), reset("dc723f0d"), kept, named}, 0, nil); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}

	before := countProjectUpserts(readWorkspaceOpsFile(t, dir))
	repaired, err := svc.repairLostBotNames()
	if err != nil {
		t.Fatalf("repairLostBotNames: %v", err)
	}
	if repaired != 3 {
		t.Fatalf("repaired %d records, want 3", repaired)
	}
	if after := countProjectUpserts(readWorkspaceOpsFile(t, dir)); after-before != 3 {
		t.Fatalf("repair wrote %d project.upsert op(s), want 3", after-before)
	}
	want := map[string]string{
		"1862dd32": "jijm迭代",
		"6af8fec1": "努力工作",
		"dc723f0d": "juzi大师",
		"cea6ac29": "Bot",
		"b2b46984": "ShareCursor Bot",
	}
	for id, name := range want {
		if got := botName(t, svc, id); got != name {
			t.Fatalf("project %s bot name = %q, want %q", id, got, name)
		}
	}

	// Idempotent: a second call and the next startup write nothing.
	before = countProjectUpserts(readWorkspaceOpsFile(t, dir))
	if repaired, err := svc.repairLostBotNames(); err != nil || repaired != 0 {
		t.Fatalf("second repair: repaired=%d err=%v, want 0, nil", repaired, err)
	}
	if after := countProjectUpserts(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("second repair wrote %d op(s)", after-before)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	if after := countProjectUpserts(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("startup repair wrote %d op(s) after the names were restored", after-before)
	}
	if got := botName(t, reopened, "1862dd32"); got != "jijm迭代" {
		t.Fatalf("after reopen bot name = %q, want jijm迭代", got)
	}

	// The repair is an ordinary op: a fresh replica converges to the names.
	dirB := t.TempDir()
	seedSyncWorkspaceID(t, dirB, reopened.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)
	// B's own startup host row must reach the source before its snapshot can
	// cover B.
	bOps, complete := mustSyncOpsSince(t, b, "workspace", doc.VV{})
	if !complete {
		t.Fatal("B's own workspace ops were reported incomplete")
	}
	mustSyncApply(t, reopened, "workspace", bOps)
	ops, complete := mustSyncOpsSince(t, reopened, "workspace", doc.VV{})
	if !complete {
		t.Fatal("workspace ops reported incomplete")
	}
	mustSyncApply(t, b, "workspace", ops)
	snap, _ := mustSyncSnapshot(t, reopened, "workspace")
	mustSyncImportSnapshot(t, b, "workspace", snap)
	if got := botName(t, b, "6af8fec1"); got != "努力工作" {
		t.Fatalf("replica bot name = %q, want 努力工作", got)
	}
}
