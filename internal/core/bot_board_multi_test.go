package core

import (
	"strings"
	"testing"
)

func TestBuildBotBoardAggregatesAssignedProjects(t *testing.T) {
	projects := []Project{
		{ID: "home", BotHome: true, Bots: []Bot{{ID: "lead", ProjectID: "home", Name: "Lead"}}},
		{ID: "p1", Name: "Client", OwnerHomeID: "home", OwnerBotID: "lead"},
		{ID: "p2", Name: "API", OwnerHomeID: "home", OwnerBotID: "lead"},
		{ID: "p3", Name: "Other"},
	}
	chats := []BoardChat{
		{ID: "c1", Title: "Login", ProjectID: "p1", BotID: "lead", Turns: 1, Running: true},
		{ID: "c2", Title: "Auth", ProjectID: "p2", BotID: "lead", Turns: 2, Waiting: true},
		{ID: "c3", Title: "Nope", ProjectID: "p3", BotID: "lead", Turns: 1, Running: true},
		{ID: "c4", Title: "Not mine", ProjectID: "p2", BotID: "other", Turns: 1, Running: true},
		{ID: "c5", Title: "Lead", ProjectID: "home", Role: ChatRoleBot, BotID: "lead", Turns: 1},
	}
	board := BuildBotBoard(projects, "home", "lead", chats, nil)
	if board.ProjectID != "home" || board.BotID != "lead" {
		t.Fatalf("board ids = %+v", board)
	}
	running := board.Group(BoardGroupRunning)
	if len(running.Rows) != 1 || running.Rows[0].ChatID != "c1" ||
		!strings.Contains(running.Rows[0].Title, "Login") || !strings.Contains(running.Rows[0].Title, "Client") {
		t.Fatalf("running rows = %+v", running.Rows)
	}
	waiting := board.Group(BoardGroupWaiting)
	if len(waiting.Rows) != 1 || waiting.Rows[0].ChatID != "c2" ||
		!strings.Contains(waiting.Rows[0].Title, "API") {
		t.Fatalf("waiting rows = %+v", waiting.Rows)
	}
}
