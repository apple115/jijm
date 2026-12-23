package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// questionMessage is the in-chat AskUserQuestion card: a header chip, the
// question, option rows, a free-text field per question, and one submit
// action. It never shows raw JSON or the approval buttons.
func (a *App) questionMessage(item ChatItem) {
	state := item.PermissionState
	if state == "" {
		state = permissionPending
	}
	border := s.Palette.Border
	if state == permissionPending {
		border = s.Palette.Accent
	}
	chat := a.active()
	ui.Row().Children(func() {
		ui.Column().Style(s.Grow(1), s.MaxWidth(jui.ChatContentWidth), s.Padding(jui.Space12, jui.Space12), s.Radius(jui.RadiusMD), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(border), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconHelp).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
				ui.Text("Claude 提问").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.Grow(1), s.SingleLine(true))
				ui.Text(permissionStateName(state)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
			for i, q := range item.Questions {
				if i > 0 {
					jui.Hairline(s.Palette.Border, false)
				}
				a.questionBlock(chat, item, i, q, state)
			}
			if item.PermissionError != "" {
				ui.Text(item.PermissionError).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true))
			}
			if state != permissionPending {
				return
			}
			ready := item.QuestionsReady()
			if !ready {
				ui.Text("回答全部问题后提交").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
			submit := ui.ButtonBase().Key("question submit "+item.ID).KeepFocus().
				Style(s.Padding(jui.Space4, jui.Space12), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("question submit").Tooltip("把这些回答发给 Claude")
			submit.Disabled(!ready)
			submit.Children(func() {
				ui.Text("提交").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Accent))
			})
			submit.OnClick(func() {
				if ready {
					a.submitQuestionAnswer(chat, item)
				}
			})
		})
	})
}

// questionBlock draws one question. While pending it takes the selections;
// once settled it only shows the chosen answer.
func (a *App) questionBlock(chat *chatState, item ChatItem, index int, q ChatQuestion, state string) {
	c := ui.Current()
	t := c.Theme()
	ui.Column().Style(s.Gap(jui.Space4)).Children(func() {
		if header := strings.TrimSpace(q.Header); header != "" {
			chip := ui.Row().Style(s.NoShrink(true), s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Background(s.Palette.SurfaceHover), s.BorderWidth(0.5), s.BorderColor(s.Palette.
				Border))
			chip.Children(func() {
				ui.Text(header).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		}
		ui.Text(q.Question).Style(s.FontSize(textSize(textBody, 0)), s.TextColor(s.Palette.Text), s.Width(s.Fill))
		if state != permissionPending {
			if answer := item.QuestionAnswers[q.Question]; answer != "" {
				ui.Text(answer).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.Width(s.Fill))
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
			rowStyle := []s.Attr{
				s.Width(s.Fill), s.Justify(s.Start), s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM),
				s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			}
			if selected {
				rowStyle = append(rowStyle, s.BorderColor(s.Palette.Accent), s.Background(jui.RaisedSurface(t)))
			} else {
				rowStyle = append(rowStyle, s.Hover(s.Background(s.Palette.SurfaceHover)))
			}
			row := ui.ButtonBase().Key(fmt.Sprintf("question option %s %d %d", item.ID, index, optionIndex)).
				Style(rowStyle...).
				Label(fmt.Sprintf("question option %s %s", item.ID, option.Label))
			row.Children(func() {
				questionMark(selected, q.MultiSelect, t)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
					ui.Text(option.Label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.Width(s.Fill))
					if option.Description != "" {
						ui.Text(option.Description).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
					}
				})
			})
			row.OnClick(func() {
				draft.Toggle(index, option.Label, q.MultiSelect)
				if !q.MultiSelect && index < len(draft.Other) {
					draft.Other[index] = ""
				}
				chat.touchItems()
				a.mirrorActive(chat)
				a.publishUI()
			})
		}
		if index < len(draft.Other) {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Text("其他").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				input := ui.TextInput(a.bindString(&draft.Other[index])).
					Placeholder("输入自定义回答").
					OnChange(func() {
						chat.touchItems()
						a.mirrorActive(chat)
						a.publishUI()
					})
				in := input.Label(fmt.Sprintf("question other %s %d", item.ID, index)).Style(s.FontSize(textSize(textInterface, 0)), s.Grow(1))
				// Window shortcuts must not settle the card under an input
				// method that is still composing the answer.
				ui.Effect(func() {
					chat.composer.questionComposing = in.Focused() && input.Composing()
				})
				ui.OnCleanup(func() {
					if chat.composer.questionComposing {
						chat.composer.questionComposing = false
					}
				})
			})
		}
	})
}

// questionMark is the radio or checkbox at the start of an option row.
func questionMark(selected, multi bool, t *ui.Theme) {
	style := []s.Attr{s.Width(14), s.Height(14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(t.Border)}
	if multi {
		style = append(style, s.Radius(jui.RadiusXS))
	} else {
		style = append(style, s.Radius(jui.RadiusSM))
	}
	if !selected {
		ui.Box().Style(style...)
		return
	}
	style = append(style, s.BorderColor(t.Accent))
	mark := ui.Box().Style(style...)
	mark.Children(func() {
		if multi {
			ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(t.Accent))
			return
		}
		ui.Icon(jui.IconDot).Style(s.FontSize(7), s.TextColor(t.Accent))
	})
}
