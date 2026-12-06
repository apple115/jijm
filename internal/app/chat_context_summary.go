package app

import (
	"strings"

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

func (a *App) contextSummaryRow(c *ui.Context, item ChatItem) {
	t := c.Theme()
	open := a.toolGroups[item.ID]
	parts := ui.CollapsibleBase(c.Key("context-summary:"+item.ID), &open)
	const label = "上下文摘要"
	parts.Trigger.FillWidth().Gap(6).Padding(2, 0).AlignItems(ui.Center).
		Label(label).Children(func() {
		ui.Icon(c, jui.IconDown).FontSize(11).TextColor(t.TextMuted).Shrink(0).
			Rotate(chatDisclosureAngle(open))
		ui.Text(c, label).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
	})
	if parts.Trigger.Changed() {
		a.toolFoldChanged(item.ID, toolFoldSummary, open)
		if !open {
			a.holdChatList = true
		}
	}
	parts.Panel(func() {
		ui.Column(c).FillWidth().Gap(6).Padding(4, 0, 2, 0).Children(func() {
			ui.Text(c, item.Text).FillWidth().Selectable().
				Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.TextMuted)
			a.toolFoldFooter(c, item.ID, toolFoldSummary)
		})
	})
}
