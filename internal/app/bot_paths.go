package app

import (
	"errors"
	"path/filepath"
	"strings"
)

// The bot's settings-dir layout. Everything the bot owns on disk lives under
// the same base directory the app already uses for settings and local
// documents; nothing here invents a second root.
//
//	memory/                                                  curated memory
//	memory/projects/<project_id>/history/index.sqlite         raw-history index
//	bot/projects/<project_id>/                               run state, inbox,
//	                                                         timers, outbox
//
// The design fixes these paths in docs/project-bot.md 5.2 and 7.
const (
	// BotMemoryDirName is the memory root under the settings directory.
	BotMemoryDirName = "memory"
	// BotRuntimeDirName is the bot runtime root under the settings directory.
	BotRuntimeDirName = "bot"
	// BotHistoryIndexFile is the raw-history index inside a project's memory.
	BotHistoryIndexFile = "index.sqlite"
)

// settingsBaseDir is the directory the settings file lives in. It is the base
// for everything jijm keeps beside its settings, so JIJM_SETTINGS moves all of
// it together.
func settingsBaseDir() (settings, dir string, err error) {
	settings = settingsPath()
	if settings == "" {
		return "", "", errors.New("app: no settings directory is available")
	}
	return settings, filepath.Dir(settings), nil
}

// BotPaths is the resolved settings-dir layout for one project's bot. Every
// field is absolute; Settings is the settings file itself, so a caller can see
// which file the rest was derived from.
type BotPaths struct {
	Settings     string
	Root         string
	MemoryRoot   string
	BotRoot      string
	HistoryIndex string
}

// BotSettingsPaths resolves the bot layout for a project. The base directory is
// the settings file's directory, so JIJM_SETTINGS (or the default per-user
// config file) moves the whole layout with it. An empty settings path or an
// unusable project id is an error rather than a path in the wrong place.
func BotSettingsPaths(projectID string) (BotPaths, error) {
	projectID = strings.TrimSpace(projectID)
	if err := validateBotProjectID(projectID); err != nil {
		return BotPaths{}, err
	}
	settings, root, err := settingsBaseDir()
	if err != nil {
		return BotPaths{}, err
	}
	memoryRoot := filepath.Join(root, BotMemoryDirName)
	return BotPaths{
		Settings:     settings,
		Root:         root,
		MemoryRoot:   memoryRoot,
		BotRoot:      filepath.Join(root, BotRuntimeDirName, "projects", projectID),
		HistoryIndex: filepath.Join(memoryRoot, "projects", projectID, "history", BotHistoryIndexFile),
	}, nil
}

// BotMemoryRoot is <settings>/memory, the root the memory store opens.
func BotMemoryRoot() (string, error) {
	_, root, err := settingsBaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, BotMemoryDirName), nil
}

// BotRuntimeRoot is <settings>/bot/projects/<project_id>, the directory the
// bot runtime keeps its inbox, timers, run records and outbox in.
func BotRuntimeRoot(projectID string) (string, error) {
	paths, err := BotSettingsPaths(projectID)
	if err != nil {
		return "", err
	}
	return paths.BotRoot, nil
}

// HistoryIndexPath is
// <settings>/memory/projects/<project_id>/history/index.sqlite, the rebuildable
// raw-history index. It is a derived file: deleting it loses only speed.
func HistoryIndexPath(projectID string) (string, error) {
	paths, err := BotSettingsPaths(projectID)
	if err != nil {
		return "", err
	}
	return paths.HistoryIndex, nil
}
