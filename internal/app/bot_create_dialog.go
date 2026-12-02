package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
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
	if projectID == "" {
		return
	}
	a.newBotDialog = newBotDialogState{
		open:      true,
		projectID: projectID,
	}
}

func (a *App) cancelNewBotDialog() {
	a.newBotDialog = newBotDialogState{}
}

func (a *App) confirmNewBotDialog() {
	d := &a.newBotDialog
	name := cleanName(d.name)
	if name == "" {
		d.err = "名称不能为空"
		return
	}
	if len([]rune(name)) > botNameMaxRunes {
		d.err = fmt.Sprintf("名称最多 %d 个字符", botNameMaxRunes)
		return
	}
	_, chat, err := a.CreateBotWithOptions(d.projectID, name, d.instructions, d.model)
	if err != nil {
		d.err = err.Error()
		return
	}
	a.newBotDialog = newBotDialogState{}
	a.selectChat(chat.ID)
}

func (a *App) newBotDialogView(c *ui.Context) {
	d := &a.newBotDialog
	ui.Modal(c, &d.open, func() {
		dialogBody(c, dialogWidthForm, func() {
			t := c.Theme()
			dialogHeader(c, iconBot, "新建 Bot", "为当前项目创建一个独立分工与记忆的 Bot", "cancel new bot", a.cancelNewBotDialog)

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "名称").FontSize(textSize(textInterface, -0.5)).FontWeight(500).TextColor(t.TextMuted)
				in := ui.TextInput(c, &d.name).Label("new bot name").
					Placeholder("例如：iOS Bot / 后端 Bot / 发版 Bot").FillWidth().AutoFocus()
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter {
						a.confirmNewBotDialog()
						return true
					}
					return false
				})
			})

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "职责说明（可选）").FontSize(textSize(textInterface, -0.5)).FontWeight(500).TextColor(t.TextMuted)
				ui.TextArea(c, &d.instructions).Label("new bot instructions").
					Placeholder("描述这个 Bot 负责的模块、边界和工作偏好").
					FillWidth().Height(96)
			})

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "模型（可选）").FontSize(textSize(textInterface, -0.5)).FontWeight(500).TextColor(t.TextMuted)
				ui.TextInput(c, &d.model).Label("new bot model").
					Placeholder("留空则沿用默认模型").FillWidth()
			})

			if d.err != "" {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
					ui.Text(c, d.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
						SingleLine().MinWidth(0).Grow(1)
				})
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				actionButton(c, actionNeutral, "取消", "cancel new bot", "取消并关闭", false, a.cancelNewBotDialog)
				actionButton(c, actionPrimary, "创建", "confirm new bot", "创建并打开 Bot", false, a.confirmNewBotDialog)
			})
		})
	})
}
