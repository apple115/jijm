package app

// The history's tree is computed and drawn, not printed.
//
// Git prints its own graph as ASCII art, one character per lane, and a text
// line's height is what keeps the pipes touching. Drawing the tree here lets
// a row be 36 DIP tall — air above and below the subject — and still keep
// every lane continuous: the lanes belong to this layout, so they can be
// drawn from edge to edge of any row height.
const (
	// gitLaneWidth is one lane's pitch: two lanes read as a 20 DIP gutter.
	gitLaneWidth float32 = 10
	// gitNodeRadius draws a 5 DIP node: a mark, not a bullet.
	gitNodeRadius float32 = 2.5
	// gitLogRowHeight is one commit: the hash, the subject and the age on
	// one baseline with air above and below, as the inspector's other lists.
	gitLogRowHeight float32 = 36
	// gitDayCapHeight is a day's caption row.
	gitDayCapHeight float32 = 26
)

// gitNodeKind is what a commit's node means, in the design's three marks:
// the newest commit is the one filled ink dot, a merge or fork is a hollow
// ink ring, and every other commit is a hollow hairline ring.
type gitNodeKind uint8

const (
	gitNodePlain gitNodeKind = iota
	gitNodeMerge
	gitNodeHead
)

// gitGraphRow is one commit's place in the tree: the lane it sits on, the
// lanes that pass it untouched, and the lanes its parents leave towards.
type gitGraphRow struct {
	lane     int
	through  []bool
	incoming []int // lanes whose branch merges into this commit
	edges    []int // lanes this commit's parents leave towards
	lanes    int
}
