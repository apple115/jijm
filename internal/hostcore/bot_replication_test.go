package hostcore

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"jijm/internal/core"

	"jijm/internal/localstore"
	"jijm/internal/memory"
)

func exchangeBotWorkspace(t *testing.T, src, dest *localstore.Service) {
	t.Helper()
	vv, err := dest.SyncVV("workspace")
	if err != nil {
		t.Fatal(err)
	}
	ops, complete, err := src.SyncOpsSince("workspace", vv)
	if err != nil || !complete {
		t.Fatalf("ops = %v %v", complete, err)
	}
	if err := dest.SyncApply("workspace", ops); err != nil {
		t.Fatal(err)
	}
}

func readBotStore(t *testing.T, docs *localstore.Service, root string) *memory.Store {
	t.Helper()
	store, err := OpenSyncedMemory(docs, root)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestBotMemoryAcrossWorkspaces(t *testing.T) {
	a, b := openBotRuntimeTestDocs(t), openBotRuntimeTestDocs(t)
	if err := b.AdoptWorkspace(a.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	rootA, rootB := t.TempDir(), t.TempDir()
	rt := NewBotRuntime(BotRuntimeConfig{Docs: a})
	made, err := rt.CreateProjectBot("", "Lead", "project preferences", "")
	if err != nil {
		t.Fatal(err)
	}
	home, bot := made.ProjectID, made.BotID
	if err := a.UpsertProject(core.Project{ID: "proj", Name: "Client", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SetBotOwner("proj", home, bot); err != nil {
		t.Fatal(err)
	}
	store := readBotStore(t, a, rootA)
	entry, err := store.WriteEntry(memory.Entry{Scope: memory.ScopeBot, ProjectID: home, BotID: bot, Kind: memory.KindNote, Body: "Use compact tables in reports", Source: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	goal, err := store.SaveGoal(memory.Goal{ProjectID: "proj", BotID: bot, Title: "Report", Source: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	exchangeBotWorkspace(t, a, b)
	peer := NewBotRuntime(BotRuntimeConfig{Docs: b})
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	peer.Stop()
	if len(b.ChatList()) != 1 || b.ChatList()[0].HostID != a.DeviceID() {
		t.Fatalf("second host took execution: %+v", b.ChatList())
	}
	if p := projectByID(t, b, "proj"); p.OwnerHomeID != home || p.OwnerBotID != bot {
		t.Fatalf("assignment missing: %+v", p)
	}
	read := &BotReadBackend{Project: func(id string) (core.Project, bool) { return projectByID(t, b, id), true }, Projects: b.ProjectList, Memory: func() (*memory.Store, error) { return readBotStore(t, b, rootB), nil }}
	result, err := read.BotMemory(home)
	if err != nil || !hasMemoryBody(result, entry.Body) || len(result.Goals) != 1 || result.Goals[0].ID != goal.ID {
		t.Errorf("peer read = %+v, %v", result, err)
	}
	changed := entry
	changed.Body = "Use compact tables in reports weekly"
	folded, err := store.Remember(changed)
	if err != nil || folded.Created {
		t.Fatalf("dedupe: %+v %v", folded, err)
	}
	exchangeBotWorkspace(t, a, b)
	peerStore := readBotStore(t, b, rootB)
	if got, err := peerStore.GetEntry(entry.ID); err != nil || got.Body != changed.Body {
		t.Errorf("updated entry = %+v, %v", got, err)
	}
	if err := store.DeleteWithReason(entry.ID, "cleanup"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteGoal("proj", bot, goal.ID); err != nil {
		t.Fatal(err)
	}
	if row := a.BotMemoryRows()[entry.ID]; !row.Deleted || bytes.Contains(row.Data, []byte("compact tables")) {
		t.Errorf("tombstone retained body: %s", row.Data)
	}
	exchangeBotWorkspace(t, a, b)
	dir := b.Dir()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := readBotStore(t, reopened, rootB)
	if _, err := after.GetEntry(entry.ID); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("deleted entry returned after restart: %v", err)
	}
	if goals, err := after.Goals("proj", bot); err != nil || len(goals) != 0 {
		t.Fatalf("goals on restart: %+v %v", goals, err)
	}
	if len(reopened.BotMemoryRows()) != 2 {
		t.Fatal("missing tombstones")
	}
}

func TestTwoOfflineHostsKeepBothMemories(t *testing.T) {
	a, b := openBotRuntimeTestDocs(t), openBotRuntimeTestDocs(t)
	if err := b.AdoptWorkspace(a.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	ra, rb := t.TempDir(), t.TempDir()
	add := func(d *localstore.Service, root, home string) {
		_, err := readBotStore(t, d, root).WriteEntry(memory.Entry{Scope: memory.ScopeBot, ProjectID: home, BotID: home, Kind: memory.KindNote, Body: home, Source: "manual"})
		if err != nil {
			t.Fatal(err)
		}
	}
	add(a, ra, "left")
	add(b, rb, "right")
	exchangeBotWorkspace(t, a, b)
	exchangeBotWorkspace(t, b, a)
	for d, root := range map[*localstore.Service]string{a: ra, b: rb} {
		if len(d.BotMemoryRows()) != 2 {
			t.Fatalf("concurrent rows collapsed to %d", len(d.BotMemoryRows()))
		}
		store := readBotStore(t, d, root)
		for _, home := range []string{"left", "right"} {
			rows, err := store.Current(memory.ScopeBot, home, home)
			if err != nil || len(rows) != 1 || rows[0].Body != home {
				t.Fatalf("%s: %+v %v", home, rows, err)
			}
		}
	}
}

func TestBotMemorySeedReopensAfterMigration(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	seedLegacyProjectBots(t, docs)
	root := t.TempDir()
	legacy, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := legacy.WriteEntry(memory.Entry{Scope: memory.ScopeBot, ProjectID: "p1", BotID: "p1", Kind: memory.KindInstruction, Body: "Keep it short", Source: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.SaveGoal(memory.Goal{ProjectID: "p1", BotID: "p1", Title: "Release", Source: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = MigrateProjectBots(docs); err != nil {
		t.Fatal(err)
	}
	if n, err := SeedBotMemory(docs, root); err != nil || n != 2 {
		t.Errorf("seeded entries and goals = %d, %v", n, err)
	}
	if n, err := SeedBotMemory(docs, root); err != nil || n != 0 {
		t.Fatalf("second seed: %d %v", n, err)
	}
	store := readBotStore(t, docs, root)
	got, err := store.GetEntry(entry.ID)
	if err != nil || got.ProjectID != botHomeIDFor("p1", "p1") {
		t.Fatalf("migrated %+v %v", got, err)
	}
	if err := store.Delete(entry.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := SeedBotMemory(docs, root); err != nil || n != 0 {
		t.Fatalf("reseed deleted memory: %d %v", n, err)
	}
	if rows, err := readBotStore(t, docs, root).Current(memory.ScopeBot, got.ProjectID, got.BotID); err != nil || len(rows) != 0 {
		t.Fatalf("resurrected: %+v %v", rows, err)
	}
}

func TestBotMemoryReportsWriteFailure(t *testing.T) {
	d := openBotRuntimeTestDocs(t)
	store := readBotStore(t, d, t.TempDir())
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteEntry(memory.Entry{Scope: memory.ScopeBot, ProjectID: "home", BotID: "b", Body: "private", Source: "manual"}); err == nil {
		t.Fatal("reported a successful write after workspace closed")
	}
}

func TestStandaloneWatchStopsAfterRelease(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	rt := NewBotRuntime(BotRuntimeConfig{Docs: docs})
	if err := docs.UpsertProject(core.Project{ID: "p1", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	created, err := rt.CreateProjectBot("p1", "Bot", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Stop()
	root, err := core.BotRuntimeRootFor(created.ProjectID, created.BotID)
	if err != nil {
		t.Fatal(err)
	}
	c := core.Chat{ID: "aaaa0001", ProjectID: "p1", Role: core.ChatRoleUser}
	if _, err := core.RegisterBotWatch(root, created.ProjectID, created.BotID, c.ID, time.Now(), core.BotWatchLimit); err != nil {
		t.Fatal(err)
	}
	if len(rt.chatOwners(c)) != 1 {
		t.Fatal("watch missing")
	}
	if _, err := rt.SetBotOwner("p1", "", ""); err != nil {
		t.Fatal(err)
	}
	if len(rt.chatOwners(c)) != 0 {
		t.Fatal("previous owner still receives events")
	}
}
