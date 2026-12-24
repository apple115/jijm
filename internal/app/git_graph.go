package app

import (
	"strings"

	"jijm/internal/model"
)

const (
	gitLaneWidth float32 = 13

	gitGraphMinWidth float32 = 36

	gitTreeRowHeight float32 = 32

	gitTreeStroke float32 = 1.75

	gitTreeRingRadius float32 = 4.35

	gitTreeDotRadius float32 = 2.8
)

type gitNodeKind uint8

const (
	gitNodePlain gitNodeKind = iota
	gitNodeMerge
	gitNodeJunction
	gitNodeRoot
)

type gitGraphRow struct {
	lane         int
	incoming     []int
	through      []int
	edges        []int
	ownExisted   bool
	lanes        int
	activeBefore []bool
}

func gitCommitParents(commit model.Commit) []string {
	if strings.TrimSpace(commit.Parents) == "" {
		return nil
	}
	return strings.Fields(commit.Parents)
}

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

func gitGraphWidth(rows []gitGraphRow) float32 {
	maxLanes := 1
	for _, row := range rows {
		if row.lanes > maxLanes {
			maxLanes = row.lanes
		}
	}
	return max(gitGraphMinWidth, float32(maxLanes)*gitLaneWidth)
}
