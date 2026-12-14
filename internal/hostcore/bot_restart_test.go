package hostcore

import (
	"jijm/internal/core"
	"testing"
)

func TestBotRestartAfterMigration(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	seedLegacyProjectBots(t, docs)
	for i := 0; i < 2; i++ {
		if _, err := MigrateProjectBots(docs); err != nil {
			t.Fatal(err)
		}
		rt := NewBotRuntime(BotRuntimeConfig{Docs: docs})
		if err := rt.Start(); err != nil {
			t.Fatal(err)
		}
		rt.Stop()
		mains := map[string]bool{}
		for _, c := range docs.ChatList() {
			if core.ChatRoleOf(c) == core.ChatRoleBot {
				mains[c.ID] = true
			}
		}
		if len(mains) != 2 || !mains["aaaa0001"] || !mains["aaaa0002"] {
			t.Fatalf("startup %d main chats = %v", i+1, mains)
		}
		for _, p := range core.WorkProjects(docs.ProjectList()) {
			if len(core.ProjectBots(p)) != 0 {
				t.Fatalf("extra bot on %s", p.ID)
			}
		}
		b := BotReadBackend{Project: rt.localProject, Projects: docs.ProjectList}
		if _, err := b.BotBoard(chatByID(t, docs, "aaaa0002").ProjectID); err != nil {
			t.Fatalf("read migrated bot: %v", err)
		}
	}
}
