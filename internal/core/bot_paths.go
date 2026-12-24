package core

import (
	"errors"
	"path/filepath"
	"strings"
)

const (
	BotMemoryDirName = "memory"

	BotRuntimeDirName = "bot"

	BotRuntimeDBFileName = "bot.db"
)

func SettingsBaseDir() (settings, dir string, err error) {
	settings = SettingsPath()
	if settings == "" {
		return "", "", errors.New("app: no settings directory is available")
	}
	return settings, filepath.Dir(settings), nil
}

type BotPaths struct {
	Settings   string
	Root       string
	MemoryRoot string
	BotRoot    string
}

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

func BotMemoryRoot() (string, error) {
	_, root, err := SettingsBaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, BotMemoryDirName), nil
}

func BotRuntimeRoot(projectID string) (string, error) {
	return BotRuntimeRootFor(projectID, projectID)
}

func BotRuntimeRootFor(projectID, botID string) (string, error) {
	paths, err := BotSettingsPaths(projectID, botID)
	if err != nil {
		return "", err
	}
	return paths.BotRoot, nil
}
