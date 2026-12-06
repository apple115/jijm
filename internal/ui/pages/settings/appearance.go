package settings

import (
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

var (
	modelLabels = []string{"默认（CLI 默认模型）", "Haiku", "Sonnet", "Opus", "自定义"}
	themeLabels = []string{"跟随系统", "浅色", "深色"}
)

func modelLabel(value string) string {
	switch value {
	case "default":
		return modelLabels[0]
	case "custom":
		return modelLabels[4]
	case "haiku":
		return modelLabels[1]
	case "sonnet":
		return modelLabels[2]
	case "opus":
		return modelLabels[3]
	}
	return value
}

func modelValue(label string) string {
	switch label {
	case modelLabels[0]:
		return "default"
	case modelLabels[4]:
		return "custom"
	case modelLabels[1]:
		return "haiku"
	case modelLabels[2]:
		return "sonnet"
	case modelLabels[3]:
		return "opus"
	}
	return label
}

func themeLabel(value string) string {
	switch value {
	case "system":
		return themeLabels[0]
	case "light":
		return themeLabels[1]
	case "dark":
		return themeLabels[2]
	}
	return value
}

func themeValue(label string) string {
	switch label {
	case themeLabels[0]:
		return "system"
	case themeLabels[1]:
		return "light"
	case themeLabels[2]:
		return "dark"
	}
	return label
}

func appearanceSection(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(24).Children(func() {
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			groupHeading(c, m, "模型与主题")
			choices(c, m, dispatch)
		})
		fontsSection(c, m, dispatch)
		textSizesSection(c, m, dispatch)
	})
}

func choices(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(16).Children(func() {
		formRow(c, m, "model", "模型", func() {
			label := modelLabel(m.ModelChoice)
			color := c.Theme().Text
			if m.ModelChoice == "default" {
				color = c.Theme().TextMuted
			}
			if ui.Select(c, &label, modelLabels).Label("model").Tooltip("模型").
				FontSize(m.textSize(TextInterface, 1)).TextColor(color).
				BorderWidth(0.5).MinWidth(0).Grow(1).Height(30).Changed() {
				dispatch(SetModelChoice{Value: modelValue(label)})
			}
		})
		if m.ModelChoice == "custom" {
			formRow(c, m, "model id row", "模型 id", func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					draft := m.ModelCustom
					in := ui.TextInput(c, &draft).Label("model id").
						FontSize(m.textSize(TextInterface, 1)).BorderWidth(0.5).
						MinWidth(0).Grow(1).Height(30)
					if in.Changed() {
						dispatch(SetModelCustom{Value: draft})
					}
					switch {
					case in.Submitted():
						dispatch(ApplyModel{})
					case m.ModelFocused && !in.Focused():
						dispatch(ApplyModel{})
					}
					if in.Focused() != m.ModelFocused {
						dispatch(SetModelFocus{Focused: in.Focused()})
					}
					iconButton(c, jui.IconCheck, "apply model", "应用模型", m.ModelApplied, func() {
						dispatch(ApplyModel{})
					})
				})
				if m.ModelErr != "" {
					formHelp(c, m, m.ModelErr)
				}
			})
		}
		formRow(c, m, "theme", "外观", func() {
			label := themeLabel(m.Theme)
			if ui.Select(c, &label, themeLabels).Label("theme").Tooltip("外观").
				FontSize(m.textSize(TextInterface, 1)).BorderWidth(0.5).
				MinWidth(0).Grow(1).Height(30).Changed() {
				dispatch(SetTheme{Value: themeValue(label)})
			}
		})
	})
}

func RenderFonts(c *ui.Context, m Model, dispatch func(Command)) {
	fontsSection(c, m, dispatch)
}

func fontsSection(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(16).Label("font settings").Children(func() {
		groupHeading(c, m, "字体")
		fontRow(c, m, FontInterface, "界面字体", "interface font", dispatch)
		fontRow(c, m, FontBody, "正文字体", "body font", dispatch)
		fontRow(c, m, FontTerminal, "终端字体", "terminal font", dispatch)
	})
}

func fontRow(c *ui.Context, m Model, target FontTarget, title, label string, dispatch func(Command)) {
	t := c.Theme()
	choice := m.Fonts.choice(target)
	value := choice.Choice
	if value == "" && len(m.Fonts.options(target)) > 0 {
		value = m.Fonts.options(target)[0]
	}
	formRow(c, m, label+" row", title, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			color := t.Text
			if choice.Default || value == firstOption(m.Fonts.options(target)) {
				color = t.TextMuted
			}
			if ui.Combobox(c, &value, m.Fonts.options(target)).Label(label).Tooltip(title).
				FontSize(m.textSize(TextInterface, 1)).TextColor(color).
				BorderWidth(0.5).MinWidth(0).Grow(1).Height(30).Changed() {
				dispatch(SetFont{Target: target, Choice: value})
			}
			iconButton(c, jui.IconRefresh, "reset "+label, "恢复系统默认", choice.Default, func() {
				dispatch(ResetFont{Target: target})
			})
		})
		category := TextInterface
		if target == FontBody {
			category = TextBody
		} else if target == FontTerminal {
			category = TextTerminal
		}
		ui.Row(c).FillWidth().Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).
			Radius(6).Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
			ui.Text(c, fontSample(target)).FontSize(m.textSize(category, 0)).Font(m.textFamily(category)).
				TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
			ui.Text(c, "预览").FontSize(m.textSize(TextInterface, -1)).TextColor(t.TextMuted).Shrink(0)
		})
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
		return "Aa 0123 · 界面"
	case FontBody:
		return "正文预览：让聊天成为主角"
	default:
		return "$ hc server start · ok"
	}
}

var textSizeLabels = [...]string{"小", "标准", "大", "特大"}

func textSizesSection(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(16).Label("text size settings").Children(func() {
		groupHeading(c, m, "文字大小")
		textSizeRow(c, m, TextInterface, "界面", "interface", dispatch)
		textSizeRow(c, m, TextBody, "正文", "body", dispatch)
		textSizeRow(c, m, TextCode, "代码", "code", dispatch)
		textSizeRow(c, m, TextTerminal, "终端", "terminal", dispatch)
	})
}

func textSizeRow(c *ui.Context, m Model, category TextCategory, title, label string, dispatch func(Command)) {
	t := c.Theme()
	selected := m.textSelected(category)
	formRow(c, m, label+" text size", title, func() {
		ui.Row(c).FillWidth().Gap(3).AlignItems(ui.Center).Children(func() {
			for preset, name := range textSizeLabels {
				b := ui.ButtonBase(c).Label(label+" text size "+name).
					Height(26).Padding(0, 9).Radius(5).
					BorderWidth(0.5).BorderColor(t.Border)
				color := t.TextMuted
				if uint8(preset) == selected {
					color = t.Text
					b.Background(t.Surface)
				} else if b.Hovered() {
					b.Background(t.SurfaceHover)
				}
				b.Children(func() {
					ui.Text(c, name).FontSize(m.textSize(TextInterface, 0)).TextColor(color)
				})
				if b.Clicked() {
					dispatch(SetTextSize{Category: category, Preset: uint8(preset)})
				}
			}
		})
		ui.Text(c, textSizeSample(category)).Font(m.textFamily(category)).
			FontSize(m.textSize(category, 0)).TextColor(t.TextMuted).SingleLine().
			Label(label + " text size sample")
	})
}

func textSizeSample(category TextCategory) string {
	switch category {
	case TextInterface:
		return "界面 Aa 0123"
	case TextBody:
		return "正文预览：让聊天成为主角"
	case TextCode:
		return "func main() { return 42 }"
	default:
		return "$ jijm --text-size"
	}
}
