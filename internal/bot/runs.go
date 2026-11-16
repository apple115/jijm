package bot

import (
	"sort"
	"sync"
	"time"
)

// Runs is the append-only run journal. The latest record for an id wins.
type Runs struct {
	mu      sync.Mutex
	root    string
	records []RunRecord
	latest  map[string]RunRecord
}

// OpenRuns loads the run journal under root.
func OpenRuns(root string) (*Runs, error) {
	if err := ensureRoot(root); err != nil {
		return nil, err
	}
	s := &Runs{root: root, latest: make(map[string]RunRecord)}
	records, err := readJSONLines[RunRecord](runsPath(root))
	if err != nil {
		return nil, err
	}
	s.records = records
	for _, rec := range records {
		s.latest[rec.ID] = rec
	}
	return s, nil
}

// Append writes one run record. The journal is append-only; a run writes a
// running record before the Runner starts and a terminal record afterwards.
func (s *Runs) Append(rec RunRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.StartedAt.IsZero() {
		rec.StartedAt = time.Now()
	}
	rec.EventIDs = append([]string(nil), rec.EventIDs...)
	rec.ChatIDs = append([]string(nil), rec.ChatIDs...)
	if err := appendJSONLine(runsPath(s.root), rec); err != nil {
		return err
	}
	s.records = append(s.records, rec)
	s.latest[rec.ID] = rec
	return nil
}

// Latest returns one record per run id, ordered by start time.
func (s *Runs) Latest() []RunRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RunRecord, 0, len(s.latest))
	for _, rec := range s.latest {
		rec.EventIDs = append([]string(nil), rec.EventIDs...)
		rec.ChatIDs = append([]string(nil), rec.ChatIDs...)
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].StartedAt.Before(out[j].StartedAt)
	})
	return out
}

// Record returns the latest record for one run id.
func (s *Runs) Record(id string) (RunRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.latest[id]
	return rec, ok
}

// MarkRunningInterrupted appends an interrupted record for every run that was
// still running when the previous process stopped. The inbox cursor already
// keeps the corresponding events pending, so the next Tick retries them.
func (s *Runs) MarkRunningInterrupted(now time.Time) ([]RunRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []RunRecord
	for id, rec := range s.latest {
		if rec.Status != RunStatusRunning {
			continue
		}
		finished := now
		next := rec
		next.Status = RunStatusInterrupted
		next.FinishedAt = &finished
		next.Error = "process stopped before the run finished"
		if err := appendJSONLine(runsPath(s.root), next); err != nil {
			return out, err
		}
		s.records = append(s.records, next)
		s.latest[id] = next
		out = append(out, next)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
