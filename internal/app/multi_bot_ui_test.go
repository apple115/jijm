package app

import (
	"testing"

	"jijm/internal/memory"
)

func TestBotMemoryPageShowsAndWritesProjectSharedMemory(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", t.TempDir()+"/settings.json")
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "jijm"}}
	a.openBotMemory("p1", "bot-ios")

	a.botMemoryStartNew()
	a.botSurface.memoryEditScope = memory.ScopeProjectShared
	a.botSurface.memoryEditKindLabel = "指令"
	a.botSurface.memoryEditTitle = "所有 Bot 统一使用中文汇报"
	a.botMemorySaveEdit()
	if a.botSurface.memoryEditErr != "" {
		t.Fatalf("save shared memory failed: %q", a.botSurface.memoryEditErr)
	}

	// Switching to another bot in the same project still sees the shared entry
	// under the "项目共享" filter.
	a.openBotMemory("p1", "bot-be")
	a.botMemorySetFilter(botMemoryFilterShared)
	groups := a.botMemoryGroups()
	if len(groups) != 1 || groups[0].title != "Project-shared memory" || len(groups[0].rows) != 1 {
		t.Fatalf("shared memory groups for peer bot = %+v", groups)
	}
	if !a.botMemoryEntryEditable(groups[0].rows[0].entry) {
		t.Fatal("shared project memory should be editable by peer bots in the same project")
	}
}
