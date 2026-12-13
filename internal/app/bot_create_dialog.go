package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type newBotDialogState struct {
	open         bool
	projectID    string
	name         string
	instructions string
	model        string
	err          string
}

func (a *App) openNewBotDialog(projectID string) {
	projectID = strings.TrimSpace(projectID)
	a.newBotDialog = newBotDialogState{
		open:      true,
		projectID: projectID,
	}
	a.publishUI()
}

func (a *App) cancelNewBotDialog() {
	a.newBotDialog = newBotDialogState{}
	a.publishUI()
}

func (a *App) confirmNewBotDialog() {
	d := &a.newBotDialog
	name := cleanName(d.name)
	if len([]rune(name)) > botNameMaxRunes {
		d.err = fmt.Sprintf("名称最多 %d 个字符", botNameMaxRunes)
		a.publishUI()
		return
	}
	var chat Chat
	var err error
	if d.projectID == "" {
		_, chat, err = a.createStandaloneBot(name, d.instructions, d.model)
	} else {
		_, chat, err = a.CreateBotWithOptions(d.projectID, name, d.instructions, d.model)
	}
	if err != nil {
		d.err = err.Error()
		a.publishUI()
		return
	}
	a.newBotDialog = newBotDialogState{}
	a.selectChat(chat.ID)
	a.publishUI()
}

func (a *App) newBotDialogView() {
	d := &a.newBotDialog
	errText := sel(a, func() string { return a.newBotDialog.err })
	ui.Dialog(a.bindBool(&d.open), func(panel ui.Element) {
		dialogBody(dialogWidthForm, func() {
			title, subtitle := "新建 Bot", "为当前项目创建一个独立分工与记忆的 Bot"
			if d.projectID == "" {
				title, subtitle = "新建独立 Bot", "不属于任何项目；创建后再把项目交给它负责"
			}
			dialogHeader(jui.IconBot, title, subtitle, "cancel new bot", a.cancelNewBotDialog)

			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text("名称（可选）").Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.TextInput(a.bindString(&d.name)).
					Placeholder("留空则自动命名为 Bot 2 / Bot 3…").
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEnter {
							a.confirmNewBotDialog()
							return true
						}
						return false
					}).
					Label("new bot name").
					Style(s.Width(s.Fill)).AutoFocus()
			})

			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text("职责说明（可选）").Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.TextArea(a.bindString(&d.instructions)).
					Placeholder("描述这个 Bot 负责的模块、边界和工作偏好").
					Label("new bot instructions").
					Style(s.Width(s.Fill), s.Height(96))
			})

			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text("模型（可选）").Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.TextInput(a.bindString(&d.model)).
					Placeholder("留空则沿用默认模型").
					Label("new bot model").
					Style(s.Width(s.Fill))
			})

			ui.Show(func() bool { return errText.Get() != "" }, func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoShrink(true))
					ui.Text(func() string { return errText.Get() }).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
				actionButton(actionNeutral, "取消", "cancel new bot", "取消并关闭", false, a.cancelNewBotDialog)
				actionButton(actionPrimary, "创建", "confirm new bot", "创建并打开 Bot", false, a.confirmNewBotDialog)
			})
		})
	})
}
