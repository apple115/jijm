package app

import (
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const (
	botAvatarPickLabel  = "更换形象…"
	botAvatarResetLabel = "恢复默认形象"

	botAvatarPickTitle = "更换形象"
)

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

func (a *App) resetBotAvatar(projectID, botID string) {
	if _, err := removeBotAvatar(projectID, botID); err != nil {
		a.notify("恢复默认形象失败："+err.Error(), true)
		return
	}
	a.invalidateBotAvatar(projectID, botID)
}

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
