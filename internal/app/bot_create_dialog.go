package app

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type newBotDialogState struct {
	open         bool
	name         string
	instructions string
	model        string
	err          string
	submitting   bool
}

func (a *App) openNewBotDialog(_ string) {
	a.newBotDialog = newBotDialogState{open: true}
	a.publishUI()
}

func (a *App) cancelNewBotDialog() {
	a.newBotDialog = newBotDialogState{}
	a.publishUI()
}

func (a *App) confirmNewBotDialog() {
	d := &a.newBotDialog
	if d.submitting {
		return
	}
	name := cleanName(d.name)
	if len([]rune(name)) > botNameMaxRunes {
		d.err = fmt.Sprintf("名称最多 %d 个字符", botNameMaxRunes)
		a.publishUI()
		return
	}
	d.err = ""
	d.submitting = true
	a.publishUI()
	instructions, model := d.instructions, d.model
	a.submitStandaloneBot(name, instructions, model, func(chat Chat, err error) {
		if err != nil {
			a.newBotDialog.err = err.Error()
			a.newBotDialog.submitting = false
			a.publishUI()
			return
		}
		a.newBotDialog = newBotDialogState{}
		a.selectChat(chat.ID)
		a.publishUI()
	})
}

func (a *App) newBotDialogView() {
	d := &a.newBotDialog
	errText := sel(a, func() string { return a.newBotDialog.err })
	// A phone is narrower than the form preset: clamp to the window (the
	// dialog rebuilds on open, so the width is the one it opens at) instead
	// of spilling the fields off both edges.
	width := dialogWidthForm
	if sz := ui.Current().Size().Peek(); sz.Width > 32 {
		width = min(width, sz.Width-32)
	}
	ui.Dialog(a.bindBool(&d.open), func(panel ui.Element) {
		panel.Style(jui.DialogMotion())
		dialogBody(width, func() {
			dialogHeader(jui.IconBot, "新建独立 Bot", "不属于任何项目；创建后再把项目交给它负责", "cancel new bot", a.cancelNewBotDialog)

			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
				ui.Text("名称（可选）").Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.TextInput(a.bindString(&d.name)).
					Placeholder("留空则自动命名为 Bot").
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

			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
				ui.Text("职责说明（可选）").Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.TextArea(a.bindString(&d.instructions)).
					Placeholder("描述这个 Bot 负责的模块、边界和工作偏好").
					Label("new bot instructions").
					Style(s.Width(s.Fill), s.Height(96))
			})

			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
				ui.Text("模型（可选）").Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.TextInput(a.bindString(&d.model)).
					Placeholder("留空则沿用默认模型").
					Label("new bot model").
					Style(s.Width(s.Fill))
			})

			ui.Show(func() bool { return errText.Get() != "" }, func() {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoShrink(true))
					ui.Text(func() string { return errText.Get() }).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
				actionButton(actionNeutral, "取消", "cancel new bot", "", false, a.cancelNewBotDialog)
				actionButton(actionPrimary, "创建", "confirm new bot", "", d.submitting || errText.Get() != "", a.confirmNewBotDialog)
			})
		})
	})
}
