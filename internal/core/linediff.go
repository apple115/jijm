package core

import (
	"fmt"
	"strconv"
	"strings"
)

// LineEdit is one line-level edit produced by Myers diff.
type LineEdit struct {
	Kind byte // ' ', '+' or '-'
	Text string
}

// PatchHunk is one hunk parsed from a unified diff or apply_patch body.
type PatchHunk struct {
	OldStart int
	OldLines int
	NewStart int
	NewLines int
	HasRange bool
	Lines    []string
}

// SplitLines splits text into lines without a spurious trailing empty line for
// a single trailing newline.
func SplitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// JoinLines joins lines back into newline-terminated text.
func JoinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// LineEdits computes line-level edits from a to b using Myers diff, falling
// back to whole-replacement above line or edit-distance caps.
func LineEdits(a, b []string) []LineEdit {
	const maxLines = 20000
	const maxDistance = 1500
	if len(a)+len(b) > maxLines {
		return wholeReplacement(a, b)
	}
	n, m := len(a), len(b)
	v := map[int]int{1: 0}
	var trace []map[int]int
	for d := 0; d <= n+m; d++ {
		snapshot := make(map[int]int, len(v))
		for k, x := range v {
			snapshot[k] = x
		}
		trace = append(trace, snapshot)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[k-1] < v[k+1]) {
				x = v[k+1]
			} else {
				x = v[k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[k] = x
			if x >= n && y >= m {
				return backtrackLineEdits(trace, a, b)
			}
		}
		if d > maxDistance {
			break
		}
	}
	return wholeReplacement(a, b)
}

func backtrackLineEdits(trace []map[int]int, a, b []string) []LineEdit {
	x, y := len(a), len(b)
	var reversed []LineEdit
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[k-1] < v[k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			reversed = append(reversed, LineEdit{Kind: ' ', Text: a[x-1]})
			x, y = x-1, y-1
		}
		if d == 0 {
			break
		}
		if x == prevX {
			reversed = append(reversed, LineEdit{Kind: '+', Text: b[prevY]})
			y--
		} else {
			reversed = append(reversed, LineEdit{Kind: '-', Text: a[prevX]})
			x--
		}
	}
	edits := make([]LineEdit, len(reversed))
	for i := range reversed {
		edits[len(reversed)-1-i] = reversed[i]
	}
	return edits
}

func wholeReplacement(a, b []string) []LineEdit {
	edits := make([]LineEdit, 0, len(a)+len(b))
	for _, line := range a {
		edits = append(edits, LineEdit{Kind: '-', Text: line})
	}
	for _, line := range b {
		edits = append(edits, LineEdit{Kind: '+', Text: line})
	}
	return edits
}

// LineDiffCounts counts added and deleted lines between oldText and newText.
func LineDiffCounts(oldText, newText string) (added, deleted int) {
	oldLines, newLines := SplitLines(oldText), SplitLines(newText)
	// A created or deleted file is all insertions or all deletions; Myers would
	// still copy one map per edit distance step to rediscover that.
	if len(oldLines) == 0 {
		return len(newLines), 0
	}
	if len(newLines) == 0 {
		return 0, len(oldLines)
	}
	for _, e := range LineEdits(oldLines, newLines) {
		switch e.Kind {
		case '+':
			added++
		case '-':
			deleted++
		}
	}
	if added == 0 && deleted == 0 && oldText != newText {
		oldNL := strings.HasSuffix(oldText, "\n")
		newNL := strings.HasSuffix(newText, "\n")
		if oldNL && !newNL {
			return 0, 1
		}
		if !oldNL && newNL {
			return 1, 0
		}
	}
	return added, deleted
}

// UnifiedPatch builds a unified diff patch with 3 lines of context between
// oldText and newText, along with its added and deleted line counts.
func UnifiedPatch(path, oldText, newText string) (patch string, added, deleted int) {
	edits := LineEdits(SplitLines(oldText), SplitLines(newText))
	for _, e := range edits {
		switch e.Kind {
		case '+':
			added++
		case '-':
			deleted++
		}
	}
	var out strings.Builder
	out.WriteString("--- a/" + path + "\n+++ b/" + path + "\n")
	writeUnifiedHunks(&out, edits, 3)
	return out.String(), added, deleted
}

func writeUnifiedHunks(out *strings.Builder, edits []LineEdit, contextLines int) {
	prefixOld := make([]int, len(edits)+1)
	prefixNew := make([]int, len(edits)+1)
	for i, e := range edits {
		prefixOld[i+1], prefixNew[i+1] = prefixOld[i], prefixNew[i]
		switch e.Kind {
		case ' ':
			prefixOld[i+1]++
			prefixNew[i+1]++
		case '-':
			prefixOld[i+1]++
		case '+':
			prefixNew[i+1]++
		}
	}
	for i := 0; i < len(edits); {
		if edits[i].Kind == ' ' {
			i++
			continue
		}
		start, last, j := i, i, i
		for j < len(edits) {
			if edits[j].Kind != ' ' {
				last = j
			}
			if j-last > 2*contextLines {
				break
			}
			j++
		}
		for n := 0; start > 0 && n < contextLines && edits[start-1].Kind == ' '; n++ {
			start--
		}
		end := last + 1
		for n := 0; end < len(edits) && n < contextLines && edits[end].Kind == ' '; n++ {
			end++
		}
		oldCount := prefixOld[end] - prefixOld[start]
		newCount := prefixNew[end] - prefixNew[start]
		oldFrom, newFrom := prefixOld[start]+1, prefixNew[start]+1
		if oldCount == 0 {
			oldFrom = prefixOld[start]
		}
		if newCount == 0 {
			newFrom = prefixNew[start]
		}
		fmt.Fprintf(out, "@@ -%d,%d +%d,%d @@\n", oldFrom, oldCount, newFrom, newCount)
		for _, e := range edits[start:end] {
			out.WriteByte(e.Kind)
			out.WriteString(e.Text)
			out.WriteByte('\n')
		}
		i = end
	}
}

// ParsePatchHunks parses numbered unified diff hunks (preserving 0 line
// numbers), context-anchored apply_patch headers (`@@ func foo()`), bare `@@`
// headers, and `*** Add File:` bodies that omit `@@`.
func ParsePatchHunks(patch string) []PatchHunk {
	normalized := strings.ReplaceAll(patch, "\r\n", "\n")
	lines := strings.Split(strings.TrimSuffix(normalized, "\n"), "\n")
	var hunks []PatchHunk
	var cur *PatchHunk
	inAddFile := false
	sawHunk := false
	var addLines []string
	flushAdd := func() {
		if inAddFile && !sawHunk && len(addLines) > 0 {
			hunks = append(hunks, PatchHunk{Lines: addLines})
		}
		inAddFile = false
		sawHunk = false
		addLines = nil
	}
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "*** Add File: "):
			flushAdd()
			cur = nil
			inAddFile = true
			continue
		case strings.HasPrefix(line, "*** Update File: "),
			strings.HasPrefix(line, "*** Delete File: "),
			line == "*** End Patch":
			flushAdd()
			cur = nil
			continue
		case strings.HasPrefix(line, "*** "),
			strings.HasPrefix(line, "diff --git "):
			cur = nil
			continue
		}
		if line == "@@" || strings.HasPrefix(line, "@@ ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[0] == "@@" && strings.HasPrefix(fields[1], "-") {
				if oldStart, oldLines, okOld := parsePatchRange(fields[1]); okOld {
					newStart, newLines := 1, 1
					if len(fields) >= 3 && strings.HasPrefix(fields[2], "+") {
						if ns, nl, okNew := parsePatchRange(fields[2]); okNew {
							newStart, newLines = ns, nl
						}
					}
					hunks = append(hunks, PatchHunk{
						OldStart: oldStart, OldLines: oldLines,
						NewStart: newStart, NewLines: newLines,
						HasRange: true,
					})
					sawHunk = true
					cur = &hunks[len(hunks)-1]
					continue
				}
			}
			hunks = append(hunks, PatchHunk{HasRange: false})
			sawHunk = true
			cur = &hunks[len(hunks)-1]
			continue
		}
		if cur != nil && line != "" && (line[0] == '+' || line[0] == '-' || line[0] == ' ' || line[0] == '\\') {
			cur.Lines = append(cur.Lines, line)
		} else if inAddFile && !sawHunk && strings.HasPrefix(line, "+") {
			addLines = append(addLines, line)
		}
	}
	flushAdd()
	return hunks
}

// parsePatchRange parses a `-start[,count]` or `+start[,count]` hunk range,
// preserving 0 (for `@@ -0,0 +1,N @@` and `@@ -1,N +0,0 @@`).
func parsePatchRange(s string) (start, lines int, ok bool) {
	if len(s) < 2 {
		return 0, 0, false
	}
	rest := s[1:]
	lines = 1
	if i := strings.IndexByte(rest, ','); i >= 0 {
		n, err := strconv.Atoi(rest[i+1:])
		if err != nil || n < 0 {
			return 0, 0, false
		}
		lines = n
		rest = rest[:i]
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, 0, false
	}
	return n, lines, true
}

// CountPatchLines counts added and deleted lines across all hunks in patch.
func CountPatchLines(patch string) (added, deleted int) {
	for _, h := range ParsePatchHunks(patch) {
		for _, line := range h.Lines {
			switch {
			case strings.HasPrefix(line, "+"):
				added++
			case strings.HasPrefix(line, "-"):
				deleted++
			}
		}
	}
	return added, deleted
}

// CountFileEditLines totals line changes across a list of ChatFileEdit ops.
// A write counts only its additions because overwritten bytes are not in the op.
func CountFileEditLines(ops []ChatFileEdit) (added, deleted int) {
	for _, op := range ops {
		switch op.Kind {
		case "write":
			added += len(SplitLines(op.NewText))
		case "replace":
			a, d := LineDiffCounts(op.OldText, op.NewText)
			added += a
			deleted += d
		case "patch":
			a, d := CountPatchLines(op.Patch)
			added += a
			deleted += d
		}
	}
	return added, deleted
}
