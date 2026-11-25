package app

import (
	"github.com/egoist/mygo/ui"
)

// machineTemplateButton is a sidebar row's always-present template button:
// warning or danger with the issue in its tooltip, and a muted template
// glyph when the machine is clean, unchecked, or not connected. Clicking it
// always opens the modal, where a precheck can be run by hand.
func (a *App) machineTemplateButton(t *ui.Theme, m Machine) (ic *ui.SVG, color ui.Color, tip string) {
	state := a.templates[machineTemplateKey(m)]
	if state == nil {
		return iconTemplate, t.TextMuted, "模板"
	}
	summary := summarizePrecheck(state.precheck, state.homeErr)
	switch templateButtonStateFor(summary, state.checked) {
	case templateButtonDanger:
		return sbError.rest, t.Danger, templateIssueTip(summary)
	case templateButtonWarning:
		return sbError.rest, t.Warning, templateIssueTip(summary)
	default:
		return iconTemplate, t.TextMuted, "模板"
	}
}

// templatesView separates the machine's template choices from the selected result.
func (a *App) templatesView(c *ui.Context) {
	key := a.templateModalOn
	dialogPanel(c, &a.templateModalOpen, "templates dialog", 450, func(width, height float32) {
		t := c.Theme()
		dialogHeader(c, iconTemplate, "模板", a.machineSummary(templateOn(key)), "close",
			func() { a.templateModalOpen = false })
		state := a.templateState(key)
		if len(state.precheck.Statuses) == 0 {
			ui.Column(c).Grow(1).MinHeight(0).Children(func() {
				switch {
				case state.loading:
					a.spinner(c, "templates:"+key, t.TextMuted)
				case state.homeErr != "":
					ui.Scroll(c).Grow(1).FillWidth().Children(func() {
						ui.Text(c, state.homeErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).FillWidth().Selectable()
					})
				case a.hc == nil:
					// Without hc the precheck never runs, so the body would be
					// blank with no clue why.
					ui.Column(c).Grow(1).Center().Children(func() {
						ui.Text(c, "hc 未连接，无法读取模板").FontSize(textSize(textInterface, 0)).
							TextColor(t.TextMuted).Label("templates need hc")
					})
				default:
					ui.Column(c).Grow(1).Center().Children(func() {
						ui.Text(c, "没有可安装的模板").FontSize(textSize(textInterface, 0)).
							TextColor(t.TextMuted).Label("no templates")
					})
				}
			})
		} else {
			selected := selectedTemplateStatus(state)
			if width < 560 || height < 300 {
				ui.Column(c).Grow(1).MinHeight(0).Gap(12).Children(func() {
					ui.Scroll(c).Height(132).Shrink(0).FillWidth().Children(func() { a.templateChoices(c, state) })
					dialogRule(c)
					ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() { a.templateDetails(c, selected, state) })
				})
			} else {
				ui.Row(c).Grow(1).MinHeight(0).Gap(20).Children(func() {
					ui.Scroll(c).Width(210).Shrink(0).FillHeight().Padding(0, 14, 0, 0).
						BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() { a.templateChoices(c, state) })
					ui.Scroll(c).Grow(1).MinWidth(0).FillHeight().Children(func() { a.templateDetails(c, selected, state) })
				})
			}
		}
		dialogRule(c)
		summary := summarizePrecheck(state.precheck, state.homeErr)
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			if state.loading || state.installing {
				a.spinner(c, "template-operation:"+key, t.TextMuted)
			} else if tip := templateIssueTip(summary); tip != "" {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.TextMuted).Tooltip(tip).Label("template issues")
			}
			ui.Spacer(c)
			iconButton(c, iconRefresh, "refresh templates", "重新预检", state.loading || state.installing,
				func() {
					state.installErr = ""
					a.precheckTemplates(key)
				})
			iconButton(c, iconDownload, "install templates", installTip(summary, state.loading, state.installing),
				!installEnabled(summary, state.loading, state.installing), func() { a.installTemplates(key) })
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

func (a *App) templateChoices(c *ui.Context, state *templateCheckState) {
	ui.Column(c).FillWidth().Gap(3).Label("template choices").Children(func() {
		for _, status := range state.precheck.Statuses {
			glyph, color, tip := templateStatusAppearance(c.Theme(), status, state.homeErr)
			b := ui.ButtonBase(c.Key(string(status.Kind))).FillWidth().Justify(ui.Start).Gap(8).Padding(10, 8).
				Radius(6).Label("select template " + string(status.Kind)).Tooltip(tip).Children(func() {
				ui.Icon(c, glyph).FontSize(12).TextColor(color)
				ui.Column(c).Gap(1).MinWidth(0).Grow(1).Children(func() {
					ui.Text(c, "jijm-"+string(status.Kind)).FontSize(textSize(textInterface, 0)).SingleLine()
					ui.Text(c, templateKindDescription(status.Kind)).FontSize(textSize(textInterface, 0)).
						TextColor(c.Theme().TextMuted).SingleLine()
				})
			})
			if state.selected == status.Kind || b.Hovered() {
				b.Background(c.Theme().SurfaceHover)
			}
			if b.Clicked() {
				state.selected = status.Kind
			}
		}
	})
}

func (a *App) templateDetails(c *ui.Context, status TemplateStatus, state *templateCheckState) {
	t := c.Theme()
	glyph, color, tip := templateStatusAppearance(t, status, state.homeErr)
	summary := summarizePrecheck(state.precheck, state.homeErr)
	ui.Column(c).FillWidth().Gap(16).Label("template details").Children(func() {
		ui.Column(c).Gap(2).FillWidth().Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, glyph).FontSize(12).TextColor(color).Tooltip(tip).Label("template status")
				ui.Text(c, "jijm-"+string(status.Kind)).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1)
			})
			ui.Text(c, templateKindDescription(status.Kind)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		if state.installErr != "" {
			ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
				ui.Text(c, state.installErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).FillWidth().Selectable()
			})
		}
		if status.Path != "" {
			ui.Text(c, status.Path).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted).
				FillWidth().Tooltip(status.Path).Selectable()
		}
		errText := state.homeErr
		if errText == "" && status.Err != nil {
			errText = status.Err.Error()
		}
		switch {
		case errText != "":
			ui.Text(c, errText).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).FillWidth().Selectable()
		case status.Missing:
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "未安装").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
				actionButton(c, actionPrimary, "安装缺失模板", "install missing templates",
					installTip(summary, state.loading, state.installing),
					!installEnabled(summary, state.loading, state.installing),
					func() { a.installTemplates(a.templateModalOn) })
			})
		case status.Content == "":
			ui.Text(c, "模板文件为空").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
		default:
			ui.Text(c, status.Content).FontSize(textSize(textCode, 0)).Font("monospace").FillWidth().Selectable()
		}
	})
}

func (a *App) templateMachineLabel(key string) string {
	if key == localTemplateKey {
		return "local"
	}
	return key
}

func templateStatusAppearance(t *ui.Theme, status TemplateStatus, homeErr string) (*ui.SVG, ui.Color, string) {
	ic, color, tip := iconCheck, t.TextMuted, status.Path
	switch kindState(status, homeErr) {
	case templateMissing:
		ic, color = iconAlert, t.Warning
		tip = "缺失：" + status.Path
	case templateFailed:
		ic, color = iconAlert, t.Danger
		switch {
		case homeErr != "":
			tip = homeErr
		case status.Err != nil:
			tip = status.Err.Error()
		}
	}
	return ic, color, tip
}

func iconButtonTinted(c *ui.Context, ic *ui.SVG, label, tip string, color ui.Color, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(color)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}
