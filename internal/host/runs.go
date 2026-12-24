package host

import (
	"sort"
	"strings"

	"jijm/internal/core"
	"jijm/internal/model"
)

func RunsFrom(s model.State) []core.Run {
	byID := make(map[string]core.Run)
	for _, addr := range s.Addresses() {
		t := s.Terminals[addr]
		if t.Labels["jijm.terminal"] == "1" || t.Labels["jijm.shell"] == "1" {
			continue
		}
		id := strings.TrimSpace(t.Labels["jijm.run"])
		if id == "" {
			continue
		}
		run := core.Run{
			ID:          id,
			Terminal:    t.Address,
			Kind:        t.Labels["jijm.kind"],
			Project:     strings.TrimSpace(t.Labels["jijm.project"]),
			ChatID:      strings.TrimSpace(t.Labels["jijm.chat"]),
			Host:        hostOf(t.Address),
			Name:        displayName(t),
			Cwd:         t.Cwd,
			State:       t.State,
			Status:      TerminalStatus(t),
			StatusKind:  statusField(t, func(s *model.TerminalStatus) string { return s.Kind }),
			StatusMsg:   statusField(t, func(s *model.TerminalStatus) string { return s.Msg }),
			StatusApp:   statusField(t, func(s *model.TerminalStatus) string { return s.App }),
			StatusTitle: statusField(t, func(s *model.TerminalStatus) string { return s.Title }),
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

	runs := make([]core.Run, 0, len(byID))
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

func preferRun(next, prev core.Run) bool {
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

func displayName(t model.Terminal) string {
	if t.Name != nil && strings.TrimSpace(*t.Name) != "" {
		return strings.TrimSpace(*t.Name)
	}
	if strings.TrimSpace(t.Title) != "" {
		return strings.TrimSpace(t.Title)
	}
	return ""
}

func TerminalStatus(t model.Terminal) string {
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

func statusField(t model.Terminal, fn func(*model.TerminalStatus) string) string {
	if t.Status == nil || !t.Reported {
		return ""
	}
	return strings.TrimSpace(fn(t.Status))
}
