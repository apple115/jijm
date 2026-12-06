package core

import (
	"errors"
	"path/filepath"
	"strings"
)

// The bot's settings-dir layout. Everything the bot owns on disk lives under
// the same base directory the app already uses for settings and local
// documents; nothing here invents a second root.
//
//	memory/                                        curated memory
//	bot/projects/<project_id>/                     run state, inbox, timers,
//	                                               outbox
//
// The design fixes these paths in docs/project-bot.md 5.2 and 7.
const (
	// BotMemoryDirName is the memory root under the settings directory.
	BotMemoryDirName = "memory"
	// BotRuntimeDirName is the bot runtime root under the settings directory.
	BotRuntimeDirName = "bot"
	// BotRuntimeDBFileName is the SQLite database inside a bot runtime root.
	BotRuntimeDBFileName = "bot.db"
)

// SettingsBaseDir is the directory the settings file lives in. It is the base
// for everything jijm keeps beside its settings, so JIJM_SETTINGS moves all of
// it together.
func SettingsBaseDir() (settings, dir string, err error) {
	settings = SettingsPath()
	if settings == "" {
		return "", "", errors.New("app: no settings directory is available")
	}
	return settings, filepath.Dir(settings), nil
}

// BotPaths is the resolved settings-dir layout for one bot. Every field is
// absolute; Settings is the settings file itself, so a caller can see which
// file the rest was derived from. BotRoot is the bot's own runtime directory:
// the project root for the primary bot, projects/<project>/bots/<bot> for any
// other one.
type BotPaths struct {
	Settings   string
	Root       string
	MemoryRoot string
	BotRoot    string
}

// BotSettingsPaths resolves the bot layout for one bot. The base directory is
// the settings file's directory, so JIJM_SETTINGS (or the default per-user
// config file) moves the whole layout with it. An empty settings path or an
// unusable project or bot id is an error rather than a path in the wrong place.
//
// An empty botID or the project's own id names the primary bot, which keeps
// the legacy project directory; every other bot is rooted under
// projects/<project_id>/bots/<bot_id>.
func BotSettingsPaths(projectID, botID string) (BotPaths, error) {
	projectID = strings.TrimSpace(projectID)
	if err := ValidateBotProjectID(projectID); err != nil {
		return BotPaths{}, err
	}
	botID = strings.TrimSpace(botID)
	projectRoot := projectID
	if botID != "" && botID != projectID {
		if err := ValidateBotID(botID); err != nil {
			return BotPaths{}, err
		}
	}
	settings, root, err := SettingsBaseDir()
	if err != nil {
		return BotPaths{}, err
	}
	memoryRoot := filepath.Join(root, BotMemoryDirName)
	botRoot := filepath.Join(root, BotRuntimeDirName, "projects", projectRoot)
	if botID != "" && botID != projectID {
		botRoot = filepath.Join(botRoot, "bots", botID)
	}
	return BotPaths{
		Settings:   settings,
		Root:       root,
		MemoryRoot: memoryRoot,
		BotRoot:    botRoot,
	}, nil
}

// BotMemoryRoot is <settings>/memory, the root the memory store opens.
func BotMemoryRoot() (string, error) {
	_, root, err := SettingsBaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, BotMemoryDirName), nil
}

// BotRuntimeRoot is <settings>/bot/projects/<project_id>, the directory the
// primary bot's runtime keeps its inbox, timers, run records and outbox in.
// It is the compatibility entry point for the primary bot.
func BotRuntimeRoot(projectID string) (string, error) {
	return BotRuntimeRootFor(projectID, projectID)
}

// BotRuntimeRootFor is one bot's runtime directory: the project root for the
// primary bot (an empty botID or the project id), and
// projects/<project_id>/bots/<bot_id> for every other bot.
func BotRuntimeRootFor(projectID, botID string) (string, error) {
	paths, err := BotSettingsPaths(projectID, botID)
	if err != nil {
		return "", err
	}
	return paths.BotRoot, nil
}
