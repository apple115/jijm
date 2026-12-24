package app

import "errors"

var runBotAvatarPick = func(fn func()) { go fn() }

func botAvatarErrorText(err error) string {
	if errors.Is(err, errBotAvatarFormat) || errors.Is(err, errBotAvatarLarge) {
		return err.Error()
	}
	return "无法读取图片"
}

func (a *App) pickBotAvatar(projectID, botID string) {
	win := a.win
	runBotAvatarPick(func() {
		path, err := pickBotAvatarPath(win)
		if err != nil {
			a.submit(func() { a.notify("更换形象失败："+err.Error(), true) })
			return
		}
		if path == "" {

			return
		}
		if err := saveBotAvatarFile(projectID, botID, path); err != nil {
			a.submit(func() {
				a.notify("更换形象失败："+botAvatarErrorText(err), true)
			})
			return
		}

		a.submit(func() { a.invalidateBotAvatar(projectID, botID) })
	})
}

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
