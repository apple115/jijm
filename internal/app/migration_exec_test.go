package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/doc"
	"jijm/internal/migrate"
)

// migratedFixture is a real document service that imported one legacy
// project/chat/transcript, plus an App whose executor scans it.
type migratedFixture struct {
	app    *App
	svc    *localDocsService
	chatID string
	orch   *fakeOrch
	ui     *testUILoop
}

// newMigratedFixture runs the production migration builder over a two-message
// transcript and imports the ops into a local document service. Nothing here
// fakes the document layer: the fixture exists to prove what the executor does
// with genuinely migrated history.
func newMigratedFixture(t *testing.T) *migratedFixture {
	t.Helper()

	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := strings.Join([]string{
		`{"type":"user","uuid":"um1","timestamp":"2026-11-04T08:22:56Z","message":{"role":"user","content":"old question"}}`,
		`{"type":"assistant","uuid":"am1","timestamp":"2026-11-04T08:22:57Z","message":{"role":"assistant","content":[{"type":"text","text":"old answer"}]}}`,
		`{"type":"user","uuid":"um2","timestamp":"2026-11-04T08:22:58Z","message":{"role":"user","content":"second question"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	a, svc, _, _ := newChatDocsHarness(t)
	const chatID = "c-migrated"
	res, err := migrate.Build(migrate.Input{
		WorkspaceID:    svc.WorkspaceID(),
		DeviceID:       svc.DeviceID(),
		LegacyDeviceID: legacyMigrationDeviceFor(svc.DeviceID()),
		NowMS:          time.Now().UnixMilli(),
		Projects: []migrate.Project{{
			ID: "p-legacy", Name: "legacy", Machine: "old-studio", Path: "/legacy", Created: 1760000000,
		}},
		Chats: []migrate.Chat{{
			ID: chatID, Title: "migrated", SessionID: "sess-migrated",
			ProjectID: "p-legacy", Created: 1760000100, Updated: 1760000200000,
		}},
		TranscriptPath: map[string]string{chatID: path},
	})
	if err != nil {
		t.Fatalf("migrate.Build: %v", err)
	}
	if err := svc.ImportWorkspaceOps(res.WorkspaceOps); err != nil {
		t.Fatalf("import workspace: %v", err)
	}
	if err := svc.ImportChatOps(chatID, res.ChatOps[chatID]); err != nil {
		t.Fatalf("import chat: %v", err)
	}

	orch := &fakeOrch{turns: make(chan string, 8)}
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		return orch, nil
	}
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	a.runCtx = context.Background()
	a.installChatExecutor(svc)
	// The install submits the open-time scan; running one callback afterwards
	// proves that scan already ran.
	ui.do(t, func() {})
	return &migratedFixture{app: a, svc: svc, chatID: chatID, orch: orch, ui: ui}
}

// TestMigratedHistoryDoesNotExecute covers the upgrade hazard (spec 8.4/9):
// the executor runs user items another device authored, and imported user
// history must not look like a remote queue. Before the fix the imported user
// rows carried the migration op author, so the host replayed the whole history
// as fresh turns on open and synced the assistant replies back to the phone.
func TestMigratedHistoryDoesNotExecute(t *testing.T) {
	f := newMigratedFixture(t)

	candidates, bound, err := f.svc.chatExecCandidates(f.chatID)
	if err != nil || !bound {
		t.Fatalf("chatExecCandidates: bound=%v err=%v", bound, err)
	}
	if len(candidates) != 0 {
		t.Fatalf("imported history produced %d executor candidates: %+v", len(candidates), candidates)
	}
	expectNoTurn(t, f.orch)
}

// TestRemoteAuthoredRowStillExecutesAfterMigration proves the fix narrows the
// author rule rather than weakening the executor: an item a paired device
// authored is still a queued turn on the bound host.
func TestRemoteAuthoredRowStillExecutesAfterMigration(t *testing.T) {
	f := newMigratedFixture(t)

	const remoteDevice = "aaaaaaaaaaaaaaaa"
	const itemID = "fedcba9876543210"
	now := time.Now().UnixMilli()
	add, err := doc.NewOp("chat-"+f.chatID, remoteDevice, 1, doc.HLC{MS: now}, "item.add", map[string]any{
		"id": itemID, "kind": "user", "author": remoteDevice, "created_ms": now,
	})
	if err != nil {
		t.Fatal(err)
	}
	text, err := doc.NewOp("chat-"+f.chatID, remoteDevice, 2, doc.HLC{MS: now + 1}, "item.text", map[string]any{
		"id": itemID, "device": remoteDevice, "seq": uint64(1), "text": "from the phone",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.ui.do(t, func() {
		if err := f.svc.SyncApply("chat-"+f.chatID, []doc.Op{add, text}); err != nil {
			t.Errorf("apply remote item: %v", err)
		}
	})
	expectTurn(t, f.orch, "from the phone")
	waitChatExecState(t, f.svc, f.chatID, itemID, "running")
}
