package app

import (
	"context"
	"jijm/internal/core"
	"testing"
)

func TestStandaloneBotAssignmentKeepsOneConversation(t *testing.T) {
	store := newMemDocStore()
	a, posted := appWithDocs(store)
	t.Cleanup(func() { drainPosts(t, posted) })
	a.projectsLoaded = true
	a.chatsLoaded = true
	projects := []Project{{ID: "p1", Name: "Client", Path: t.TempDir(), Bot: &Bot{ProjectID: "p1", Name: "Old"}}, {ID: "p2", Name: "API", Path: t.TempDir()}}
	if _, err := SaveProjects(context.Background(), store, projects, 0, nil); err != nil {
		t.Fatal(err)
	}
	b, main, err := a.createStandaloneBot("Lead", "coordinate", "model")
	if err != nil {
		t.Fatal(err)
	}
	if len(core.BotProjects(a.projects, b.ProjectID, b.Key())) != 0 || main.Role != ChatRoleBot {
		t.Fatal("new bot started in a work directory")
	}
	for _, id := range []string{"p1", "p2", "p2"} {
		if err := a.assignBotOwner(id, b.ProjectID, b.Key()); err != nil {
			t.Fatal(err)
		}
	}
	loaded, _, err := LoadProjects(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	managed := core.BotProjects(loaded, b.ProjectID, b.Key())
	if len(managed) != 2 || managed[0].ID != "p1" || managed[1].ID != "p2" {
		t.Fatalf("managed %+v", managed)
	}
	if prior, ok := core.FindBot(managed[0], "p1"); !ok || prior.Name != "Old" {
		t.Fatal("lost prior bot")
	}
	for _, id := range []string{"p1", "p2"} {
		chat, created, err := a.EnsureProjectBotChat(id)
		if err != nil || created || chat.ID != main.ID {
			t.Fatalf("%s opened %+v, created=%v, err=%v", id, chat, created, err)
		}
	}
	if err := a.assignBotOwner("p1", "bad", "unknown"); err == nil {
		t.Fatal("accepted missing bot")
	}
	if err := a.assignBotOwner("p1", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := core.BotProjects(a.projects, b.ProjectID, b.Key()); len(got) != 1 || got[0].ID != "p2" {
		t.Fatalf("release: %+v", got)
	}
}
