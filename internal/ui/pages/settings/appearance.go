package settings

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func modelLabels() []string {
	return []string{i18n.T("Default (CLI default)", "默认（CLI 默认模型）"), "Haiku", "Sonnet", "Opus", i18n.T("Custom", "自定义")}
}

func themeLabels() []string {
	return []string{i18n.T("Follow system", "跟随系统"), i18n.T("Light", "浅色"), i18n.T("Dark", "深色")}
}

func modelLabel(value string) string {
	switch value {
	case "default":
		return modelLabels()[0]
	case "custom":
		return modelLabels()[4]
	case "haiku":
		return modelLabels()[1]
	case "sonnet":
		return modelLabels()[2]
	case "opus":
		return modelLabels()[3]
	}
	return value
}

func modelValue(label string) string {
	switch label {
	case modelLabels()[0], "Default (CLI default)", "默认（CLI 默认模型）":
		return "default"
	case modelLabels()[4], "Custom", "自定义":
		return "custom"
	case modelLabels()[1]:
		return "haiku"
	case modelLabels()[2]:
		return "sonnet"
	case modelLabels()[3]:
		return "opus"
	}
	return label
}

func themeLabel(value string) string {
	switch value {
	case "system":
		return themeLabels()[0]
	case "light":
		return themeLabels()[1]
	case "dark":
		return themeLabels()[2]
	}
	return value
}

func themeValue(label string) string {
	switch label {
	case themeLabels()[0], "Follow system", "跟随系统":
		return "system"
	case themeLabels()[1], "Light", "浅色":
		return "light"
	case themeLabels()[2], "Dark", "深色":
		return "dark"
	}
	return label
}

func appearanceSection(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space24)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
			groupHeading(m, i18n.T("Model & Theme", "模型与主题"))
			choices(m, dispatch)
		})
		fontsSection(m, dispatch)
		textSizesSection(m, dispatch)
	})
}

func choices(m Model, dispatch func(Command)) {
	t := ui.Current().Theme()
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
		formRow(m, "model", i18n.T("Model", "模型"), func() {
			label := ui.NewSignal(modelLabel(m.ModelChoice))
			color := pageTextPrimary(t)
			if m.ModelChoice == "default" {
				color = pageTextSecondary(t)
			}
			ui.Select(label, modelLabels()).Label("model").Tooltip(i18n.T("Model", "模型")).
				Style(jui.FormFieldStyle(color)...).
				OnChange(func() { dispatch(SetModelChoice{Value: modelValue(label.Peek())}) })
		})
		if m.ModelChoice == "custom" {
			formRow(m, "model id row", i18n.T("Model ID", "模型 id"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					draft := ui.NewSignal(m.ModelCustom)
					jui.TextField(draft, "", false).
						OnChange(func() { dispatch(SetModelCustom{Value: draft.Peek()}) }).
						OnSubmit(func() { dispatch(ApplyModel{}) }).
						Label("model id").
						OnFocus(func(focused bool) {
							if !focused && m.ModelFocused {
								dispatch(ApplyModel{})
							}
							if focused != m.ModelFocused {
								dispatch(SetModelFocus{Focused: focused})
							}
						})
					revealActions(func() {
						jui.IconButton(jui.IconCheck, "apply model", i18n.T("Apply model", "应用模型"), m.ModelApplied, func() {
							dispatch(ApplyModel{})
						})
					})
				})
				if m.ModelErr != "" {
					formHelp(m, m.ModelErr)
				}
			})
		}
		formRow(m, "theme", i18n.T("Appearance", "外观"), func() {
			label := ui.NewSignal(themeLabel(m.Theme))
			ui.Select(label, themeLabels()).Label("theme").Tooltip(i18n.T("Appearance", "外观")).
				Style(jui.FormFieldStyle(pageTextPrimary(t))...).
				OnChange(func() { dispatch(SetTheme{Value: themeValue(label.Peek())}) })
		})
	})
}

func RenderFonts(m Model, dispatch func(Command)) {
	fontsSection(m, dispatch)
}

func fontsSection(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Label("font settings").Children(func() {
		groupHeading(m, i18n.T("Fonts", "字体"))
		fontRow(m, FontInterface, i18n.T("Interface font", "界面字体"), "interface font", dispatch)
		fontRow(m, FontBody, i18n.T("Body font", "正文字体"), "body font", dispatch)
		fontRow(m, FontTerminal, i18n.T("Terminal font", "终端字体"), "terminal font", dispatch)
	})
}

func fontRow(m Model, target FontTarget, title, label string, dispatch func(Command)) {
	t := ui.Current().Theme()
	choice := m.Fonts.choice(target)
	initial := choice.Choice
	if initial == "" && len(m.Fonts.options(target)) > 0 {
		initial = m.Fonts.options(target)[0]
	}
	formRow(m, label+" row", title, func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			color := pageTextPrimary(t)
			if choice.Default || initial == firstOption(m.Fonts.options(target)) {
				color = pageTextSecondary(t)
			}
			value := ui.NewSignal(initial)
			ui.Combobox(value, m.Fonts.options(target)).Label(label).Tooltip(title).
				OnChange(func() { dispatch(SetFont{Target: target, Choice: value.Peek()}) }).
				Style(jui.FormFieldStyle(color)...)
			revealActions(func() {
				jui.IconButton(jui.IconRefresh, "reset "+label, i18n.T("Restore system default", "恢复系统默认"), choice.Default, func() {
					dispatch(ResetFont{Target: target})
				})
			})
		})
		category := TextInterface
		if target == FontBody {
			category = TextBody
		} else if target == FontTerminal {
			category = TextTerminal
		}
		ui.Text(fontSample(target)).Style(s.FontSize(m.textSize(category, 0)), s.Font(m.textFamily(category)), s.TextColor(pageTextSecondary(t)), s.SingleLine(true), s.Padding(jui.Space4, 0, 0, 0))
	})
}

func firstOption(options []string) string {
	if len(options) == 0 {
		return ""
	}
	return options[0]
}

func fontSample(target FontTarget) string {
	switch target {
	case FontInterface:
		return i18n.T("Aa 0123 · Interface", "Aa 0123 · 界面")
	case FontBody:
		return i18n.T("Body preview: let the chat take the stage", "正文预览：让聊天成为主角")
	default:
		return "$ hc server start · ok"
	}
}

func textSizeLabels() []string {
	return []string{i18n.T("Small", "小"), i18n.T("Standard", "标准"), i18n.T("Large", "大"), i18n.T("Extra large", "特大")}
}

func textSizesSection(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Label("text size settings").Children(func() {
		groupHeading(m, i18n.T("Text size", "文字大小"))
		textSizeRow(m, TextInterface, i18n.T("Interface", "界面"), "interface", dispatch)
		textSizeRow(m, TextBody, i18n.T("Body", "正文"), "body", dispatch)
		textSizeRow(m, TextCode, i18n.T("Code", "代码"), "code", dispatch)
		textSizeRow(m, TextTerminal, i18n.T("Terminal", "终端"), "terminal", dispatch)
	})
}

func textSizeRow(m Model, category TextCategory, title, label string, dispatch func(Command)) {
	t := ui.Current().Theme()
	selected := m.textSelected(category)
	formRow(m, label+" text size", title, func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
			for preset, name := range textSizeLabels() {
				attrs := []s.Attr{s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM)}
				color := pageTextSecondary(t)
				weight := s.Weight(400)
				if uint8(preset) == selected {
					color = pageTextPrimary(t)
					weight = 500
					attrs = append(attrs, s.Background(pageSurface(t)))
				} else {
					attrs = append(attrs, s.Hover(s.Background(pageSurfaceHover(t))))
				}
				b := ui.ButtonBase().Label(label + " text size " + name).Style(attrs...)
				b.Children(func() {
					ui.Text(name).Style(s.FontSize(14), s.FontWeight(weight), s.TextColor(color))
				})
				b.OnClick(func() {
					dispatch(SetTextSize{Category: category, Preset: uint8(preset)})
				})
			}
		})
		ui.Text(textSizeSample(category)).Style(s.Font(m.textFamily(category)), s.FontSize(m.textSize(category, 0)), s.TextColor(pageTextSecondary(t)), s.SingleLine(true), s.Padding(jui.Space4, 0, 0, 0)).
			Label(label + " text size sample")
	})
}

func textSizeSample(category TextCategory) string {
	switch category {
	case TextInterface:
		return i18n.T("Interface Aa 0123", "界面 Aa 0123")
	case TextBody:
		return i18n.T("Body preview: let the chat take the stage", "正文预览：让聊天成为主角")
	case TextCode:
		return "func main() { return 42 }"
	default:
		return "$ jijm --text-size"
	}
}
