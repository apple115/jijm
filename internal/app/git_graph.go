package app

import (
	"strings"

	"jijm/internal/model"
)

// The Tree tab draws branch topology itself instead of printing git's
// ASCII graph: one lane per active parent wait, so every edge can run from
// row edge to row edge and stay continuous at any row height.
const (
	// gitLaneWidth is one lane's pitch: five lanes read as a 65 DIP gutter.
	gitLaneWidth float32 = 13
	// gitGraphMinWidth keeps a single lane from crowding the subject.
	gitGraphMinWidth float32 = 36
	// gitTreeRowHeight is one Tree row: a single subject line, distinct
	// from History's 44 DIP two-line commit row.
	gitTreeRowHeight float32 = 32
	// gitTreeStroke is the connector width, and the hollow ring's outline.
	gitTreeStroke float32 = 1.75
	// gitTreeRingRadius is the hollow merge / junction ring.
	gitTreeRingRadius float32 = 4.35
	// gitTreeDotRadius is a plain commit's filled dot.
	gitTreeDotRadius float32 = 2.8
)

// gitNodeKind is what a commit's node means: a plain dot, a hollow ring for
// a merge or a lane junction, or the root commit's dot.
type gitNodeKind uint8

const (
	gitNodePlain gitNodeKind = iota
	gitNodeMerge
	gitNodeJunction
	gitNodeRoot
)

// gitGraphRow is one commit's place in the topology: the lane it sits on,
// the lanes that pass it untouched, the lanes arriving from other branches,
// and the lanes its parents leave towards. lane indexes are columns; lane
// colors are fixed by column, never by branch identity.
type gitGraphRow struct {
	lane         int
	incoming     []int
	through      []int
	edges        []int
	ownExisted   bool
	lanes        int
	activeBefore []bool
}

// gitCommitParents returns the commit's full parent hashes. git writes %P as
// a space-separated list; a root commit has none.
func gitCommitParents(commit model.Commit) []string {
	if strings.TrimSpace(commit.Parents) == "" {
		return nil
	}
	return strings.Fields(commit.Parents)
}

// gitNodeKindOf classifies a commit's node from its parents and incoming
// lanes. A merge or fork is a hollow ring; a root is a plain dot.
func gitNodeKindOf(commit model.Commit, row gitGraphRow) gitNodeKind {
	if len(gitCommitParents(commit)) > 1 {
		return gitNodeMerge
	}
	if len(row.incoming) > 0 {
		return gitNodeJunction
	}
	if len(gitCommitParents(commit)) == 0 {
		return gitNodeRoot
	}
	return gitNodePlain
}

// layoutGitGraph assigns commits to lanes, newest first. Each lane remembers
// the parent hash it is waiting for. A commit joins the first matching lane
// (extra waits become incoming edges), its first loaded parent keeps the
// lane, and additional parents curve out into their own lanes. Parents that
// are not in this page stay unconnected instead of leaving a dangling lane.
func layoutGitGraph(commits []model.Commit) []gitGraphRow {
	present := make(map[string]bool, len(commits))
	for _, commit := range commits {
		if commit.Hash != "" {
			present[commit.Hash] = true
		}
	}

	lanes := make([]string, 0, 5)
	rows := make([]gitGraphRow, len(commits))
	for i, commit := range commits {
		activeBefore := make([]bool, len(lanes))
		for j, waiting := range lanes {
			activeBefore[j] = waiting != ""
		}

		lane := -1
		var incoming []int
		for j, waiting := range lanes {
			if commit.Hash != "" && waiting == commit.Hash {
				if lane < 0 {
					lane = j
				} else {
					incoming = append(incoming, j)
				}
			}
		}
		ownExisted := false
		if lane < 0 {
			lane = gitFirstEmptyLane(lanes)
			if lane < 0 {
				lane = len(lanes)
				lanes = append(lanes, "")
				activeBefore = append(activeBefore, false)
			}
		} else {
			ownExisted = activeBefore[lane]
		}
		for j := range lanes {
			if commit.Hash != "" && lanes[j] == commit.Hash {
				lanes[j] = ""
			}
		}

		var edges []int
		firstParent := true
		for _, parent := range gitCommitParents(commit) {
			if !present[parent] {
				continue
			}
			if firstParent {
				lanes[lane] = parent
				edges = append(edges, lane)
				firstParent = false
				continue
			}
			to := gitLaneWaitingFor(lanes, parent)
			if to < 0 {
				to = gitFirstEmptyLane(lanes)
				if to < 0 {
					to = len(lanes)
					lanes = append(lanes, "")
				}
				lanes[to] = parent
			}
			edges = append(edges, to)
		}

		var through []int
		for j := range lanes {
			if j == lane || containsLane(incoming, j) || j >= len(activeBefore) || !activeBefore[j] {
				continue
			}
			through = append(through, j)
		}
		rows[i] = gitGraphRow{
			lane:         lane,
			incoming:     incoming,
			through:      through,
			edges:        edges,
			ownExisted:   ownExisted,
			lanes:        len(lanes),
			activeBefore: activeBefore,
		}
	}
	return rows
}

func gitFirstEmptyLane(lanes []string) int {
	for j, waiting := range lanes {
		if waiting == "" {
			return j
		}
	}
	return -1
}

func gitLaneWaitingFor(lanes []string, hash string) int {
	for j, waiting := range lanes {
		if waiting == hash {
			return j
		}
	}
	return -1
}

func containsLane(lanes []int, lane int) bool {
	for _, j := range lanes {
		if j == lane {
			return true
		}
	}
	return false
}

// gitGraphWidth is the common gutter width every Tree row reserves: at least
// 36 DIP, and wide enough for the widest lane count in this page.
func gitGraphWidth(rows []gitGraphRow) float32 {
	maxLanes := 1
	for _, row := range rows {
		if row.lanes > maxLanes {
			maxLanes = row.lanes
		}
	}
	return max(gitGraphMinWidth, float32(maxLanes)*gitLaneWidth)
}
