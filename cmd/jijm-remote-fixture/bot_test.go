package main

import (
	"errors"
	"strings"
	"testing"

	"jijm/internal/remote"
)

// TestFixtureBotSurface pins the canned bot data the iOS smoke test asserts:
// four board groups with jump targets that exist as chats, goals with a plan
// and progress, and memory entries across behavior, fact and decision.
func TestFixtureBotSurface(t *testing.T) {
	b := newFixtureBackend()
	chats := map[string]bool{}
	for _, chat := range b.Snapshot().Chats {
		chats[chat.ID] = true
	}

	for _, projectID := range fixtureBotProjectIDs {
		board, err := b.BotBoard(projectID)
		if err != nil {
			t.Fatalf("BotBoard(%s): %v", projectID, err)
		}
		if len(board.Groups) != 4 {
			t.Fatalf("%s groups = %d, want 4", projectID, len(board.Groups))
		}
		for _, group := range board.Groups {
			for _, row := range group.Rows {
				if !chats[row.ChatID] {
					t.Fatalf("%s board row %q names a chat the fixture does not serve",
						projectID, row.ChatID)
				}
				if row.Title == "" || row.Status == "" {
					t.Fatalf("%s board row %+v is missing its title or status", projectID, row)
				}
			}
		}

		goals, err := b.BotGoals(projectID)
		if err != nil {
			t.Fatalf("BotGoals(%s): %v", projectID, err)
		}
		if len(goals.Goals) == 0 {
			t.Fatalf("%s has no canned goals", projectID)
		}
		for _, goal := range goals.Goals {
			if len(goal.Plan) == 0 || len(goal.Progress) == 0 {
				t.Fatalf("%s goal %s needs a plan and progress", projectID, goal.ID)
			}
		}

		memory, err := b.BotMemory(projectID)
		if err != nil {
			t.Fatalf("BotMemory(%s): %v", projectID, err)
		}
		var core, fact, decision bool
		for _, entry := range memory.Entries {
			core = core || entry.Core
			fact = fact || entry.Fact
			decision = decision || entry.Kind == "decision"
		}
		if !core || !fact || !decision {
			t.Fatalf("%s memory needs behavior, fact and decision entries: %+v",
				projectID, memory.Entries)
		}
		if len(memory.Pending) == 0 || len(memory.Tombstones) == 0 {
			t.Fatalf("%s memory needs a pending candidate and a tombstone", projectID)
		}
	}

	if _, err := b.BotBoard("nope"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("BotBoard(unknown) error = %v, want unknown_project", err)
	}
	if _, err := b.BotGoals("nope"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("BotGoals(unknown) error = %v, want unknown_project", err)
	}
	if _, err := b.BotMemory("nope"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("BotMemory(unknown) error = %v, want unknown_project", err)
	}
}

// TestFixtureBotChatsCarryRole keeps the additive fields on the fixture's bot
// and work chats, which is what lets the phone group them.
func TestFixtureBotChatsCarryRole(t *testing.T) {
	b := newFixtureBackend()
	bots := 0
	for _, chat := range b.Snapshot().Chats {
		switch chat.Role {
		case "bot":
			bots++
			if chat.BotID == "" {
				t.Fatalf("bot chat %s has no bot_id", chat.ID)
			}
		case "work":
			if chat.BotID == "" {
				t.Fatalf("work chat %s has no bot_id", chat.ID)
			}
		}
	}
	if bots != len(fixtureBotProjectIDs) {
		t.Fatalf("bot chats = %d, want %d", bots, len(fixtureBotProjectIDs))
	}
}

// TestFixtureRenameBot changes a bot chat's title and checks the snapshot the
// server pushes carries it, then pins the rejections the desktop also makes:
// a missing chat, a non-bot chat, and an empty or over-long name.
func TestFixtureRenameBot(t *testing.T) {
	b := newFixtureBackend()
	const chatID = "bot-jijm"
	before := b.version

	result, err := b.RenameBot(chatID, "  PM  ")
	if err != nil {
		t.Fatalf("RenameBot: %v", err)
	}
	if result.ChatID != chatID || result.Name != "PM" {
		t.Fatalf("result = %+v, want %s/PM", result, chatID)
	}
	if b.version != before+1 {
		t.Fatalf("version = %d, want %d so the server pushes a snapshot", b.version, before+1)
	}
	found := false
	for _, chat := range b.Snapshot().Chats {
		if chat.ID != chatID {
			continue
		}
		found = true
		if chat.Title != "PM" {
			t.Fatalf("snapshot title = %q, want PM", chat.Title)
		}
	}
	if !found {
		t.Fatalf("snapshot has no chat %s", chatID)
	}

	if _, err := b.RenameBot("nope", "PM"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("RenameBot(unknown) error = %v, want unknown_chat", err)
	}
	if _, err := b.RenameBot("answer-question", "PM"); !errors.Is(err, remote.ErrBotInvalid) {
		t.Fatalf("RenameBot(work chat) error = %v, want invalid_bot_rename", err)
	}
	if _, err := b.RenameBot(chatID, "   "); !errors.Is(err, remote.ErrBotInvalid) {
		t.Fatalf("RenameBot(empty) error = %v, want invalid_bot_rename", err)
	}
	long := strings.Repeat("名", fixtureBotNameMaxRunes+1)
	if _, err := b.RenameBot(chatID, long); !errors.Is(err, remote.ErrBotInvalid) {
		t.Fatalf("RenameBot(long) error = %v, want invalid_bot_rename", err)
	}
	// The rejections must not have changed the title the accepted rename set.
	for _, chat := range b.Snapshot().Chats {
		if chat.ID == chatID && chat.Title != "PM" {
			t.Fatalf("rejected renames changed the title to %q", chat.Title)
		}
	}
}
