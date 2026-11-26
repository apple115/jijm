package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/model"
)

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

// gitGraphLayout walks the page newest-first and gives every commit a lane
// the way Git's own --graph does: the walk remembers which hash each lane
// is waiting for, a commit takes the lane waiting for it (or the first free
// one), its first parent keeps that same lane — which is why history runs
// as one vertical line — and each further parent either lands on a lane
// already waiting for it or opens a new one.
//
// No relation is inferred from the visible page or its order beyond what
// each commit's own parent list says.
func gitGraphLayout(commits []model.Commit) []gitGraphRow {
	lanes := make([]string, 0, 8)
	rows := make([]gitGraphRow, len(commits))

	find := func(hash string) int {
		for i, want := range lanes {
			if want == hash {
				return i
			}
		}
		return -1
	}
	alloc := func(hash string) int {
		for i, want := range lanes {
			if want == "" {
				lanes[i] = hash
				return i
			}
		}
		lanes = append(lanes, hash)
		return len(lanes) - 1
	}

	for i, commit := range commits {
		active := make([]bool, len(lanes))
		for j, want := range lanes {
			active[j] = want != ""
		}
		// Every lane waiting for this hash converges on it: the first one
		// keeps the commit, the rest arrive from the side and close.
		lane, incoming := -1, make([]int, 0, 2)
		for j, want := range lanes {
			if want != commit.Hash {
				continue
			}
			if lane < 0 {
				lane = j
			} else {
				incoming = append(incoming, j)
			}
			lanes[j] = ""
		}
		if lane < 0 {
			lane = alloc("")
			lanes[lane] = ""
		}
		parents := strings.Fields(commit.Parents)
		edges := make([]int, 0, len(parents))
		if len(parents) > 0 {
			// The first parent continues in this lane: a straight line.
			lanes[lane] = parents[0]
			edges = append(edges, lane)
			for _, parent := range parents[1:] {
				to := find(parent)
				if to < 0 {
					to = alloc(parent)
				}
				edges = append(edges, to)
			}
		}
		through := make([]bool, len(lanes))
		for j := range through {
			through[j] = j != lane && j < len(active) && active[j]
		}
		rows[i] = gitGraphRow{lane: lane, through: through, incoming: incoming, edges: edges, lanes: len(lanes)}
	}
	return rows
}

// gitGraphWidth is the gutter's width: the widest row of the page, in lanes,
// so every lane keeps one x from the top of the page to the bottom.
func gitGraphWidth(rows []gitGraphRow) float32 {
	lanes := 0
	for _, row := range rows {
		lanes = max(lanes, row.lanes)
	}
	return float32(lanes) * gitLaneWidth
}

// gitGraphCell draws one commit's row of the tree: the lanes passing it, the
// line coming down into the node, a curve out to each further parent, and
// the node itself.
func gitGraphCell(c *ui.Context, row gitGraphRow, width, height float32, kind gitNodeKind, hovered *bool) ui.Element {
	t := c.Theme()
	lane := gitLaneColor(t)
	hot := gitLaneColorHover(t)
	ring := inkTertiaryColor(t)
	return ui.Box(c).Shrink(0).Width(width).Height(height).Label("git graph").
		Draw(func(p *ui.Painter, r ui.Rect) {
			// The row answers "hovered?" after its children are built, and
			// this closure paints later still, so the pointer carries the
			// state the lanes should be drawn with.
			if hovered != nil && *hovered {
				lane = hot
			}
			mid := r.Y + r.H/2
			x := func(l float32) float32 { return r.X + (l+0.5)*gitLaneWidth }
			nodeX := x(float32(row.lane))
			for j, passes := range row.through {
				if !passes {
					continue
				}
				lx := x(float32(j))
				p.StrokePolyline([][2]float32{{lx, r.Y}, {lx, r.Y + r.H}}, 1, lane)
			}
			// A branch that merged here arrives from its own lane above and
			// curves into the node.
			for _, from := range row.incoming {
				fromX := x(float32(from))
				var path ui.Path
				path.MoveTo(fromX, r.Y)
				path.QuadTo(fromX, mid, nodeX, mid)
				p.StrokePath(&path, 1, lane)
			}
			// The line down into the node, then out to each parent. A first
			// parent stays in the node's lane; every other parent curves
			// towards its own lane at the row's bottom edge.
			p.StrokePolyline([][2]float32{{nodeX, r.Y}, {nodeX, mid}}, 1, lane)
			for _, to := range row.edges {
				toX := x(float32(to))
				if to == row.lane {
					p.StrokePolyline([][2]float32{{nodeX, mid}, {nodeX, r.Y + r.H}}, 1, lane)
					continue
				}
				var path ui.Path
				path.MoveTo(nodeX, mid)
				path.QuadTo(nodeX, r.Y+r.H, toX, r.Y+r.H)
				p.StrokePath(&path, 1, lane)
			}
			drawGitNode(p, nodeX, mid, kind, t, ring)
		})
}

// gitLaneColor is the lane rule: one step darker than the hairline, so a
// lane reads at a glance and never competes with the subject's ink.
func gitLaneColor(t *ui.Theme) ui.Color {
	return t.Border.Mix(t.TextMuted, 0.2)
}

// gitLaneColorHover is that rule under the pointer: the row's own wash is
// already there, so the lanes come up one more step to stay legible on it.
func gitLaneColorHover(t *ui.Theme) ui.Color {
	return t.Border.Mix(t.TextMuted, 0.55)
}

// drawGitNode is one 5 DIP mark. A ring is left hollow so the row's own
// paper (or its hover wash) shows through the middle.
func drawGitNode(p *ui.Painter, x, y float32, kind gitNodeKind, t *ui.Theme, ring ui.Color) {
	var path ui.Path
	path.Circle(x, y, gitNodeRadius)
	switch kind {
	case gitNodeHead:
		p.FillPath(&path, t.Text)
	case gitNodeMerge:
		p.StrokePath(&path, 1.25, t.Text)
	default:
		p.StrokePath(&path, 1, ring)
	}
}
