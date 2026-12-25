package app

import (
	"context"
	"testing"
	"time"

	"jijm/internal/claude"
)

func finishPendingChatDeletes(a *App) {
	a.deleteDwell = 0
	a.tickDeletingChats(time.Now())
}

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
	a.deleteDwell = time.Hour
	chats := loadedChats(a, names...)
	t.Cleanup(func() {
		for _, st := range a.deleting {
			stopChatDeleteTimer(st)
		}
	})
	return a, chats
}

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

func TestFinishingADeletedElsewhereChatOnlyClearsState(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta")
	beta := chats[1]
	a.requestDeleteChat(beta.meta.ID)
	a.confirmDelete()
	st := a.deleting[beta.meta.ID]
	if st == nil {
		t.Fatal("no delete state")
	}

	a.chats = a.chats[:1]
	a.tickDeletingChats(st.started.Add(2 * time.Hour))
	if len(a.deleting) != 0 {
		t.Fatalf("stale delete state survived: %+v", a.deleting)
	}
	if len(a.chats) != 1 || a.chats[0] != chats[0] {
		t.Fatalf("the untouched chat changed: %+v", a.chats)
	}
}

func TestDeletingChatPrefersSameGroupNeighbourThenNextVisible(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.deleteDwell = time.Hour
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

	a.deleteChat(generalOld.meta.ID)
	active := a.active()
	if active != projNew {
		t.Fatalf("deleting the last general chat landed on %+v, want the next visible chat", active)
	}
	if len(a.chats) != 2 {
		t.Fatalf("deleting the last general chat changed the chat count: %+v", a.ChatMetas())
	}
	if a.chatByID(projNew.meta.ID) == nil || a.chatByID(projOld.meta.ID) == nil {
		t.Fatal("the project chats were disturbed")
	}
}

func TestDeletingSoleChatInProjectDoesNotCreateReplacement(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.deleteDwell = time.Hour
	t.Cleanup(func() {
		for _, st := range a.deleting {
			stopChatDeleteTimer(st)
		}
	})
	const projID = "juzi-proj"
	a.projects = []Project{{ID: projID, Name: "juzi", Path: "/srv/juzi"}}
	sole := newChatState("chat 1", projID)
	other := newChatState("other", "")
	a.chats = []*chatState{sole, other}
	a.selectChat(sole.meta.ID)

	a.beginDeleteChat(sole.meta.ID)
	finishPendingChatDeletes(a)
	if a.chatByID(sole.meta.ID) != nil {
		t.Fatalf("deleted sole project chat is still present: %+v", a.chats)
	}
	if len(a.chats) != 1 || a.chats[0] != other {
		t.Fatalf("deleting the sole project chat spawned a replacement: %+v", a.ChatMetas())
	}
	if a.active() != other {
		t.Fatalf("active after deleting the sole project chat = %+v, want the other chat", a.active())
	}
}

func TestDeletingTheOnlyChatLeavesNoActiveChat(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.deleteDwell = time.Hour
	t.Cleanup(func() {
		for _, st := range a.deleting {
			stopChatDeleteTimer(st)
		}
	})
	sole := newChatState("chat 1", "")
	a.chats = []*chatState{sole}
	a.selectChat(sole.meta.ID)

	a.beginDeleteChat(sole.meta.ID)
	finishPendingChatDeletes(a)
	if len(a.chats) != 0 {
		t.Fatalf("deleting the only chat spawned a replacement: %+v", a.ChatMetas())
	}
	if a.active() != nil || a.activeChatID != "" {
		t.Fatalf("active after deleting the only chat = %+v (%q), want none", a.active(), a.activeChatID)
	}
}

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
