package app

import (
	"sort"
	"time"

	"jijm/internal/host"
)

// sidebarRunRank puts the runs that need a person first, then the ones
// still working, then everything else.
func sidebarRunRank(r Run) int {
	switch r.Status {
	case "blocked":
		return 0
	case "working":
		return 1
	default:
		return 2
	}
}

// sidebarRuns is the Runs section's order: blocked first, working next,
// then the rest, newest first within each rank. The caller's list is not
// reordered.
func sidebarRuns(runs []Run) []Run {
	out := append([]Run(nil), runs...)
	sort.SliceStable(out, func(i, j int) bool {
		if left, right := sidebarRunRank(out[i]), sidebarRunRank(out[j]); left != right {
			return left < right
		}
		return out[i].CreatedMS > out[j].CreatedMS
	})
	return out
}

var (
	runsFrom       = host.RunsFrom
	terminalStatus = host.TerminalStatus
)

// runAge is the run card's relative timestamp: the compact age of the run,
// empty when the terminal reported no creation time.
func runAge(r Run, now time.Time) string {
	if r.CreatedMS == 0 {
		return ""
	}
	return relativeTime(int64(r.CreatedMS/1000), now)
}

// runAgeTip is the absolute time behind runAge, so resting on the timestamp
// shows when the run started and, once finished, when it ended.
func runAgeTip(r Run) string {
	if r.CreatedMS == 0 {
		return ""
	}
	tip := "创建于 " + formatRunTime(r.CreatedMS)
	if r.FinishedMS != 0 {
		tip += " · 结束于 " + formatRunTime(r.FinishedMS)
	}
	return tip
}

func formatRunTime(ms uint64) string {
	return time.UnixMilli(int64(ms)).Local().Format("2006-01-02 15:04:05")
}
