package app

import (
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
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
func botAvatarGlyph(size, radius, iconSize float32, src ui.ImageSource, custom bool) {
	if src == nil {
		ui.Icon(jui.IconBot).Style(s.FontSize(iconSize), s.TextColor(s.Palette.TextMuted))
		return
	}
	if custom {
		ui.Image(func() ui.ImageSource { return src }).Fit(ui.Cover).Style(s.Width(size-1), s.Height(size-1), s.Radius(max(0, radius-0.5)))
		return
	}
	ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(size-2), s.Height(size-2), s.Radius(max(0, radius-1)))
}

// botAvatarView is the picture one header draws: the decoded source and
// whether it is the bot's own file, as a value sel can compare.
type botAvatarView struct {
	src    ui.ImageSource
	custom bool
}

func botAvatarViewEqual(x, y botAvatarView) bool {
	return x.custom == y.custom && x.src == y.src
}

func (a *App) botAvatarPicture(projectID, botID string) *ui.Memo[botAvatarView] {
	c := ui.Current()
	return selFunc(a, func() botAvatarView {
		src, custom := a.botAvatarSource(c.Theme(), projectID, botID)
		return botAvatarView{src: src, custom: custom}
	}, botAvatarViewEqual)
}

// botHeaderAvatar is the header's 28 DIP rounded-square bot mark, larger than
// the board and sidebar glyphs because it names the whole page. It is also
// the one place the picture changes: a click opens the two menu items.
func (a *App) botHeaderAvatar(projectID, botID string) {
	picture := a.botAvatarPicture(projectID, botID)
	b := ui.ButtonBase().Style(s.Width(28), s.Height(28), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("bot header avatar").Tooltip(botAvatarPickTitle)
	b.Children(func() {
		ui.Dynamic(func() {
			v := picture.Get()
			botAvatarGlyph(28, 8.5, 14, v.src, v.custom)
		})
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		m.Style(jui.MenuStyle())
		m.Item(botAvatarPickLabel).OnClick(func() {
			a.pickBotAvatar(projectID, botID)
		})
		if a.botAvatarFileExists(projectID, botID) {
			m.Separator()
			m.Item(botAvatarResetLabel).OnClick(func() {
				a.resetBotAvatar(projectID, botID)
				a.publishUI()
			})
		}
	})
}
