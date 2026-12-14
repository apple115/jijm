package app

import (
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

func (b *remoteHostTestBackend) workspaceMemory() (*memory.Store, error) {
	return hostcore.OpenSyncedMemory(b.svc, filepath.Join(b.svc.Dir(), "memory"))
}

func (b *remoteHostTestBackend) botReader() *hostcore.BotReadBackend {
	return &hostcore.BotReadBackend{Project: func(id string) (core.Project, bool) { return projectInList(b.svc.ProjectList(), id) }, Projects: b.svc.ProjectList, Memory: b.workspaceMemory}
}

func (b *remoteHostTestBackend) BotBoard(home string, bot ...string) (remote.BotBoardResult, error) {
	return b.botReader().BotBoard(home, bot...)
}
func (b *remoteHostTestBackend) BotGoals(home string, bot ...string) (remote.BotGoalsResult, error) {
	return b.botReader().BotGoals(home, bot...)
}
func (b *remoteHostTestBackend) BotMemory(home string, bot ...string) (remote.BotMemoryResult, error) {
	return b.botReader().BotMemory(home, bot...)
}
func (b *remoteHostTestBackend) EditBotMemory(edit remote.BotMemoryEdit, deleting bool) (remote.BotMemorySaved, error) {
	return hostcore.NewBotRuntime(hostcore.BotRuntimeConfig{Docs: b.svc, Memory: b.workspaceMemory}).EditBotMemory(edit, deleting)
}

func TestDesktopBotMemoryUsesHostWorkspace(t *testing.T) {
	settingsFile(t)
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	home := Project{ID: "home", BotHome: true, Name: "Lead", HostID: f.hostID, Bots: []Bot{{ID: "lead", ProjectID: "home", Name: "Lead"}}}
	if err := f.hostSvc.UpsertProject(home); err != nil {
		t.Fatal(err)
	}
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	a := f.app
	f.ui.do(t, func() { a.projects = []Project{home}; a.openBotMemory(home.ID, "lead") })
	wait := func(n int, body string) {
		t.Helper()
		waitFor(t, "memory page: "+body, 3*time.Second, func() bool {
			var ready bool
			f.ui.do(t, func() {
				s := &a.botSurface
				ready = s.memoryLoaded && !s.memoryEditing && len(s.memoryEntries) == n && (n == 0 || s.memoryEntries[0].Body == body)
			})
			return ready
		})
	}
	wait(0, "")
	f.ui.do(t, func() {
		a.botMemoryStartNew()
		a.botSurface.memoryEditTitle = "First"
		a.botSurface.memoryEditBody = "body"
		a.botMemorySaveEdit()
	})
	wait(1, "First\n\nbody")
	view, err := f.backend.BotMemory("home")
	if err != nil || len(view.Entries) != 1 || view.Entries[0].Scope != "bot" {
		t.Fatalf("host after create = %+v, %v", view, err)
	}
	id := view.Entries[0].ID
	f.ui.do(t, func() { a.botMemoryStartEdit(); a.botSurface.memoryEditTitle = "Second"; a.botMemorySaveEdit() })
	wait(1, "Second\n\nbody")
	view, err = f.backend.BotMemory("home")
	if err != nil || len(view.Entries) != 1 || view.Entries[0].ID != id || view.Entries[0].Body != "Second\n\nbody" {
		t.Fatalf("host after edit = %+v, %v", view, err)
	}
	f.ui.do(t, func() { a.botMemoryRequestDelete(); a.botMemoryConfirmDelete() })
	wait(0, "")
	view, err = f.backend.BotMemory("home")
	if err != nil || len(view.Entries) != 0 || len(view.Tombstones) != 1 || view.Tombstones[0].ID != id {
		t.Fatalf("host after deletion = %+v, %v", view, err)
	}
}
