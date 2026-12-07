package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const compactSummaryPreamble = "This session is being continued from a previous conversation that ran out of context."

func isContextSummary(text string, streaming bool) bool {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "<analysis>") {
		summary, ok := analysisSummary(text, streaming)
		if !ok {
			return false
		}
		return hasSummaryHeadings(summary, streaming, true)
	}
	if strings.HasPrefix(text, compactSummaryPreamble) {
		return hasSummaryHeadings(text, streaming, false)
	}
	return false
}

func analysisSummary(text string, streaming bool) (string, bool) {
	summary, ok := strings.CutSuffix(text, "</summary>")
	if !ok {
		if !streaming {
			return "", false
		}
		summary = text
	}
	_, summary, ok = strings.Cut(summary, "\n</analysis>")
	if !ok {
		return "", false
	}
	summary, ok = strings.CutPrefix(strings.TrimSpace(summary), "<summary>")
	if !ok {
		return "", false
	}
	return summary, true
}

func hasSummaryHeadings(text string, streaming, strictFirst bool) bool {
	headings := [...]string{
		"1. Primary Request and Intent",
		"2. Key Technical Concepts",
		"3. Files and Code Sections",
		"4. Errors and Fixes",
		"5. Problem Solving",
		"6. All User Messages",
		"7. Pending Tasks",
		"8. Current Work",
		"9. Optional Next Step",
	}
	section := 0
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		line = strings.TrimSpace(line)
		if strings.EqualFold(line, headings[section]) {
			section++
			if section == len(headings) || (streaming && section == 2) {
				return true
			}
		} else if section == 0 && strictFirst && line != "" {
			return false
		}
	}
	return false
}

func (a *App) contextSummaryRow(item ChatItem) {
	open := a.toolGroups[item.ID]
	openSig := a.bindBool(&open)
	parts := ui.CollapsibleBase(openSig)
	parts.Trigger.Key("context-summary:" + item.ID)
	const label = "上下文摘要"
	parts.Trigger.Style(s.Width(s.Fill), s.Gap(6), s.Padding(2, 0), s.Align(s.Center)).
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
		panel.Style(s.Width(s.Fill), s.Gap(6), s.Padding(4, 0, 2, 0))
		ui.Text(item.Text).Style(s.Width(s.Fill), s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
			TextMuted)).Selectable()

		a.toolFoldFooter(item.ID, toolFoldSummary)
	})
}
