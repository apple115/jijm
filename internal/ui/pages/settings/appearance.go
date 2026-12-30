package settings

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

type choiceOption struct {
	value string
	en    string
	zh    string
}

func (o choiceOption) label() string {
	if o.zh == "" {
		return o.en
	}
	return i18n.T(o.en, o.zh)
}

var modelOptions = []choiceOption{
	{value: "default", en: "Default", zh: "默认"},
	{value: "haiku", en: "Haiku"},
	{value: "sonnet", en: "Sonnet"},
	{value: "opus", en: "Opus"},
	{value: "custom", en: "Custom", zh: "自定义"},
}

var themeOptions = []choiceOption{
	{value: "system", en: "System", zh: "跟随系统"},
	{value: "light", en: "Light", zh: "浅色"},
	{value: "dark", en: "Dark", zh: "深色"},
}

func choiceLabels(opts []choiceOption) []string {
	labels := make([]string, len(opts))
	for i, o := range opts {
		labels[i] = o.label()
	}
	return labels
}

func choiceLabel(opts []choiceOption, value string) string {
	for _, o := range opts {
		if o.value == value {
			return o.label()
		}
	}
	return value
}

func choiceValue(opts []choiceOption, label string) string {
	for _, o := range opts {
		if label == o.label() || label == o.en || (o.zh != "" && label == o.zh) {
			return o.value
		}
	}
	return label
}

func modelLabels() []string { return choiceLabels(modelOptions) }
func themeLabels() []string { return choiceLabels(themeOptions) }

func modelLabel(value string) string { return choiceLabel(modelOptions, value) }
func modelValue(label string) string { return choiceValue(modelOptions, label) }

func themeLabel(value string) string { return choiceLabel(themeOptions, value) }
func themeValue(label string) string { return choiceValue(themeOptions, label) }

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
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
		formRow(m, "model", i18n.T("Model", "模型"), func() {
			label := ui.NewSignal(modelLabel(m.ModelChoice))
			color := pageTextPrimary()
			if m.ModelChoice == "default" {
				color = pageTextSecondary()
			}
			ui.Select(label, modelLabels()).Label("model").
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
						jui.IconButton(jui.IconCheck, "apply model", i18n.T("Apply", "应用"), m.ModelApplied, func() {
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
			ui.Select(label, themeLabels()).Label("theme").
				Style(jui.FormFieldStyle(pageTextPrimary())...).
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
		fontRow(m, FontInterface, i18n.T("Interface", "界面"), "interface font", dispatch)
		fontRow(m, FontBody, i18n.T("Body", "正文"), "body font", dispatch)
		fontRow(m, FontTerminal, i18n.T("Terminal", "终端"), "terminal font", dispatch)
	})
}

func fontRow(m Model, target FontTarget, title, label string, dispatch func(Command)) {
	choice := m.Fonts.choice(target)
	initial := choice.Choice
	if initial == "" && len(m.Fonts.options(target)) > 0 {
		initial = m.Fonts.options(target)[0]
	}
	formRow(m, label+" row", title, func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			color := pageTextPrimary()
			if choice.Default || initial == firstOption(m.Fonts.options(target)) {
				color = pageTextSecondary()
			}
			value := ui.NewSignal(initial)
			ui.Combobox(value, m.Fonts.options(target)).Label(label).Tooltip(title).
				OnChange(func() { dispatch(SetFont{Target: target, Choice: value.Peek()}) }).
				Style(jui.FormFieldStyle(color)...)
			revealActions(func() {
				jui.IconButton(jui.IconRefresh, "reset "+label, i18n.T("Reset", "重置"), choice.Default, func() {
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
		ui.Text(fontSample(target)).Style(s.FontSize(m.textSize(category, 0)), s.Font(m.textFamily(category)), s.TextColor(pageTextSecondary()), s.SingleLine(true), s.Padding(jui.Space4, 0, 0, 0))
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
		return i18n.T("Aa 0123", "Aa 0123")
	case FontBody:
		return i18n.T("Body preview", "正文预览")
	default:
		return "$ hc server start · ok"
	}
}

func textSizeLabels() []string {
	return []string{i18n.T("S", "小"), i18n.T("M", "标准"), i18n.T("L", "大"), i18n.T("XL", "特大")}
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
	selected := m.textSelected(category)
	formRow(m, label+" text size", title, func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
			for preset, name := range textSizeLabels() {
				attrs := []s.Attr{s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM)}
				color := pageTextSecondary()
				weight := s.Weight(400)
				if uint8(preset) == selected {
					color = pageTextPrimary()
					weight = 500
					attrs = append(attrs, s.Background(pageSurface()))
				} else {
					attrs = append(attrs, s.Hover(s.Background(s.Palette.SurfaceHover)))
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
		ui.Text(textSizeSample(category)).Style(s.Font(m.textFamily(category)), s.FontSize(m.textSize(category, 0)), s.TextColor(pageTextSecondary()), s.SingleLine(true), s.Padding(jui.Space4, 0, 0, 0)).
			Label(label + " text size sample")
	})
}

func textSizeSample(category TextCategory) string {
	switch category {
	case TextInterface:
		return i18n.T("Aa 0123", "Aa 0123")
	case TextBody:
		return i18n.T("Body preview", "正文预览")
	case TextCode:
		return "func main() { return 42 }"
	default:
		return "$ jijm --text-size"
	}
}
