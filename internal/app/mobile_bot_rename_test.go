package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/remote"
)

// botRenameFixture builds an App with one project whose bot is named PM, the
// project's bot chat and one person's chat, all stored in an in-memory
// document store. The App holds the loaded projection, so a rename can be
// checked both on the store and on what the desktop shows.
func botRenameFixture(t *testing.T) (*App, *chatState, *chatState, *memDocStore, chan func()) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "conf", "settings.json"))
	t.Setenv("JIJM_DOCS", "")

	store := newMemDocStore()
	ctx := context.Background()

	bot := DefaultBot("p1", time.Unix(1_760_000_000, 0))
	bot.Name = "PM"
	projects, projectVersion, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveProjects(ctx, store,
		[]Project{{ID: "p1", Name: "One", Path: dir, Bot: &bot}},
		projectVersion, projects); err != nil {
		t.Fatal(err)
	}

	chats := []Chat{
		{ID: "bbbb0001", Title: "PM", ProjectID: "p1", Role: ChatRoleBot, BotID: "p1"},
		{ID: "aaaa0001", Title: "hi", ProjectID: "p1", Role: ChatRoleUser},
	}
	loadedChats, chatVersion, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveChats(ctx, store, chats, chatVersion, loadedChats); err != nil {
		t.Fatal(err)
	}

	a, posted := appWithDocs(store)
	t.Cleanup(func() { drainPosts(t, posted) })

	projects, version, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.projects = projects
	a.projectsVersion = version
	a.projectsBaseline = cloneProjects(projects)
	a.projectsLoaded = true

	chats, version, err = LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	a.applyLoadedChats(chats, version)
	drainPosts(t, posted)

	botChat := a.chatByID("bbbb0001")
	if botChat == nil {
		t.Fatalf("the fixture has no bot chat: %+v", a.chatMetas())
	}
	return a, botChat, a.chatByID("aaaa0001"), store, posted
}

// botRenameState reads the names a rename must keep in step: the stored bot
// record and the stored bot chat title.
func botRenameState(t *testing.T, store *memDocStore, chatID string) (record, title string) {
	t.Helper()
	ctx := context.Background()
	projects, _, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		if project.ID != "p1" {
			continue
		}
		bot, ok := project.ProjectBot()
		if !ok {
			t.Fatal("the stored project has no bot record")
		}
		record = bot.Name
	}
	chats, _, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	for _, chat := range chats {
		if chat.ID == chatID {
			title = chat.Title
		}
	}
	return record, title
}

func TestRenameBotUpdatesRecordAndChatTitle(t *testing.T) {
	a, botChat, _, store, posted := botRenameFixture(t)

	result, err := a.RenameBot("  bbbb0001  ", "  Project   PM  ")
	if err != nil {
		t.Fatalf("RenameBot: %v", err)
	}
	if result.ChatID != "bbbb0001" || result.Name != "Project PM" {
		t.Fatalf("result = %+v, want bbbb0001/Project PM", result)
	}
	if got := botChat.meta.Title; got != "Project PM" {
		t.Fatalf("chat title = %q, want Project PM", got)
	}

	// The loaded project row must show the new name immediately, because the
	// desktop Bots row reads it without a reload.
	project, ok := a.projectByID("p1")
	if !ok {
		t.Fatal("the loaded project is gone")
	}
	if bot, ok := project.ProjectBot(); !ok || bot.Name != "Project PM" {
		t.Fatalf("loaded bot record = %+v, want name Project PM", bot)
	}

	drainPosts(t, posted)
	record, title := botRenameState(t, store, botChat.meta.ID)
	if record != "Project PM" || title != "Project PM" {
		t.Fatalf("stored record/title = %q/%q, want both Project PM", record, title)
	}
}

func TestRenameBotTrimsToTheLimitButRejectsLonger(t *testing.T) {
	a, botChat, _, store, posted := botRenameFixture(t)

	// A name of exactly the limit is accepted; the chat title limit is
	// higher, so no truncation can happen on the way to meta.Title.
	limit := strings.Repeat("名", botNameMaxRunes)
	if _, err := a.RenameBot(botChat.meta.ID, limit); err != nil {
		t.Fatalf("RenameBot(%d runes): %v", botNameMaxRunes, err)
	}
	drainPosts(t, posted)
	if record, title := botRenameState(t, store, botChat.meta.ID); record != limit || title != limit {
		t.Fatalf("stored record/title = %d/%d runes, want %d", len([]rune(record)), len([]rune(title)), botNameMaxRunes)
	}

	// One rune over is refused, not cut, and neither name changes.
	long := strings.Repeat("长", botNameMaxRunes+1)
	if _, err := a.RenameBot(botChat.meta.ID, long); !errors.Is(err, remote.ErrBotInvalid) {
		t.Fatalf("RenameBot(61 runes) error = %v, want invalid_bot_rename", err)
	}
	if _, err := a.RenameBot(botChat.meta.ID, "   "); !errors.Is(err, remote.ErrBotInvalid) {
		t.Fatalf("RenameBot(empty) error = %v, want invalid_bot_rename", err)
	}
	drainPosts(t, posted)
	if record, title := botRenameState(t, store, botChat.meta.ID); record != limit || title != limit {
		t.Fatalf("a rejected rename changed record/title to %q/%q", record, title)
	}
	if botChat.meta.Title != limit {
		t.Fatalf("in-memory title = %q, want the accepted name", botChat.meta.Title)
	}
}

func TestRenameBotRejectsNonBotAndUnknownChat(t *testing.T) {
	a, botChat, userChat, store, _ := botRenameFixture(t)
	if userChat == nil {
		t.Fatal("the fixture has no person's chat")
	}

	if _, err := a.RenameBot(userChat.meta.ID, "PM"); !errors.Is(err, remote.ErrBotInvalid) {
		t.Fatalf("RenameBot(user chat) error = %v, want invalid_bot_rename", err)
	}
	if _, err := a.RenameBot("cccc9999", "PM"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("RenameBot(unknown chat) error = %v, want unknown_chat", err)
	}
	if userChat.meta.Title != "hi" {
		t.Fatalf("the person's chat title changed to %q", userChat.meta.Title)
	}
	if record, title := botRenameState(t, store, botChat.meta.ID); record != "PM" || title != "PM" {
		t.Fatalf("a rejected rename changed record/title to %q/%q", record, title)
	}
}
