package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"jijm/internal/review"
)

// SetPatch concatenates hunk text. Selection uses those 0-based buffer lines,
// while the gutter shows original source lines. A GoToHunk index names a run
// of +/- lines, not a patch's @@ header.
type gitReviewLines struct {
	old, new []int
}

func gitReviewLineMap(p editor.FilePatch) gitReviewLines {
	var m gitReviewLines
	for _, h := range p.Hunks {
		old, nw := h.OldStart, h.NewStart
		for _, line := range h.Lines {
			if line == "" || line[0] == '\\' {
				continue
			}
			if line[0] != '+' {
				m.old = append(m.old, old)
				old++
			}
			if line[0] != '-' {
				m.new = append(m.new, nw)
				nw++
			}
		}
	}
	return m
}

func (m gitReviewLines) selection(e review.EvidenceRef) (editor.DiffLineRange, error) {
	lines, side := m.new, editor.DiffNew
	if e.Side == review.Old {
		lines, side = m.old, editor.DiffOld
	}
	start, end := -1, -1
	for i, n := range lines {
		if n == e.StartLine {
			start = i
		}
		if n == e.EndLine {
			end = i
		}
	}
	if start < 0 || end < start || end-start != e.EndLine-e.StartLine {
		return editor.DiffLineRange{}, fmt.Errorf("此行段不在 patch 中")
	}
	return editor.DiffLineRange{Side: side, Start: start, End: end}, nil
}

// GoToHunk can reveal only a change run's start. For long runs or remote
// unchanged context, use the full-source reader so the actual evidence is shown.
func gitReviewCanRevealSelection(d *editor.DiffState, selection editor.DiffLineRange) bool {
	if d == nil || selection.End-selection.Start > 8 {
		return false
	}
	for _, h := range d.Hunks() {
		start := h.NewStart
		if selection.Side == editor.DiffOld {
			start = h.OldStart
		}
		if selection.Start >= start-3 && selection.End <= start+3 {
			return true
		}
	}
	return false
}

func gitReviewGoToSelection(d *editor.DiffState, selection editor.DiffLineRange) {
	best, distance := -1, int(^uint(0)>>1)
	for i, h := range d.Hunks() {
		start, end := h.NewStart, h.NewEnd
		if selection.Side == editor.DiffOld {
			start, end = h.OldStart, h.OldEnd
		}
		delta := max(start-selection.Start, selection.Start-max(start, end-1), 0)
		if delta < distance {
			best, distance = i, delta
		}
	}
	d.GoToHunk(best)
	d.SetSelectedLines(selection, true)
}

// Evidence outside a patch hunk opens the captured version, never today's file.
// The returned state owns its selection and scroll, so callers can retain it
// across tab switches and restore their previous DiffState on return.
func gitReviewEvidenceSource(snapshot *review.ReviewSnapshot, e review.EvidenceRef) (*editor.State, error) {
	if err := snapshot.ValidateEvidence(e); err != nil {
		return nil, err
	}
	f := snapshot.File(e.FileID)
	v := f.New
	if e.Side == review.Old {
		v = f.Old
	}
	state := &editor.State{
		Buffer: editor.NewBuffer(v.Content), ReadOnly: true, SoftWrap: true,
		Font: ui.Font{Family: "monospace", Size: textSize(textCode, 0)}, NoFolding: true,
		Label: string(e.Side) + " snapshot " + v.Path,
	}
	if language := editor.LanguageFor(v.Path); language != nil {
		state.Buffer.SetLanguage(language)
	}
	start, end, line := 0, len(v.Content), 1
	for offset := 0; offset < len(v.Content); {
		if line == e.StartLine {
			start = offset
		}
		next := strings.IndexByte(v.Content[offset:], '\n')
		if next < 0 {
			break
		}
		if line == e.EndLine {
			end = offset + next
			break
		}
		offset += next + 1
		line++
	}
	state.Select(start, end)
	return state, nil
}
