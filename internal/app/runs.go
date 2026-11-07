package app

import (
	"sort"
	"strings"

	"jijm/internal/hc"
)

// Run is the GUI's view of a logical task, built from a terminal's
// jijm.* labels (docs/architecture.md 8.2). It holds plain data only.
type Run struct {
	ID          string // 16-hex value of label jijm.run
	Terminal    string // address, such as t7 or box/t7
	Kind        string // claude / codex / pi
	Project     string // 8-hex value of label jijm.project, or ""
	ChatID      string // 8-hex value of label jijm.chat, or ""
	Host        string // "" = this machine
	Name        string // terminal name or title, for display
	Cwd         string
	State       string // live / finished / lost / removed
	Status      string // OSC 7501 state, or unknown when not reported
	StatusKind  string // blocked only: permission / question / auth
	StatusMsg   string // the program's own words
	StatusApp   string
	StatusTitle string
	Progress    *uint8 // 0..100 when the program reports one
	Turn        uint64
	CreatedMS   uint64
	FinishedMS  uint64
}

// Title is what the sidebar calls the run.
func (r Run) Title() string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}

// runsFrom projects the terminal state into runs: only terminals with a
// jijm.run label belong to the Runs list (docs/architecture.md 5.1).
func runsFrom(s hc.State) []Run {
	byID := make(map[string]Run)
	for _, addr := range s.Addresses() {
		t := s.Terminals[addr]
		// The Shell tab's own terminal is not a run: it stays out of the
		// sidebar, its cards and its notifications.
		if t.Labels[shellLabel] == "1" {
			continue
		}
		id := strings.TrimSpace(t.Labels["jijm.run"])
		if id == "" {
			continue
		}
		run := Run{
			ID:          id,
			Terminal:    t.Address,
			Kind:        t.Labels["jijm.kind"],
			Project:     strings.TrimSpace(t.Labels["jijm.project"]),
			ChatID:      strings.TrimSpace(t.Labels["jijm.chat"]),
			Host:        hostOf(t.Address),
			Name:        displayName(t),
			Cwd:         t.Cwd,
			State:       t.State,
			Status:      terminalStatus(t),
			StatusKind:  statusField(t, func(s *hc.Status) string { return s.Kind }),
			StatusMsg:   statusField(t, func(s *hc.Status) string { return s.Msg }),
			StatusApp:   statusField(t, func(s *hc.Status) string { return s.App }),
			StatusTitle: statusField(t, func(s *hc.Status) string { return s.Title }),
			Turn:        t.Turn,
			CreatedMS:   t.CreatedMS,
		}
		if t.FinishedMS != nil {
			run.FinishedMS = *t.FinishedMS
		}
		if t.Status != nil {
			run.Progress = t.Status.Progress
		}
		prev, ok := byID[id]
		if ok && !preferRun(run, prev) {
			continue
		}
		byID[id] = run
	}

	runs := make([]Run, 0, len(byID))
	for _, r := range byID {
		runs = append(runs, r)
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].CreatedMS != runs[j].CreatedMS {
			return runs[i].CreatedMS < runs[j].CreatedMS
		}
		return runs[i].Terminal < runs[j].Terminal
	})
	return runs
}

// preferRun keeps the live terminal when one run id appears twice, and
// otherwise the first address in order.
func preferRun(next, prev Run) bool {
	if next.State == "live" && prev.State != "live" {
		return true
	}
	if next.State != "live" && prev.State == "live" {
		return false
	}
	return next.Terminal < prev.Terminal
}

func hostOf(address string) string {
	host, _, ok := strings.Cut(address, "/")
	if !ok {
		return ""
	}
	return host
}

func displayName(t hc.Terminal) string {
	if t.Name != nil && strings.TrimSpace(*t.Name) != "" {
		return strings.TrimSpace(*t.Name)
	}
	if strings.TrimSpace(t.Title) != "" {
		return strings.TrimSpace(t.Title)
	}
	return ""
}

// terminalStatus never guesses: without an OSC 7501 report the state is
// unknown (docs/architecture.md 9.1, ADR 11).
func terminalStatus(t hc.Terminal) string {
	switch t.State {
	case "finished", "lost", "removed":
		return t.State
	}
	if !t.Reported {
		return "unknown"
	}
	if t.Status != nil && t.Status.State != "" {
		return t.Status.State
	}
	return "unknown"
}

func statusField(t hc.Terminal, fn func(*hc.Status) string) string {
	if t.Status == nil || !t.Reported {
		return ""
	}
	return strings.TrimSpace(fn(t.Status))
}
