package app

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/memory"
)

// botIsolationFixture is one project with two bots and one person's chat. Each
// bot has its own bot chat and one started work chat; the person's chat has no
// BotID, so it belongs to no bot and must never appear on a board.
type botIsolationFixture struct {
	app         *App
	primary     *chatState
	second      *chatState
	primaryWork *chatState
	secondWork  *chatState
	person      *chatState
	secondID    string
}

func newBotIsolationFixture(t *testing.T) *botIsolationFixture {
	t.Helper()
	settingsFile(t)
	a := New("")
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "Bot"
	second := secondBotRecord()
	f := &botIsolationFixture{app: a, secondID: second.Key()}
	a.projects = []Project{{
		ID: "p1", Name: "jijm", Path: "/code/jijm",
		Bots: []Bot{primary, second},
	}}
	a.projectsLoaded = true

	f.primary = newChatState("Bot", "p1")
	f.primary.meta.Role, f.primary.meta.BotID = ChatRoleBot, primary.Key()
	f.second = newChatState("Bot 2", "p1")
	f.second.meta.Role, f.second.meta.BotID = ChatRoleBot, second.Key()

	f.primaryWork = newChatState("primary work", "p1")
	f.primaryWork.meta.Role, f.primaryWork.meta.BotID = ChatRoleWork, primary.Key()
	f.primaryWork.meta.ParentChat = f.primary.meta.ID
	f.primaryWork.items = []ChatItem{{ID: "u-p", Kind: ChatUser, Text: "primary job"}}
	f.primaryWork.meta.Updated = 2_000

	f.secondWork = newChatState("second work", "p1")
	f.secondWork.meta.Role, f.secondWork.meta.BotID = ChatRoleWork, second.Key()
	f.secondWork.meta.ParentChat = f.second.meta.ID
	f.secondWork.items = []ChatItem{{ID: "u-s", Kind: ChatUser, Text: "second job"}}
	f.secondWork.meta.Updated = 3_000

	f.person = newChatState("my chat", "p1")
	f.person.items = []ChatItem{{ID: "u-me", Kind: ChatUser, Text: "my own job"}}
	f.person.meta.Updated = 4_000

	a.chats = []*chatState{f.primary, f.second, f.primaryWork, f.secondWork, f.person}
	// The first chat enters through the switch so the bot page's board card
	// opens as it does for a person.
	a.loadActiveMirror(f.second)
	a.selectedProjectID = "p1"
	return f
}

// TestBotBoardsAreIsolated pins the per-bot board: each bot sees only its own
// started work chats, the person's chat belongs to no board, and the bot's own
// conversation is not a row.
func TestBotBoardsAreIsolated(t *testing.T) {
	f := newBotIsolationFixture(t)
	a := f.app

	primary := a.botProjectBoard("p1", f.primary.meta.BotID)
	if primary.ProjectID != "p1" || primary.BotID != f.primary.meta.BotID {
		t.Fatalf("primary board identity = %s/%s", primary.ProjectID, primary.BotID)
	}
	if ids := boardRowIDs(primary); strings.Join(ids, ",") != f.primaryWork.meta.ID {
		t.Fatalf("primary board rows = %v, want only its work chat", ids)
	}
	second := a.botProjectBoard("p1", f.secondID)
	if second.BotID != f.secondID {
		t.Fatalf("second board bot id = %q, want %q", second.BotID, f.secondID)
	}
	if ids := boardRowIDs(second); strings.Join(ids, ",") != f.secondWork.meta.ID {
		t.Fatalf("second board rows = %v, want only its work chat", ids)
	}
	for _, board := range []ProjectBoard{primary, second} {
		for _, row := range board.Rows() {
			if row.ChatID == f.person.meta.ID {
				t.Fatalf("the person's chat entered a bot board: %+v", row)
			}
			if row.ChatID == f.primary.meta.ID || row.ChatID == f.second.meta.ID {
				t.Fatalf("a bot chat entered a board: %+v", row)
			}
		}
	}
	if got := f.app.botToolBoardChat(f.secondWork).BotID; got != f.secondID {
		t.Fatalf("botToolBoardChat bot id = %q, want %q", got, f.secondID)
	}
}

func boardRowIDs(board ProjectBoard) []string {
	var out []string
	for _, row := range board.Rows() {
		out = append(out, row.ChatID)
	}
	return out
}

// TestBotMemorySnapshotIsPerBot pins the prompt snapshot: a run only receives
// its own bot's core and active goals.
func TestBotMemorySnapshotIsPerBot(t *testing.T) {
	f := newBotIsolationFixture(t)
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", BotID: f.secondID,
		Kind: memory.KindInstruction, Body: "second bot behavior",
		Source: "chat/second turn 1", Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", BotID: f.secondID, Title: "second goal",
		Status: memory.GoalActive, Source: "chat/second turn 2",
	}); err != nil {
		t.Fatal(err)
	}

	core, goals := botMemorySnapshot("p1", f.secondID)
	if !strings.Contains(core, "second bot behavior") {
		t.Fatalf("second snapshot lost its own core:\n%s", core)
	}
	if len(goals) != 1 || goals[0].Title != "second goal" {
		t.Fatalf("second snapshot goals = %+v", goals)
	}
	primaryCore, primaryGoals := botMemorySnapshot("p1", "")
	if strings.Contains(primaryCore, "second bot behavior") {
		t.Fatalf("primary snapshot leaked the second bot's core:\n%s", primaryCore)
	}
	if len(primaryGoals) != 0 {
		t.Fatalf("primary snapshot goals = %+v", primaryGoals)
	}
}
