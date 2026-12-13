package core

import "strings"

const ContextSummaryPreamble = "This session is being continued from a previous conversation that ran out of context."

func IsContextSummary(text string, streaming bool) bool {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "<analysis>") {
		summary, ok := analysisSummary(text, streaming)
		if !ok {
			return false
		}
		return hasSummaryHeadings(summary, streaming, true)
	}
	if strings.HasPrefix(text, ContextSummaryPreamble) {
		return hasSummaryHeadings(text, streaming, false)
	}
	return false
}

func ContextSummaryBody(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "<analysis>") {
		summary, ok := analysisSummary(text, false)
		if !ok || !hasSummaryHeadings(summary, false, true) {
			return "", false
		}
		return summary, true
	}
	if strings.HasPrefix(text, ContextSummaryPreamble) && hasSummaryHeadings(text, false, false) {
		return text, true
	}
	return "", false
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
