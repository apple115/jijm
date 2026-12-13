package hostcore

import (
	"jijm/internal/core"
	"strings"
	"testing"
	"time"
)

func TestMultiProjectMainChatAndWorkEvents(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	home := core.Project{ID: "lead", Name: "Lead", BotHome: true, Bots: []core.Bot{core.DefaultBot("lead", time.Now())}}
	api := core.Project{ID: "api", Name: "Backend", Path: t.TempDir(), OwnerHomeID: "lead", OwnerBotID: "lead"}
	client := core.Project{ID: "client", Name: "Frontend", Path: t.TempDir(), OwnerHomeID: "lead", OwnerBotID: "lead"}
	for _, p := range []core.Project{home, api, client, {ID: "secret", Name: "Unrelated", Path: t.TempDir()}} {
		if err := docs.UpsertProject(p); err != nil {
			t.Fatal(err)
		}
	}
	rt := NewBotRuntime(BotRuntimeConfig{Docs: docs})
	main, _, err := rt.ensureBotChat("lead", "lead")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []core.Project{api, client} {
		c := core.Chat{ID: p.ID + "task", Role: core.ChatRoleWork, ProjectID: p.ID, BotID: "lead", ParentChat: main.ID, Title: "Login" + p.ID, Created: 1, Updated: 2}
		if err := docs.CreateChatRow(c); err != nil {
			t.Fatal(err)
		}
		owners := rt.chatOwners(c)
		if len(owners) != 1 || owners[0].ProjectID != "lead" || owners[0].BotID != "lead" {
			t.Fatalf("owners for %s: %+v", p.ID, owners)
		}
		c.ProjectID = "secret"
		if got := rt.chatOwners(c); len(got) != 0 {
			t.Fatalf("unauthorized route: %+v", got)
		}
	}
	prompt, _ := rt.Prompt(main)
	for _, want := range []string{"Backend", "Frontend", "Loginapi", "Loginclient", "project_id"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %s from bot context", want)
		}
	}
	if strings.Contains(prompt, "Unrelated") || strings.Contains(prompt, "belong to that project and to no other") {
		t.Fatal("invalid scope in prompt")
	}
}
