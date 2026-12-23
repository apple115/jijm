package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	jui "jijm/internal/ui"
)

func isContextSummary(text string, streaming bool) bool {
	return core.IsContextSummary(text, streaming)
}

func (a *App) contextSummaryRow(item ChatItem) {
	open := a.toolGroups[item.ID]
	openSig := a.bindBool(&open)
	parts := ui.CollapsibleBase(openSig)
	parts.Trigger.Key("context-summary:" + item.ID)
	const label = "上下文摘要"
	parts.Trigger.Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.SpaceTight, 0), s.Align(s.Center)).
		Label(label).Children(func() {
		ui.Icon(jui.IconDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true),
			s.Rotate(func() float32 { return chatDisclosureAngle(openSig.Get()) }))
		ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
	parts.Trigger.OnChange(func() {
		open := openSig.Peek()
		a.toolFoldChanged(item.ID, toolFoldSummary, open)
		if !open {
			a.holdChatList = true
		}
		a.publishUI()
	})
	parts.Panel(func(panel ui.Element) {
		panel.Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.Space4, 0, jui.SpaceTight, 0))
		ui.Text(item.Text).Style(s.Width(s.Fill), s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
			TextMuted)).Selectable()

		a.toolFoldFooter(item.ID, toolFoldSummary)
	})
}
