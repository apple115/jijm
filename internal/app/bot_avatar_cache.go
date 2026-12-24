package app

import (
	"sync"

	"github.com/egoist/mygo/ui"
)

type botAvatarEntry struct {
	src     ui.ImageSource
	exists  bool
	loaded  bool
	loading bool
}

type botAvatarStore struct {
	mu    sync.Mutex
	files map[string]botAvatarEntry
}

func (a *App) customBotAvatar(projectID, botID string) (ui.ImageSource, bool) {
	e := a.loadBotAvatar(projectID, botID)
	return e.src, e.exists
}

func (a *App) botAvatarFileExists(projectID, botID string) bool {
	return a.loadBotAvatar(projectID, botID).exists
}

func (a *App) invalidateBotAvatar(projectID, botID string) {
	path, err := botAvatarPath(projectID, botID)
	if err != nil {
		return
	}
	a.botAvatars.mu.Lock()
	delete(a.botAvatars.files, path)
	a.botAvatars.mu.Unlock()
}

func (a *App) loadBotAvatar(projectID, botID string) botAvatarEntry {
	path, err := botAvatarPath(projectID, botID)
	if err != nil {
		return botAvatarEntry{loaded: true}
	}
	a.botAvatars.mu.Lock()
	if e, ok := a.botAvatars.files[path]; ok && (e.loaded || e.loading) {
		a.botAvatars.mu.Unlock()
		return e
	}
	if a.botAvatars.files == nil {
		a.botAvatars.files = make(map[string]botAvatarEntry)
	}
	if a.post == nil && a.frames == nil && a.win == nil {
		e := botAvatarEntryFor(path)
		a.botAvatars.files[path] = e
		a.botAvatars.mu.Unlock()
		return e
	}
	a.botAvatars.mu.Unlock()
	a.startBotAvatarLoad(path)
	return botAvatarEntry{}
}

func botAvatarEntryFor(path string) botAvatarEntry {
	data, exists := readBotAvatarFile(path)
	e := botAvatarEntry{loaded: true, exists: exists}
	if data != nil && len(data) <= botAvatarMaxBytes {
		if src, err := ui.DecodeImage(data); err == nil {
			e.src = src
		}
	}
	return e
}
