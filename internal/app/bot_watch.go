package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A watched chat is a standing interest, not a queue item: the bot registers
// it once, ends its run, and later state changes for that chat arrive as
// events. The design caps how many chats one bot may watch at once, so this
// file keeps the registry small and durable under the bot's runtime directory
// (docs/project-bot.md 6, 7).
//
// The registry is one JSON file per project, shared by its bots. Every entry
// names its bot, so two bots watching one chat have two entries:
//
//	<settings>/bot/projects/<project_id>/watches.json
//
// It is written atomically and mode 0600 like the rest of the bot runtime. A
// missing or unreadable file reads as "nothing watched": watching is an
// optimisation for event flow, never a source of truth.

const (
	// botWatchFileName is the watch registry inside the bot runtime root.
	botWatchFileName = "watches.json"
	// BotWatchLimit is how many chats one bot may watch at once. Past it a
	// chat_watch request is refused instead of queued (the design's watch
	// concurrency cap).
	BotWatchLimit = 8
)

// botWatchLimit is BotWatchLimit as a variable so a test can lower it without
// creating dozens of chats. Production never changes it.
var botWatchLimit = BotWatchLimit

// botWatch is one registered chat. ProjectID and BotID are kept so a shared
// runtime directory can never make one bot claim another's watch.
type botWatch struct {
	ChatID    string    `json:"chat_id"`
	ProjectID string    `json:"project_id"`
	BotID     string    `json:"bot_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// botWatchFile is the on-disk shape.
type botWatchFile struct {
	Watches []botWatch `json:"watches"`
}

// botWatchResult is what chat_watch returns: whether the chat is now watched,
// whether this call added it, and how full the registry is.
type botWatchResult struct {
	ChatID   string `json:"chat_id"`
	Watching bool   `json:"watching"`
	Added    bool   `json:"added"`
	Watched  int    `json:"watched"`
	Limit    int    `json:"limit"`
}

// botWatchPath is the registry path inside one bot runtime root.
func botWatchPath(root string) string { return filepath.Join(root, botWatchFileName) }

// loadBotWatches reads the registry. A missing file is empty, and a corrupt
// one is treated as empty so a hand edit cannot stop the bot from watching
// anything at all.
func loadBotWatches(root string) ([]botWatch, error) {
	data, err := os.ReadFile(botWatchPath(root))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("app: read bot watches: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var file botWatchFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, nil
	}
	out := make([]botWatch, 0, len(file.Watches))
	for _, w := range file.Watches {
		w.ChatID = strings.TrimSpace(w.ChatID)
		w.ProjectID = strings.TrimSpace(w.ProjectID)
		w.BotID = strings.TrimSpace(w.BotID)
		if w.ChatID == "" {
			continue
		}
		out = append(out, w)
	}
	return out, nil
}

// writeBotWatches writes the registry atomically.
func writeBotWatches(root string, watches []botWatch) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("app: create bot runtime directory: %w", err)
	}
	data, err := json.MarshalIndent(botWatchFile{Watches: watches}, "", "  ")
	if err != nil {
		return fmt.Errorf("app: encode bot watches: %w", err)
	}
	path := botWatchPath(root)
	f, err := os.CreateTemp(filepath.Dir(path), ".watches-*")
	if err != nil {
		return fmt.Errorf("app: create bot watch file: %w", err)
	}
	tmp := f.Name()
	cleanup := func() {
		f.Close()
		os.Remove(tmp)
	}
	if err := f.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("app: set bot watch permissions: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("app: write bot watches: %w", err)
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("app: sync bot watches: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("app: close bot watches: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("app: install bot watches: %w", err)
	}
	return nil
}

// registerBotWatch adds chatID to one bot's registry. It is idempotent per
// chat: a second registration reports Watching with Added=false and writes
// nothing. The cap is checked only for a new chat, so an existing watch never
// fails because other watches filled the registry.
func registerBotWatch(root, projectID, botID, chatID string, now time.Time, limit int) (botWatchResult, error) {
	root = strings.TrimSpace(root)
	projectID = strings.TrimSpace(projectID)
	botID = strings.TrimSpace(botID)
	chatID = strings.TrimSpace(chatID)
	if root == "" {
		return botWatchResult{}, errors.New("app: bot runtime directory is unavailable")
	}
	if chatID == "" {
		return botWatchResult{}, errors.New("app: chat id is required")
	}
	if limit <= 0 {
		limit = BotWatchLimit
	}
	watches, err := loadBotWatches(root)
	if err != nil {
		return botWatchResult{}, err
	}
	// One registry serves the whole project, so both the idempotent answer
	// and the cap are per bot: two bots may watch the same chat, and one
	// bot's full registry does not refuse another bot's watch. A legacy entry
	// with no BotID belongs to the project's primary.
	owner := normalizeChatRef(botID)
	if owner == "" {
		owner = normalizeChatRef(projectID)
	}
	sameOwner := func(w botWatch) bool {
		stored := normalizeChatRef(w.BotID)
		if stored == "" {
			stored = normalizeChatRef(w.ProjectID)
		}
		if stored == "" {
			stored = normalizeChatRef(projectID)
		}
		return stored == owner
	}
	for _, w := range watches {
		if w.ChatID == chatID && sameOwner(w) {
			return botWatchResult{ChatID: chatID, Watching: true, Added: false,
				Watched: botWatchCount(watches, sameOwner), Limit: limit}, nil
		}
	}
	if count := botWatchCount(watches, sameOwner); count >= limit {
		return botWatchResult{ChatID: chatID, Watching: false, Added: false,
				Watched: count, Limit: limit},
			fmt.Errorf("app: already watching %d chats; the limit is %d", count, limit)
	}
	watches = append(watches, botWatch{ChatID: chatID, ProjectID: projectID,
		BotID: botID, CreatedAt: now.UTC()})
	if err := writeBotWatches(root, watches); err != nil {
		return botWatchResult{}, err
	}
	return botWatchResult{ChatID: chatID, Watching: true, Added: true,
		Watched: botWatchCount(watches, sameOwner), Limit: limit}, nil
}

// botWatchCount counts one bot's entries, so the cap and the reported total
// describe that bot rather than every bot sharing the project registry.
func botWatchCount(watches []botWatch, match func(botWatch) bool) int {
	n := 0
	for _, w := range watches {
		if match(w) {
			n++
		}
	}
	return n
}
