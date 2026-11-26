package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// Claude Code can record its compaction draft as an ordinary assistant
// message. Match its wrapper and ordered headings since the tags alone
// can also appear in a normal reply.
func isContextSummary(text string, streaming bool) bool {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "<analysis>") {
		return false
	}
	summary, ok := strings.CutSuffix(text, "</summary>")
	if !ok {
		if !streaming {
			return false
		}
		summary = text
	}
	_, summary, ok = strings.Cut(summary, "\n</analysis>")
	if !ok {
		return false
	}
	summary, ok = strings.CutPrefix(strings.TrimSpace(summary), "<summary>")
	if !ok {
		return false
	}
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
	for line := range strings.SplitSeq(strings.TrimSpace(summary), "\n") {
		if strings.TrimSpace(line) == headings[section] {
			section++
			if section == len(headings) || (streaming && section == 2) {
				return true
			}
		} else if section == 0 {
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
		ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted).Shrink(0).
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
