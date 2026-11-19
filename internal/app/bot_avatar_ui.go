package app

import (
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The avatar's person-facing controls: the picker that replaces a bot's
// picture and the reset that takes it back. Both are one menu item on the
// header, and both leave the store responsible for decoding, cropping and
// writing — this file only moves a path to it and refreshes the screen.
const (
	// botAvatarPickLabel and botAvatarResetLabel are the header menu's two
	// items. They are constants because the tests and the accessibility
	// tree read exactly these words.
	botAvatarPickLabel  = "更换形象…"
	botAvatarResetLabel = "恢复默认形象"
	// botAvatarPickTitle is the file dialog's title, and its filter names
	// the two formats the store decodes.
	botAvatarPickTitle = "更换形象"
)

// pickBotAvatarPath is the native file dialog. It is a variable so a test
// can answer without a window; production passes the app's own.
var pickBotAvatarPath = func(win *mygo.Window) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:   win,
		Title:    botAvatarPickTitle,
		Multiple: false,
		Filters: []mygo.FileFilter{
			{Name: "图片", Extensions: []string{"png", "jpg", "jpeg"}},
		},
	})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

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

// resetBotAvatar removes one bot's picture and falls back to the default
// robot immediately. The removal is idempotent, so a second reset is quiet.
func (a *App) resetBotAvatar(projectID, botID string) {
	if _, err := removeBotAvatar(projectID, botID); err != nil {
		a.notify("恢复默认形象失败："+err.Error(), true)
		return
	}
	a.invalidateBotAvatar(projectID, botID)
}

// botHeaderAvatar is the header's 26 DIP circular bot mark, larger than
// the board and sidebar glyphs because it names the whole page. It is also
// the one place the picture changes: a click opens the two menu items.
func (a *App) botHeaderAvatar(c *ui.Context, projectID, botID string) {
	t := c.Theme()
	src, _ := a.botAvatarSource(t, projectID, botID)
	b := ui.ButtonBase(c).Size(26, 26).Radius(13).Background(t.Surface).
		BorderWidth(0.5).BorderColor(t.Border).Center().
		Label("bot header avatar").Tooltip(botAvatarPickTitle)
	b.Children(func() {
		if src == nil {
			ui.Icon(c, iconBot).FontSize(13).TextColor(t.TextMuted)
			return
		}
		ui.Image(c, src).Width(25).Height(25).Fit(ui.Cover).Radius(12.5)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(botAvatarPickLabel).Chosen() {
			a.pickBotAvatar(projectID, botID)
		}
		if a.botAvatarFileExists(projectID, botID) {
			m.Separator()
			if m.Item(botAvatarResetLabel).Chosen() {
				a.resetBotAvatar(projectID, botID)
			}
		}
	})
}
