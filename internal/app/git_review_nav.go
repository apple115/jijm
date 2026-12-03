package app

// SetPatch concatenates hunk text. Selection uses those 0-based buffer lines,
// while the gutter shows original source lines. A GoToHunk index names a run
// of +/- lines, not a patch's @@ header.
type gitReviewLines struct {
	old, new []int
}
