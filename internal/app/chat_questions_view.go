package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// questionMessage is the in-chat AskUserQuestion card: a header chip, the
// question, option rows, a free-text field per question, and one submit
// action. It never shows raw JSON or the approval buttons.
func (a *App) questionMessage(c *ui.Context, item ChatItem) {
	t := c.Theme()
	state := item.PermissionState
	if state == "" {
		state = permissionPending
	}
	border := t.Border
	if state == permissionPending {
		border = t.Accent
	}
	chat := a.active()
	ui.Row(c).Children(func() {
		ui.Column(c).Grow(1).MaxWidth(jui.ChatContentWidth).Padding(10, 12).Radius(10).
			Background(t.Surface).BorderWidth(0.5).BorderColor(border).Gap(8).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconHelp).FontSize(12).TextColor(t.Accent)
				ui.Text(c, "Claude 提问").FontSize(textSize(textInterface, 0)).TextColor(t.Text).Grow(1).SingleLine()
				ui.Text(c, permissionStateName(state)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			})
			for i, q := range item.Questions {
				if i > 0 {
					jui.Hairline(c, t.Border, false)
				}
				a.questionBlock(c, chat, item, i, q, state)
			}
			if item.PermissionError != "" {
				ui.Text(c, item.PermissionError).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine()
			}
			if state != permissionPending {
				return
			}
			ready := item.QuestionsReady()
			if !ready {
				ui.Text(c, "回答全部问题后提交").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			}
			submit := ui.ButtonBase(c.Key("question submit "+item.ID)).KeepFocus().Padding(5, 10).Radius(6).
				Label("question submit").Tooltip("把这些回答发给 Claude")
			submit.Disabled(!ready)
			submit.Children(func() {
				ui.Text(c, "提交").FontSize(textSize(textInterface, 0)).TextColor(t.Accent)
			})
			if submit.Hovered() && ready {
				submit.Background(t.SurfaceHover)
			}
			if ready && submit.Clicked() {
				a.submitQuestionAnswer(chat, item)
			}
		})
	})
}

// questionBlock draws one question. While pending it takes the selections;
// once settled it only shows the chosen answer.
func (a *App) questionBlock(c *ui.Context, chat *chatState, item ChatItem, index int, q ChatQuestion, state string) {
	t := c.Theme()
	ui.Column(c).Gap(5).Children(func() {
		if header := strings.TrimSpace(q.Header); header != "" {
			chip := ui.Row(c).Shrink(0).Padding(2, 6).Radius(4).Background(t.SurfaceHover).
				BorderWidth(0.5).BorderColor(t.Border)
			chip.Children(func() {
				ui.Text(c, header).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			})
		}
		ui.Text(c, q.Question).FontSize(textSize(textBody, 0)).TextColor(t.Text).FillWidth()
		if state != permissionPending {
			if answer := item.QuestionAnswers[q.Question]; answer != "" {
				ui.Text(c, answer).FontSize(textSize(textInterface, 0)).TextColor(t.Text).FillWidth()
			}
			return
		}
		draft := &item.QuestionDraft
		other := ""
		if index < len(draft.Other) {
			other = strings.TrimSpace(draft.Other[index])
		}
		for optionIndex, option := range q.Options {
			selected := false
			if index < len(draft.Selected) {
				for _, label := range draft.Selected[index] {
					if label == option.Label {
						selected = true
						break
					}
				}
			}
			// Free text is the answer for a single-select question, so the
			// options read as unselected while it is present.
			if !q.MultiSelect && other != "" {
				selected = false
			}
			row := ui.ButtonBase(c.Key(fmt.Sprintf("question option %s %d %d", item.ID, index, optionIndex))).
				FillWidth().Justify(ui.Start).Gap(8).Padding(7, 8).Radius(6).
				BorderWidth(0.5).BorderColor(t.Border).
				Label(fmt.Sprintf("question option %s %s", item.ID, option.Label))
			if selected {
				row.BorderColor(t.Accent).Background(jui.RaisedSurface(t))
			} else if row.Hovered() {
				row.Background(t.SurfaceHover)
			}
			row.Children(func() {
				questionMark(c, selected, q.MultiSelect, t)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, option.Label).FontSize(textSize(textInterface, 0)).TextColor(t.Text).FillWidth()
					if option.Description != "" {
						ui.Text(c, option.Description).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
					}
				})
			})
			if row.Clicked() {
				draft.Toggle(index, option.Label, q.MultiSelect)
				if !q.MultiSelect && index < len(draft.Other) {
					draft.Other[index] = ""
				}
				chat.touchItems()
				a.mirrorActive(chat)
			}
		}
		if index < len(draft.Other) {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "其他").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
				input := ui.TextInput(c, &draft.Other[index]).
					Label(fmt.Sprintf("question other %s %d", item.ID, index)).
					Placeholder("输入自定义回答").FontSize(textSize(textInterface, 0)).Grow(1)
				// Window shortcuts must not settle the card under an input
				// method that is still composing the answer.
				if input.Focused() && input.Composing() {
					chat.composer.questionComposing = true
				}
				if input.Changed() {
					chat.touchItems()
					a.mirrorActive(chat)
				}
			})
		}
	})
}

// questionMark is the radio or checkbox at the start of an option row.
func questionMark(c *ui.Context, selected, multi bool, t *ui.Theme) {
	mark := ui.Box(c).Width(14).Height(14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		BorderWidth(1).BorderColor(t.Border)
	if multi {
		mark.Radius(4)
	} else {
		mark.Radius(7)
	}
	if !selected {
		return
	}
	mark.BorderColor(t.Accent)
	mark.Children(func() {
		if multi {
			ui.Icon(c, jui.IconCheck).FontSize(10).TextColor(t.Accent)
			return
		}
		ui.Icon(c, jui.IconDot).FontSize(7).TextColor(t.Accent)
	})
}
