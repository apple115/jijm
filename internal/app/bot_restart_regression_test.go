package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/doc"
)

// TestBotNameSurvivesCloseCompactAndReopen is the regression for the restart
// that reset every bot name to "Bot": a renamed bot must read back by name
// after a graceful close, after a compaction, and after both in sequence.
func TestBotNameSurvivesCloseCompactAndReopen(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	const projectID = "1862dd32"

	svc := mustOpenLocalDocs(t, dir)
	if _, err := SaveProjects(ctx, svc, []Project{{
		ID: projectID, Name: "jijm", Path: dir, Created: 1762764000,
	}}, 0, nil); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}
	bot, created, err := EnsureProjectBot(ctx, svc, projectID, time.Unix(1762764100, 0))
	if err != nil || !created {
		t.Fatalf("EnsureProjectBot: created=%v err=%v", created, err)
	}
	bot.Name = "jijm迭代"
	if _, err := UpdateBot(ctx, svc, bot); err != nil {
		t.Fatalf("UpdateProjectBot: %v", err)
	}
	if got := botName(t, svc, projectID); got != "jijm迭代" {
		t.Fatalf("live bot name = %q, want jijm迭代", got)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Graceful quit, then a plain reopen.
	reopened := mustOpenLocalDocs(t, dir)
	if got := botName(t, reopened, projectID); got != "jijm迭代" {
		t.Fatalf("after close/reopen bot name = %q, want jijm迭代", got)
	}
	// Compaction writes the snapshot as the only copy of the applied ops.
	compactLocalDocForTest(t, reopened, "workspace")
	if err := reopened.Close(); err != nil {
		t.Fatalf("Close after compaction: %v", err)
	}
	afterCompact := mustOpenLocalDocs(t, dir)
	if got := botName(t, afterCompact, projectID); got != "jijm迭代" {
		t.Fatalf("after compaction bot name = %q, want jijm迭代", got)
	}
}

// botName reads one project's primary bot name from the live projection.
func botName(t *testing.T, svc *localDocsService, projectID string) string {
	t.Helper()
	bot, ok, err := svc.ProjectBot(projectID)
	if err != nil {
		t.Fatalf("ProjectBot(%s): %v", projectID, err)
	}
	if !ok {
		t.Fatalf("project %s has no primary bot", projectID)
	}
	return bot.Name
}

// TestSyncImportKeepsBotsFromOlderPeer is the regression for the restart that
// reset every bot name to "Bot". A peer replica that predates the bots field
// (the iOS doc core, or a host on an older build) keeps each field stamp in
// its snapshot but cannot carry the bot values, so its snapshot re-encodes
// the row with `fields.bots` set and no `bots` array. Importing that snapshot
// must not replace the local names with the peer's zeros: the stamps say the
// local values are current.
func TestSyncImportKeepsBotsFromOlderPeer(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	ctx := context.Background()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	// B's own startup host row must reach A first, or A's snapshot would not
	// cover B and the import would be refused as stale.
	bOps, complete := mustSyncOpsSince(t, b, "workspace", doc.VV{})
	if !complete {
		t.Fatal("B's own workspace ops were reported incomplete")
	}
	mustSyncApply(t, a, "workspace", bOps)

	const projectID = "1862dd32"
	if _, err := SaveProjects(ctx, a, []Project{{
		ID: projectID, Name: "jijm", Path: "/tmp/jijm", Created: 1762764000,
	}}, 0, nil); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}
	bot, created, err := EnsureProjectBot(ctx, a, projectID, time.Unix(1762764100, 0))
	if err != nil || !created {
		t.Fatalf("EnsureProjectBot: created=%v err=%v", created, err)
	}
	bot.Name = "jijm迭代"
	if _, err := UpdateBot(ctx, a, bot); err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}

	// First sync: B adopts A's complete, current-format state.
	snap, _ := mustSyncSnapshot(t, a, "workspace")
	mustSyncImportSnapshot(t, b, "workspace", snap)
	if got := botName(t, b, projectID); got != "jijm迭代" {
		t.Fatalf("after the first sync B has bot name %q, want jijm迭代", got)
	}

	// The older peer re-encodes the same document without the values its
	// schema cannot represent.
	lossy := dropUnsupportedBots(t, snap)
	mustSyncImportSnapshot(t, b, "workspace", lossy)
	if got := botName(t, b, projectID); got != "jijm迭代" {
		t.Fatalf("importing an older peer's snapshot reset the bot name to %q, want jijm迭代", got)
	}

	// The name must also survive the close that follows the import.
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := botName(t, mustOpenLocalDocs(t, dirB), projectID); got != "jijm迭代" {
		t.Fatalf("after close/reopen bot name = %q, want jijm迭代", got)
	}
}

// TestEnsureProjectBotKeepsStoredName is the startup rule: a project that
// already has a primary bot keeps it, with no project.upsert written, even
// after a close and reopen. This is the path that fired when the board opened
// on launch; it must never replace a stored record.
func TestEnsureProjectBotKeepsStoredName(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	const projectID = "6af8fec1"

	svc := mustOpenLocalDocs(t, dir)
	if _, err := SaveProjects(ctx, svc, []Project{{
		ID: projectID, Name: "Work", Path: dir, Created: 1762764000,
	}}, 0, nil); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}
	bot, created, err := EnsureProjectBot(ctx, svc, projectID, time.Unix(1762764100, 0))
	if err != nil || !created {
		t.Fatalf("EnsureProjectBot: created=%v err=%v", created, err)
	}
	bot.Name = "努力工作"
	if _, err := UpdateBot(ctx, svc, bot); err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	before := countProjectUpserts(readWorkspaceOpsFile(t, dir))
	got, created, err := EnsureProjectBot(ctx, reopened, projectID, time.Now())
	if err != nil {
		t.Fatalf("EnsureProjectBot after reopen: %v", err)
	}
	if created {
		t.Fatal("the startup ensure created a second record for a project that already had one")
	}
	if got.Name != "努力工作" {
		t.Fatalf("startup bot name = %q, want 努力工作", got.Name)
	}
	if after := countProjectUpserts(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("startup wrote %d project.upsert op(s) for a project with a bot", after-before)
	}
}

func countProjectUpserts(ops []doc.Op) int {
	n := 0
	for _, op := range ops {
		if op.Type == "project.upsert" {
			n++
		}
	}
	return n
}

// TestRenameKeepsLegacyBotWithEmptyProjectID covers the record shape an older
// client wrote: the bots entry carries the bot id but an empty project_id. A
// rename after a compacted-snapshot reload must match it by key, keep the new
// name, and never write the default record.
func TestRenameKeepsLegacyBotWithEmptyProjectID(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	svc := mustOpenLocalDocs(t, dir)

	const projectID = "dc723f0d"
	const legacyDevice = "00112233aabbccdd"
	row := `{"id":"` + projectID + `","name":"juzi","path":"/tmp/juzi",` +
		`"host_id":"` + legacyDevice + `","created_at":1762764000000,` +
		`"bots":[{"id":"` + projectID + `","project_id":"","name":"juzi","created":1762764100}]}`
	op, err := doc.NewOp("workspace", legacyDevice, 1, doc.HLC{MS: 1762764000000}, "project.upsert", json.RawMessage(row))
	if err != nil {
		t.Fatalf("NewOp: %v", err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}
	compactLocalDocForTest(t, svc, "workspace")
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	stored, ok, err := reopened.ProjectBot(projectID)
	if err != nil || !ok {
		t.Fatalf("ProjectBot after reload: ok=%v err=%v", ok, err)
	}
	stored.Name = "juzi大师"
	renamed, err := UpdateBot(ctx, reopened, stored)
	if err != nil {
		t.Fatalf("UpdateBot on legacy record: %v", err)
	}
	if renamed.Name != "juzi大师" {
		t.Fatalf("renamed bot = %+v, want name juzi大师", renamed)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("Close after rename: %v", err)
	}
	again := mustOpenLocalDocs(t, dir)
	if got := botName(t, again, projectID); got != "juzi大师" {
		t.Fatalf("after rename and reopen bot name = %q, want juzi大师", got)
	}
}

// dropUnsupportedBots rewrites a workspace snapshot the way a replica whose
// schema has no bots field does: the row's field stamps stay, the bot values
// are gone.
func dropUnsupportedBots(t *testing.T, snapshot json.RawMessage) json.RawMessage {
	t.Helper()
	var docValue map[string]any
	if err := json.Unmarshal(snapshot, &docValue); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	projects, ok := docValue["projects"].(map[string]any)
	if !ok {
		t.Fatalf("snapshot has no projects: %s", snapshot)
	}
	for _, row := range projects {
		project, ok := row.(map[string]any)
		if !ok {
			continue
		}
		delete(project, "bots")
		delete(project, "bot")
	}
	data, err := json.Marshal(docValue)
	if err != nil {
		t.Fatalf("re-encode snapshot: %v", err)
	}
	return data
}
