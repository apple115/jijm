package app

import "errors"

// runBotAvatarPick runs the pick and the save off the UI thread. A test
// swaps it for one that runs the work inline.
var runBotAvatarPick = func(fn func()) { go fn() }

// botAvatarErrorText names a failed save. The store's own PNG/JPEG and size
// refusals are written for the person and pass through; anything else is a
// file JIJM could not read, and the raw system error would only name a path.
func botAvatarErrorText(err error) string {
	if errors.Is(err, errBotAvatarFormat) || errors.Is(err, errBotAvatarLarge) {
		return err.Error()
	}
	return "无法读取图片"
}

// pickBotAvatar replaces one bot's picture. The ids and the window are
// captured when the click happens, the dialog and the file read run off the
// UI thread, and only the result's installation comes back to it. There is
// no early return without a window: a headless host still runs the picker
// seam, and the save is the part that matters.
func (a *App) pickBotAvatar(projectID, botID string) {
	win := a.win
	runBotAvatarPick(func() {
		path, err := pickBotAvatarPath(win)
		if err != nil {
			a.submit(func() { a.notify("更换形象失败："+err.Error(), true) })
			return
		}
		if path == "" {
			// The dialog was dismissed: the quiet answer, with no toast.
			return
		}
		if err := saveBotAvatarFile(projectID, botID, path); err != nil {
			a.submit(func() {
				a.notify("更换形象失败："+botAvatarErrorText(err), true)
			})
			return
		}
		// The picture is already on disk; the next frame draws it.
		a.submit(func() { a.invalidateBotAvatar(projectID, botID) })
	})
}

// startBotAvatarLoad reads and decodes one avatar file off the UI thread and
// installs the result through submit. One load per path is in flight at a
// time.
func (a *App) startBotAvatarLoad(path string) {
	a.botAvatars.mu.Lock()
	a.botAvatars.files[path] = botAvatarEntry{loading: true}
	a.botAvatars.mu.Unlock()
	go func() {
		e := botAvatarEntryFor(path)
		a.submit(func() {
			a.botAvatars.mu.Lock()
			if cur, ok := a.botAvatars.files[path]; ok && cur.loading {
				a.botAvatars.files[path] = e
			}
			a.botAvatars.mu.Unlock()
		})
	}()
}
