package app

import (
	"context"
	"testing"
)

// TestStaleProjectListKeepsChatBinding is the data-loss guard. A chat whose
// project is missing from this replica's loaded list must keep its binding:
// the list can predate the project (the host that wiped 9a1b401f had not
// refreshed since it started), while the workspace document still has the
// live row. Only a document tombstone may unbind a chat.
func TestStaleProjectListKeepsChatBinding(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		projectID = "6af8fec1"
		chatID    = "9a1b401f"
	)
	writeLocalProjects(t, svc, []Project{{ID: projectID, Name: "Work", Path: "/home/u/Work"}})
	writeLocalChats(t, svc, []Chat{{ID: chatID, Title: "上传了", ProjectID: projectID}})

	a := New("")
	a.localDocs = svc
	// The list was read before the project existed; the document has it.
	a.projectsLoaded = true
	a.chatsLoaded = true
	c := newChatState("上传了", projectID)
	c.meta.ID = chatID
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	before := len(readWorkspaceOpsFile(t, dir))
	a.syncOrchestratorProject()
	if c.meta.ProjectID != projectID {
		t.Fatalf("a stale list wiped the chat's binding: %q", c.meta.ProjectID)
	}
	// The unknown id asked for a document read; the reload installs the row.
	waitPosted(t, posted, func() bool { return len(a.projects) == 1 })
	if a.projects[0].HostID != svc.DeviceID() {
		t.Fatalf("the reloaded project = %+v, want its host binding", a.projects[0])
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("the stale list wrote %d workspace ops", after-before)
	}
}

// TestReconcileTickRefreshesProjectsAndChats locks in that the 30s pass
// re-reads both lists. A project list that stopped being refreshed was one
// half of the binding loss; the routine reconcile must heal it too.
func TestReconcileTickRefreshesProjectsAndChats(t *testing.T) {
	tr := &listTransport{}
	client := startFakeHC(t, tr)
	store := newMemDocStore()
	store.setRaw(ProjectsDoc, `{"projects":[{"id":"p1","name":"Work","path":"/w","host_id":"`+
		remoteHostTestID+`"}]}`, 1)
	store.setRaw(ChatsDoc, `{"chats":[{"id":"01234567","title":"chat 1","project_id":"p1"}]}`, 1)

	a := New("")
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.hc = client
	a.machinesLoaded = true
	a.docsOverride = store

	a.reconcileTick(context.Background())
	waitPosted(t, posted, func() bool { return a.projectsLoaded && a.chatsLoaded })
	if len(a.projects) != 1 || a.projects[0].HostID != remoteHostTestID {
		t.Fatalf("projects after the tick = %+v, want the binding", a.projects)
	}
	var ids []string
	for _, c := range a.chats {
		ids = append(ids, c.meta.ID+":"+c.meta.ProjectID)
	}
	if len(a.chats) != 1 || a.chats[0].meta.ProjectID != "p1" {
		t.Fatalf("chats = %v, projects = %+v; want only the project chat", ids, a.projects)
	}
}

// TestTombstonedProjectClearsChatBinding is the other side of the rule: when
// the workspace document itself marks the project deleted, the chat is
// unbound and the empty project_id is written.
func TestTombstonedProjectClearsChatBinding(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		projectID = "6af8fec1"
		chatID    = "9a1b401f"
	)
	writeLocalProjects(t, svc, []Project{{ID: projectID, Name: "Work", Path: "/home/u/Work"}})
	writeLocalChats(t, svc, []Chat{{ID: chatID, Title: "上传了", ProjectID: projectID}})
	// The person deleted the project; the document keeps a tombstone.
	writeLocalProjects(t, svc, nil)

	a := New("")
	a.localDocs = svc
	a.projects = svc.ProjectList()
	a.projectsLoaded = true
	a.chatsLoaded = true
	c := newChatState("上传了", projectID)
	c.meta.ID = chatID
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	a.syncOrchestratorProject()
	if c.meta.ProjectID != "" {
		t.Fatalf("a tombstoned project stayed bound: %q", c.meta.ProjectID)
	}
	waitPosted(t, posted, func() bool { return !a.chatsSaving })
	written, ok := workspaceChatOpFor(t, dir, chatID)
	if !ok || written.ProjectID == nil || *written.ProjectID != "" {
		t.Fatalf("the unbind op = %+v, found %v; want an empty project_id", written, ok)
	}
}
