package app

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func templateCheckDigest(st *templateCheckState) string {
	if st == nil {
		return ""
	}
	out := fmt.Sprintf("%t|%t|%t|%s|%s|%s", st.loading, st.installing, st.checked, st.selected, st.homeErr, st.installErr)
	for _, status := range st.precheck.Statuses {
		errText := ""
		if status.Err != nil {
			errText = status.Err.Error()
		}
		out += fmt.Sprintf("|%s:%s:%t:%s:%d", status.Kind, status.Path, status.Missing, errText, len(status.Content))
	}
	return out
}

// templatesView separates the machine's template choices from the selected result.
func (a *App) templatesView() {
	stateKey := sel(a, func() string {
		return a.templateModalOn + "|" + templateCheckDigest(a.templates[a.templateModalOn]) +
			fmt.Sprintf("|%t|%s", a.hc != nil, a.machineSummary(templateOn(a.templateModalOn)))
	})
	dialogPanel(a.bindBool(&a.templateModalOpen), "templates dialog", 450, func(width, height float32) {
		ui.DynamicOn(stateKey.Get, func(string) {
			key := a.templateModalOn
			dialogHeader(jui.IconTemplate, "模板", a.machineSummary(templateOn(key)), "close",
				func() { a.templateModalOpen = false })
			state := a.templateState(key)
			if len(state.precheck.Statuses) == 0 {
				ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					switch {
					case state.loading:
						a.spinner("templates:"+key, s.Palette.TextMuted)
					case state.homeErr != "":
						ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
							ui.Text(state.homeErr).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill)).Selectable()
						})
					case a.hc == nil:
						// Without hc the precheck never runs, so the body would be
						// blank with no clue why.
						ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text("hc 未连接，无法读取模板").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.
								TextMuted)).Label("templates need hc")
						})
					default:
						ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text("没有可安装的模板").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.
								TextMuted)).Label("no templates")
						})
					}
				})
			} else {
				selected := selectedTemplateStatus(state)
				if width < 560 || height < 300 {
					ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(jui.Space12)).Children(func() {
						ui.ScrollView().Style(s.Height(132), s.NoShrink(true), s.Width(s.Fill)).ScrollbarStyle(jui.MenuScrollbar).Children(func() { a.templateChoices(state) })
						jui.DialogRule()
						ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() { a.templateDetails(selected, state) })
					})
				} else {
					ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(jui.Space20)).Children(func() {
						ui.ScrollView().Style(s.Width(210), s.NoShrink(true), s.Height(s.Fill), s.Padding(0, jui.Space16, 0, 0), s.BorderColor(s.Palette.
							Border), s.BorderWidth(0, 0.5, 0, 0)).ScrollbarStyle(jui.MenuScrollbar).Children(func() { a.templateChoices(state) })
						ui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() { a.templateDetails(selected, state) })
					})
				}
			}
			jui.DialogRule()
			summary := summarizePrecheck(state.precheck, state.homeErr)
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if state.loading || state.installing {
					a.spinner("template-operation:"+key, s.Palette.TextMuted)
				} else if tip := templateIssueTip(summary); tip != "" {
					ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Tooltip(tip).Label("template issues")
				}
				ui.Spacer()
				jui.IconButton(jui.IconRefresh, "refresh templates", "重新预检", state.loading || state.installing,
					func() {
						if state := a.templateState(a.templateModalOn); state != nil {
							state.installErr = ""
						}
						a.precheckTemplates(a.templateModalOn)
						a.publishUI()
					})
				jui.IconButton(jui.IconDownload, "install templates", installTip(summary, state.loading, state.installing),
					!installEnabled(summary, state.loading, state.installing), func() {
						a.installTemplates(a.templateModalOn)
						a.publishUI()
					})
			})
		})
	})
}

func selectedTemplateStatus(state *templateCheckState) TemplateStatus {
	for _, status := range state.precheck.Statuses {
		if status.Kind == state.selected {
			return status
		}
	}
	// Open on the first failure, then the first missing template, then installed.
	selected := state.precheck.Statuses[0]
	for _, status := range state.precheck.Statuses {
		if kindState(status, state.homeErr) > kindState(selected, state.homeErr) {
			selected = status
		}
	}
	state.selected = selected.Kind
	return selected
}

// templateKindDescription is the one line that says what a template is
// for, so its file name is not the whole story.
func templateKindDescription(kind TemplateKind) string {
	switch kind {
	case TemplateClaude:
		return "Claude Code 的启动模板"
	case TemplateCodex:
		return "Codex 的启动模板"
	case TemplatePi:
		return "pi 的启动模板"
	}
	return ""
}

func (a *App) templateChoices(state *templateCheckState) {
	t := ui.Current().Theme()
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Label("template choices").Children(func() {
		ui.For(state.precheck.Statuses, func(status TemplateStatus) TemplateKind { return status.Kind }, func(status TemplateStatus) {
			glyph, color, tip := templateStatusAppearance(t, status, state.homeErr)
			b := ui.ButtonBase().Key(string(status.Kind)).Style(s.Width(s.Fill), s.Justify(s.Start), s.Gap(jui.Space8), s.Padding(jui.Space12, jui.Space8), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("select template " + string(status.Kind)).Tooltip(tip).Children(func() {
				ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color))
				ui.Column().Style(s.Gap(jui.SpaceTight), s.MinWidth(0), s.Grow(1)).Children(func() {
					ui.Text("jijm-"+string(status.Kind)).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true))
					ui.Text(templateKindDescription(status.Kind)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true))
				})
			})
			if state.selected == status.Kind {
				b.Style(s.Background(s.Palette.SurfaceHover))
			}
			b.OnClick(func() {
				state.selected = status.Kind
				a.publishUI()
			})
		})
	})
}

func (a *App) templateDetails(status TemplateStatus, state *templateCheckState) {
	t := ui.Current().Theme()
	glyph, color, tip := templateStatusAppearance(t, status, state.homeErr)
	summary := summarizePrecheck(state.precheck, state.homeErr)
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Label("template details").Children(func() {
		ui.Column().Style(s.Gap(jui.SpaceTight), s.Width(s.Fill)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color)).Tooltip(tip).Label("template status")
				ui.Text("jijm-"+string(status.Kind)).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
			})
			ui.Text(templateKindDescription(status.Kind)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		})
		if state.installErr != "" {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Start)).Children(func() {
				ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoShrink(true))
				ui.Text(state.installErr).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill)).Selectable()
			})
		}
		if status.Path != "" {
			ui.Text(status.Path).Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill)).Tooltip(status.Path).Selectable()
		}
		errText := state.homeErr
		if errText == "" && status.Err != nil {
			errText = status.Err.Error()
		}
		switch {
		case errText != "":
			ui.Text(errText).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill)).Selectable()
		case status.Missing:
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
				ui.Text("未安装").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				actionButton(actionPrimary, "安装缺失模板", "install missing templates",
					installTip(summary, state.loading, state.installing),
					!installEnabled(summary, state.loading, state.installing),
					func() {
						a.installTemplates(a.templateModalOn)
						a.publishUI()
					})
			})
		case status.Content == "":
			ui.Text("模板文件为空").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
		default:
			ui.Text(status.Content).Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.Width(s.Fill)).Selectable()
		}
	})
}

func templateStatusAppearance(t *ui.Theme, status TemplateStatus, homeErr string) (*ui.SVG, s.Color, string) {
	ic, color, tip := jui.IconCheck, t.TextMuted, status.Path
	switch kindState(status, homeErr) {
	case templateMissing:
		ic, color = jui.IconAlert, t.Warning
		tip = "缺失：" + status.Path
	case templateFailed:
		ic, color = jui.IconAlert, t.Danger
		switch {
		case homeErr != "":
			tip = homeErr
		case status.Err != nil:
			tip = status.Err.Error()
		}
	}
	return ic, color, tip
}
