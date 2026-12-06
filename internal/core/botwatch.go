package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// BotWatchLimit is how many chats one bot may watch at once.
const BotWatchLimit = 8

const botWatchFileName = "watches.json"

// BotWatch is one registered chat. ProjectID and BotID are kept so a shared
// runtime directory can never make one bot claim another's watch.
type BotWatch struct {
	ChatID    string    `json:"chat_id"`
	ProjectID string    `json:"project_id"`
	BotID     string    `json:"bot_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type botWatchFile struct {
	Watches []BotWatch `json:"watches"`
}

// BotWatchResult is what chat_watch returns: whether the chat is now watched,
// whether this call added it, and how full the registry is.
type BotWatchResult struct {
	ChatID   string `json:"chat_id"`
	Watching bool   `json:"watching"`
	Added    bool   `json:"added"`
	Watched  int    `json:"watched"`
	Limit    int    `json:"limit"`
}

// BotWatchPath is the registry path inside one bot runtime root.
func BotWatchPath(root string) string { return filepath.Join(root, botWatchFileName) }

// LoadBotWatches reads the registry. A missing file is empty, and a corrupt
// one is treated as empty so a hand edit cannot stop the bot from watching
// anything at all.
func LoadBotWatches(root string) ([]BotWatch, error) {
	data, err := os.ReadFile(BotWatchPath(root))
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
	out := make([]BotWatch, 0, len(file.Watches))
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

// WriteBotWatches writes the registry atomically.
func WriteBotWatches(root string, watches []BotWatch) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("app: create bot runtime directory: %w", err)
	}
	data, err := json.MarshalIndent(botWatchFile{Watches: watches}, "", "  ")
	if err != nil {
		return fmt.Errorf("app: encode bot watches: %w", err)
	}
	path := BotWatchPath(root)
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

var botWatchMu sync.Mutex

// RegisterBotWatch adds chatID to one bot's registry. It is idempotent per
// chat: a second registration reports Watching with Added=false and writes
// nothing. The cap is checked only for a new chat, so an existing watch never
// fails because other watches filled the registry.
func RegisterBotWatch(root, projectID, botID, chatID string, now time.Time, limit int) (BotWatchResult, error) {
	root = strings.TrimSpace(root)
	projectID = strings.TrimSpace(projectID)
	botID = strings.TrimSpace(botID)
	chatID = strings.TrimSpace(chatID)
	if root == "" {
		return BotWatchResult{}, errors.New("app: bot runtime directory is unavailable")
	}
	if chatID == "" {
		return BotWatchResult{}, errors.New("app: chat id is required")
	}
	if limit <= 0 {
		limit = BotWatchLimit
	}
	botWatchMu.Lock()
	defer botWatchMu.Unlock()
	watches, err := LoadBotWatches(root)
	if err != nil {
		return BotWatchResult{}, err
	}
	owner := NormalizeChatRef(botID)
	if owner == "" {
		owner = NormalizeChatRef(projectID)
	}
	sameOwner := func(w BotWatch) bool {
		stored := NormalizeChatRef(w.BotID)
		if stored == "" {
			stored = NormalizeChatRef(w.ProjectID)
		}
		if stored == "" {
			stored = NormalizeChatRef(projectID)
		}
		return stored == owner
	}
	for _, w := range watches {
		if w.ChatID == chatID && sameOwner(w) {
			return BotWatchResult{ChatID: chatID, Watching: true, Added: false,
				Watched: botWatchCount(watches, sameOwner), Limit: limit}, nil
		}
	}
	if count := botWatchCount(watches, sameOwner); count >= limit {
		return BotWatchResult{ChatID: chatID, Watching: false, Added: false,
				Watched: count, Limit: limit},
			fmt.Errorf("app: already watching %d chats; the limit is %d", count, limit)
	}
	watches = append(watches, BotWatch{ChatID: chatID, ProjectID: projectID,
		BotID: botID, CreatedAt: now.UTC()})
	if err := WriteBotWatches(root, watches); err != nil {
		return BotWatchResult{}, err
	}
	return BotWatchResult{ChatID: chatID, Watching: true, Added: true,
		Watched: botWatchCount(watches, sameOwner), Limit: limit}, nil
}

func botWatchCount(watches []BotWatch, match func(BotWatch) bool) int {
	n := 0
	for _, w := range watches {
		if match(w) {
			n++
		}
	}
	return n
}

func CountBotWatches(watches []BotWatch, projectID, botID string) int {
	owner := NormalizeChatRef(botID)
	if owner == "" {
		owner = NormalizeChatRef(projectID)
	}
	n := 0
	for _, w := range watches {
		stored := NormalizeChatRef(w.BotID)
		if stored == "" {
			stored = NormalizeChatRef(w.ProjectID)
		}
		if stored == "" {
			stored = NormalizeChatRef(projectID)
		}
		if stored == owner {
			n++
		}
	}
	return n
}

// NormalizeChatRef trims a chat reference (bot_id, parent_chat). The
// reference is not resolved here: a dangling id must survive a read so the UI
// can still show the chat it was written on.
func NormalizeChatRef(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}
