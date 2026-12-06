package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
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

// resetBotAvatar removes one bot's picture and falls back to the default
// robot immediately. The removal is idempotent, so a second reset is quiet.
func (a *App) resetBotAvatar(projectID, botID string) {
	if _, err := removeBotAvatar(projectID, botID); err != nil {
		a.notify("恢复默认形象失败："+err.Error(), true)
		return
	}
	a.invalidateBotAvatar(projectID, botID)
}

// botAvatarGlyph draws the decoded avatar (custom photo or pixel robot) inside
// an already-styled container, falling back to the vector icon if decoding
// failed.
func botAvatarGlyph(c *ui.Context, size, radius, iconSize float32, src ui.ImageSource, custom bool) {
	t := c.Theme()
	if src == nil {
		ui.Icon(c, jui.IconBot).FontSize(iconSize).TextColor(t.TextMuted)
		return
	}
	if custom {
		ui.Image(c, src).Width(size - 1).Height(size - 1).Fit(ui.Cover).Radius(max(0, radius-0.5))
		return
	}
	ui.Image(c, src).Width(size - 2).Height(size - 2).Fit(ui.Contain).Radius(max(0, radius-1))
}

// botHeaderAvatar is the header's 28 DIP rounded-square bot mark, larger than
// the board and sidebar glyphs because it names the whole page. It is also
// the one place the picture changes: a click opens the two menu items.
func (a *App) botHeaderAvatar(c *ui.Context, projectID, botID string) {
	t := c.Theme()
	src, custom := a.botAvatarSource(t, projectID, botID)
	b := ui.ButtonBase(c).Size(28, 28).Radius(8.5).Background(t.Surface).
		BorderWidth(0.5).BorderColor(t.Border).Center().
		Label("bot header avatar").Tooltip(botAvatarPickTitle)
	b.Children(func() {
		botAvatarGlyph(c, 28, 8.5, 14, src, custom)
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
