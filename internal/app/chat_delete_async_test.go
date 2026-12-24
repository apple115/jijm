package app

import (
	"context"
	"testing"
	"time"

	"jijm/internal/claude"
)

// finishPendingChatDeletes runs the removal tick with no dwell left. Tests
// that assert the middle of a delete call it instead of waiting.
func finishPendingChatDeletes(a *App) {
	a.deleteDwell = 0
	a.tickDeletingChats(time.Now())
}

// deleteGateSession is a sidecar whose Close blocks until release, so a
// test can prove the row waits for the real close rather than a timer.
type deleteGateSession struct {
	closed  chan struct{}
	release chan struct{}
}

func (s *deleteGateSession) Turn(context.Context, string, ...claude.Image) error { return nil }
func (s *deleteGateSession) Interrupt(context.Context) error                     { return nil }
func (s *deleteGateSession) SetModel(string, int) error                          { return nil }
func (s *deleteGateSession) Events() <-chan claude.Message                       { return nil }
func (s *deleteGateSession) Close() error {
	close(s.closed)
	<-s.release
	return nil
}

func deleteAsyncFixture(t *testing.T, names ...string) (*App, []*chatState) {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.deleteDwell = time.Hour // observe the row; tests shorten it to finish
	chats := loadedChats(a, names...)
	t.Cleanup(func() {
		for _, st := range a.deleting {
			stopChatDeleteTimer(st)
		}
	})
	return a, chats
}

// The row stays for at least the dwell after the sidecar has closed; the
// removal happens at the later of the two, and only the removal applies
// the delete.
func TestDeletingChatWaitsForTheDwell(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta")
	beta := chats[1]
	a.requestDeleteChat(beta.meta.ID)
	a.confirmDelete()
	st := a.deleting[beta.meta.ID]
	if st == nil || !st.closed {
		t.Fatalf("a chat with no sidecar must be closed at once: %+v", st)
	}

	a.tickDeletingChats(st.started.Add(100 * time.Millisecond))
	if len(a.chats) != 2 || !a.chatDeleting(beta.meta.ID) {
		t.Fatal("the row left before the minimum dwell")
	}
	a.tickDeletingChats(st.started.Add(2 * time.Hour))
	if len(a.chats) != 1 || a.chatByID(beta.meta.ID) != nil {
		t.Fatalf("the row survived the dwell: %+v", a.chats)
	}
	if len(a.deleting) != 0 {
		t.Fatalf("delete state survived the removal: %+v", a.deleting)
	}
}

// Deleting the active last chat falls back to the previous live chat,
// skipping any chat that is already deleting.
func TestDeletingActiveChatPicksThePreviousLiveNeighbour(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta", "gamma")
	a.selectChat(chats[2].meta.ID)
	a.requestDeleteChat(chats[1].meta.ID)
	a.confirmDelete()
	a.requestDeleteChat(chats[2].meta.ID)
	a.confirmDelete()

	if a.active() != chats[0] {
		t.Fatalf("active after deleting the last two chats = %+v, want alpha", a.active().meta)
	}
	if !a.chatDeleting(chats[1].meta.ID) || !a.chatDeleting(chats[2].meta.ID) {
		t.Fatalf("deleting state %+v", a.deleting)
	}
}

// Two conversations can close at once; each keeps its own state, and the
// second confirm of one already deleting changes nothing.
func TestDeletingSeveralChatsAtOnce(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta", "gamma")
	alpha := chats[0]
	a.requestDeleteChat(chats[1].meta.ID)
	a.confirmDelete()
	a.requestDeleteChat(chats[2].meta.ID)
	a.confirmDelete()
	a.requestDeleteChat(chats[2].meta.ID)
	a.confirmDelete()

	if len(a.chats) != 3 || len(a.deleting) != 2 {
		t.Fatalf("chats %d deleting %d, want 3 and 2", len(a.chats), len(a.deleting))
	}
	if a.active() != alpha {
		t.Fatalf("the second confirm changed the active chat: %+v", a.active().meta)
	}

	finishPendingChatDeletes(a)
	if len(a.chats) != 1 || a.chats[0] != alpha || len(a.deleting) != 0 {
		t.Fatalf("chats after both finishes: %+v, deleting %+v", a.chats, a.deleting)
	}
}

// A chat already removed from the list (a remote merge or a project delete
// can do it) leaves only stale state behind; finishing must not panic.
func TestFinishingADeletedElsewhereChatOnlyClearsState(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta")
	beta := chats[1]
	a.requestDeleteChat(beta.meta.ID)
	a.confirmDelete()
	st := a.deleting[beta.meta.ID]
	if st == nil {
		t.Fatal("no delete state")
	}

	// The chat's metadata disappears under the pending delete.
	a.chats = a.chats[:1]
	a.tickDeletingChats(st.started.Add(2 * time.Hour))
	if len(a.deleting) != 0 {
		t.Fatalf("stale delete state survived: %+v", a.deleting)
	}
	if len(a.chats) != 1 || a.chats[0] != chats[0] {
		t.Fatalf("the untouched chat changed: %+v", a.chats)
	}
}

// Deleting a general (project-less) chat lands on another general chat,
// never on a project's first chat that happens to sit next to it in the
// flat list; deleting the last general chat grows a fresh general chat
// instead of switching projects.
func TestDeletingGeneralChatStaysInGeneralGroup(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.deleteDwell = time.Hour // beginDeleteChat must not tick the row away
	t.Cleanup(func() {
		for _, st := range a.deleting {
			stopChatDeleteTimer(st)
		}
	})
	const projID = "jijm-proj"
	a.projects = []Project{{ID: projID, Name: "jijm", Path: "/srv/jijm"}}

	generalOld := newChatState("general old", "")
	generalNew := newChatState("general new", "")
	projNew := newChatState("jijm new", projID)
	projOld := newChatState("jijm old", projID)
	generalOld.meta.Updated = 1000
	generalNew.meta.Updated = 2000
	projOld.meta.Updated = 3000
	projNew.meta.Updated = 4000
	// Flat storage order puts jijm's first row (projNew, its newest chat)
	// right after generalNew: the old flat neighbour choice landed there.
	a.chats = []*chatState{generalOld, generalNew, projNew, projOld}
	a.selectChat(generalNew.meta.ID)

	a.beginDeleteChat(generalNew.meta.ID)
	if active := a.active(); active != generalOld {
		t.Fatalf("deleting a general chat landed on %q (project %q), want the other general chat", active.meta.Title, active.meta.ProjectID)
	}
	if a.selectedProjectID != "" {
		t.Fatalf("selected project after general delete = %q, want general", a.selectedProjectID)
	}

	finishPendingChatDeletes(a)
	if a.active() != generalOld || a.chatByID(generalNew.meta.ID) != nil {
		t.Fatal("finishing the delete moved or kept the wrong chat")
	}

	// The direct delete path agrees: with no general chat left it grows a
	// fresh general one rather than jumping to jijm's first row.
	a.deleteChat(generalOld.meta.ID)
	active := a.active()
	if active == nil || active == projNew || active == projOld {
		t.Fatalf("deleting the last general chat landed on %+v, want a fresh general chat", active.meta)
	}
	if active.meta.ProjectID != "" || !isDefaultChatTitle(active.meta.Title) {
		t.Fatalf("fresh chat after last general delete = %+v", active.meta)
	}
	if a.chatByID(projNew.meta.ID) == nil || a.chatByID(projOld.meta.ID) == nil {
		t.Fatal("the project chats were disturbed")
	}
}

// A quit marked before the confirm refuses to start a delete, and a tick
// after it does not touch the list.
func TestDeletingChatsIsSafeWhileStopping(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta")
	a.stopping = true
	a.requestDeleteChat(chats[1].meta.ID)
	a.confirmDelete()
	if len(a.deleting) != 0 || len(a.chats) != 2 {
		t.Fatalf("a stopping app began a delete: %+v", a.deleting)
	}

	a.stopping = false
	a.requestDeleteChat(chats[1].meta.ID)
	a.confirmDelete()
	a.stopping = true
	st := a.deleting[chats[1].meta.ID]
	if st == nil {
		t.Fatal("the delete did not begin")
	}
	a.tickDeletingChats(st.started.Add(2 * time.Hour))
	if len(a.chats) != 2 {
		t.Fatal("a tick after stopping removed a chat")
	}
}
