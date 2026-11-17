package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"jijm/internal/hc"
)

// chatsGateStore holds the chats document read open so a test can land the
// projects document first, the way the two independent re-reads of a
// reconnect can.
type chatsGateStore struct {
	DocStore
	gate chan struct{}
}

func (g *chatsGateStore) DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error) {
	if name == ChatsDoc {
		<-g.gate
	}
	return g.DocStore.DocGet(ctx, name)
}

// botChatsFor counts the bot chats the app holds for one project.
func botChatsFor(a *App, projectID string) []Chat {
	var out []Chat
	for _, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot || c.meta.ProjectID != projectID {
			continue
		}
		out = append(out, c.meta)
	}
	return out
}

// TestReconnectProjectsBeforeChatsKeepOneBotChat covers the reconnect race:
// the projects document lands while the chat read is still in flight, and the
// list in memory does not hold the project's bot chat yet. The project apply
// must not create one; the chat document that follows already holds it, so
// the list ends with exactly that chat under its old id. A repeated reconnect
// keeps the count.
func TestReconnectProjectsBeforeChatsKeepOneBotChat(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "conf", "settings.json"))
	t.Setenv("JIJM_DOCS", "")

	ctx := context.Background()
	store := newMemDocStore()
	project := Project{
		ID: "p1", Name: "One", Path: dir,
		Bot: &Bot{ProjectID: "p1", Name: "项目经理", MemoryScope: BotMemoryScopeProject,
			ProactiveLevel: BotProactiveQuiet},
	}
	if _, err := SaveProjects(ctx, store, []Project{project}, 0, nil); err != nil {
		t.Fatal(err)
	}
	pm := Chat{ID: "bbb00001", Title: "项目经理", Role: ChatRoleBot, BotID: "p1",
		ProjectID: "p1", Mode: "auto", Created: 1}
	worked := Chat{ID: "aaa00001", Title: "修登录", Created: 2}
	if _, err := SaveChats(ctx, store, []Chat{worked, pm}, 0, nil); err != nil {
		t.Fatal(err)
	}

	gate := make(chan struct{})
	a, posted := appWithDocs(&chatsGateStore{DocStore: store, gate: gate})
	t.Cleanup(func() { drainPosts(t, posted) })
	a.botsLive = true
	// The last document this replica applied held the project's ordinary chat
	// but not its bot chat; the document being read on the reconnect holds
	// both.
	a.projects = []Project{project}
	a.projectsBaseline = cloneProjects(a.projects)
	a.projectsLoaded = true
	a.chats = []*chatState{{meta: worked}}
	a.chatsBaseline = []Chat{worked}
	a.chatsVersion = 1
	a.chatsLoaded = true

	a.applySnapshot(hc.Snapshot{Seq: 2, Reconnected: true})
	// The projects read completes first; the chat read is still held open.
	waitPost(t, posted)
	if got := botChatsFor(a, "p1"); len(got) != 0 {
		t.Fatalf("the project apply created a bot chat before the chat document landed: %+v", got)
	}

	close(gate)
	drainPosts(t, posted)
	got := botChatsFor(a, "p1")
	if len(got) != 1 || got[0].ID != pm.ID {
		t.Fatalf("bot chats after the chat document landed = %+v, want the document's %q", got, pm.ID)
	}

	// A second reconnect re-reads both documents and adds nothing.
	a.applySnapshot(hc.Snapshot{Seq: 3, Reconnected: true})
	drainPosts(t, posted)
	got = botChatsFor(a, "p1")
	if len(got) != 1 || got[0].ID != pm.ID {
		t.Fatalf("after the second reconnect bot chats = %+v, want only %q", got, pm.ID)
	}
}
