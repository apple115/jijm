package app

import (
	"fmt"
	"strings"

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
	// returnToGroup keeps the whiteboard main group on screen after the Bot
	// is created instead of opening the new Bot chat.
	returnToGroup bool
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
	if len([]rune(name)) > botNameMaxRunes {
		d.err = fmt.Sprintf("名称最多 %d 个字符", botNameMaxRunes)
		return
	}
	_, chat, err := a.CreateBotWithOptions(d.projectID, name, d.instructions, d.model)
	if err != nil {
		d.err = err.Error()
		return
	}
	stay := d.returnToGroup
	a.newBotDialog = newBotDialogState{}
	if stay {
		// The whiteboard keeps its main group on screen; the new Bot is
		// available to @/target selection without a page switch.
		return
	}
	a.selectChat(chat.ID)
}

func (a *App) newBotDialogView(c *ui.Context) {
	d := &a.newBotDialog
	ui.Modal(c, &d.open, func() {
		dialogBody(c, dialogWidthForm, func() {
			t := c.Theme()
			dialogHeader(c, jui.IconBot, "新建 Bot", "为当前项目创建一个独立分工与记忆的 Bot", "cancel new bot", a.cancelNewBotDialog)

			if project, ok := a.projectByID(d.projectID); ok {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "项目").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Shrink(0)
					ui.Text(c, project.Name).FontSize(textSize(textInterface, -0.5)).
						TextColor(t.Text).SingleLine().Tooltip(project.Path)
				})
			}

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "名称（可选）").FontSize(textSize(textInterface, -0.5)).FontWeight(500).TextColor(t.TextMuted)
				in := ui.TextInput(c, &d.name).Label("new bot name").
					Placeholder("留空则自动命名为 Bot 2 / Bot 3…").FillWidth().AutoFocus()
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
					ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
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
