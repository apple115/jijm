package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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

// A confirmed delete leaves the row on screen in a deleting state: the
// working ring, a muted title, the word 删除中, no interactions, and the
// active chat already moved to its neighbour.
func TestDeletingChatRowStaysVisibleAndInert(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta", "gamma")
	beta := chats[1]
	a.selectChat(beta.meta.ID)
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	a.requestDeleteChat(beta.meta.ID)
	a.confirmDelete()
	tt.Frame()

	if len(a.chats) != 3 {
		t.Fatalf("the confirmed delete removed the row early: %d chats", len(a.chats))
	}
	if !a.chatDeleting(beta.meta.ID) {
		t.Fatal("the chat is not in the deleting state")
	}
	if a.active() != chats[2] {
		t.Fatalf("active chat after confirm = %+v, want the next neighbour", a.active().meta)
	}
	if _, ok := tt.Find("chat deleting beta"); !ok {
		t.Fatalf("deleting row label missing: %q", tt.Texts())
	}
	if !tt.HasText("删除中") {
		t.Fatalf("the deleting row lacks 删除中: %q", tt.Texts())
	}
	status, ok := tt.Find("chat status " + beta.meta.ID)
	if !ok {
		t.Fatalf("deleting status slot missing: %q", tt.Texts())
	}
	if status.W != sidebarIconCell || status.H != sidebarIconCell {
		t.Fatalf("deleting status slot = %vx%v, want %vx%v", status.W, status.H,
			sidebarIconCell, sidebarIconCell)
	}
	tt.Move(status.X+status.W/2, status.Y+status.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("正在删除") {
		t.Fatalf("deleting status tooltip missing: %q", tt.Texts())
	}

	if err := tt.Click("chat deleting beta"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat deleting beta"); err != nil {
		t.Fatal(err)
	}
	if a.active() != chats[2] {
		t.Fatalf("a click switched to the deleting chat: %+v", a.active().meta)
	}
	if a.renameDialog.open {
		t.Fatalf("a double click renamed the deleting chat: %+v", a.renameDialog)
	}

	if err := tt.RightClick("chat deleting beta"); err != nil {
		t.Fatal(err)
	}
	if menu := tt.Menu(); len(menu) != 0 {
		t.Fatalf("the deleting row still has a context menu: %v", menu)
	}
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

// A sidecar that is slow to close holds the row past the dwell. The close
// callback alone lets the removal run.
func TestDeletingChatWaitsForASlowClose(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta")
	posted := postedCallbacks(a)
	a.deleteDwell = 0
	beta := chats[1]
	gate := &deleteGateSession{closed: make(chan struct{}), release: make(chan struct{})}
	beta.orch = gate
	a.selectChat(beta.meta.ID)

	a.requestDeleteChat(beta.meta.ID)
	a.confirmDelete()
	if beta.orch != nil {
		t.Fatal("the sidecar stayed attached to the deleting chat")
	}
	select {
	case <-gate.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the old sidecar was not closed")
	}

	a.tickDeletingChats(time.Now().Add(2 * time.Hour))
	if len(a.chats) != 2 {
		t.Fatal("the row left before its sidecar reported closed")
	}

	close(gate.release)
	runPosted(t, posted)
	if len(a.chats) != 1 || a.chatByID(beta.meta.ID) != nil {
		t.Fatalf("the row survived the close callback: %+v", a.chats)
	}
}

// Deleting the only chat grows and selects a fresh default immediately, so
// the composer never points at the closing sidecar.
func TestDeletingTheOnlyChatGrowsADefaultAtOnce(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "only")
	only := chats[0]
	a.selectChat(only.meta.ID)
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	a.requestDeleteChat(only.meta.ID)
	a.confirmDelete()
	tt.Frame()

	if len(a.chats) != 2 || !a.chatDeleting(only.meta.ID) {
		t.Fatalf("chats after confirming the only delete: %+v", a.chats)
	}
	fresh := a.active()
	if fresh == nil || fresh == only || !isDefaultChatTitle(fresh.meta.Title) {
		t.Fatalf("the fresh default chat is not selected: %+v", fresh)
	}
	if a.activeChatID == only.meta.ID {
		t.Fatal("the composer still points at the closing chat")
	}
	if _, ok := tt.Find("chat deleting only"); !ok {
		t.Fatalf("the deleting row disappeared: %q", tt.Texts())
	}

	finishPendingChatDeletes(a)
	if len(a.chats) != 1 || a.chats[0] != fresh {
		t.Fatalf("chats after the only delete finished: %+v", a.chats)
	}
}

// The filter's arrows walk only rows the person can open, so a deleting
// conversation is skipped.
func TestSidebarFilterNavigationSkipsDeletingChats(t *testing.T) {
	a, chats := deleteAsyncFixture(t, "alpha", "beta", "gamma")
	chats[0].meta.Updated = 3000
	chats[1].meta.Updated = 2000
	chats[2].meta.Updated = 1000
	a.sidebarFilter = "a"
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	a.requestDeleteChat(chats[1].meta.ID)
	a.confirmDelete()
	tt.Frame()

	state := a.sidebarView()
	if len(state.nav) != 2 {
		t.Fatalf("nav rows = %+v, want only alpha and gamma", state.nav)
	}
	for _, item := range state.nav {
		if item.chatID == chats[1].meta.ID {
			t.Fatal("the filter navigation kept the deleting chat")
		}
	}

	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.active() != chats[2] {
		t.Fatalf("Enter opened %+v, want the row after the deleting one", a.active().meta)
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
