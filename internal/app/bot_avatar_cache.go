package app

import "github.com/egoist/mygo/ui"

// botAvatarEntry is one cached avatar. loaded distinguishes "not looked up
// yet" from a resolved missing or corrupt file: exists reports the file's
// presence, src is nil when it is missing or cannot be decoded. loading marks
// a background read in flight, so a frame starts it at most once.
type botAvatarEntry struct {
	src     ui.ImageSource
	exists  bool
	loaded  bool
	loading bool
}

// botAvatarStore is the decoded-avatar cache keyed by resolved path.
type botAvatarStore struct {
	files map[string]botAvatarEntry
}

// customBotAvatar returns the decoded avatar and whether the file exists.
// A missing or corrupt file yields (nil, false) or (nil, true) instead of
// an error: the view draws its glyph and can still offer a reset. The result
// is cached per resolved path, including failures; the first frame starts the
// read in the background and draws the default mark until it lands.
func (a *App) customBotAvatar(projectID, botID string) (ui.ImageSource, bool) {
	e := a.loadBotAvatar(projectID, botID)
	return e.src, e.exists
}

// botAvatarFileExists reports whether avatar.png is present, using the same
// cache as customBotAvatar.
func (a *App) botAvatarFileExists(projectID, botID string) bool {
	return a.loadBotAvatar(projectID, botID).exists
}

// invalidateBotAvatar drops the cached decode for one bot, so the next frame
// reloads it.
func (a *App) invalidateBotAvatar(projectID, botID string) {
	path, err := botAvatarPath(projectID, botID)
	if err != nil {
		return
	}
	delete(a.botAvatars.files, path)
}

// loadBotAvatar resolves one path and reads it at most once. With a UI thread
// to deliver to, the read and decode run in the background and the frame
// keeps the default mark; without one (tests, headless), the read completes
// inline because there is no frame to wait on.
func (a *App) loadBotAvatar(projectID, botID string) botAvatarEntry {
	path, err := botAvatarPath(projectID, botID)
	if err != nil {
		return botAvatarEntry{loaded: true}
	}
	if e, ok := a.botAvatars.files[path]; ok && (e.loaded || e.loading) {
		return e
	}
	if a.botAvatars.files == nil {
		a.botAvatars.files = make(map[string]botAvatarEntry)
	}
	if a.post == nil && a.frames == nil && a.win == nil {
		e := botAvatarEntryFor(path)
		a.botAvatars.files[path] = e
		return e
	}
	a.botAvatars.files[path] = botAvatarEntry{loading: true}
	go func() {
		e := botAvatarEntryFor(path)
		a.submit(func() {
			if cur, ok := a.botAvatars.files[path]; ok && cur.loading {
				a.botAvatars.files[path] = e
			}
		})
	}()
	return botAvatarEntry{}
}

// botAvatarEntryFor reads and decodes one avatar file. It performs disk I/O
// and the decode, so it belongs off the UI thread.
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
