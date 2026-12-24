package bot

import (
	"errors"
	"sort"
	"sync"
	"time"
)

type Runs struct {
	mu      sync.Mutex
	store   store
	records []RunRecord
	latest  map[string]RunRecord
}

func OpenRuns(root string) (*Runs, error) {
	if err := ensureRoot(root); err != nil {
		return nil, err
	}
	return openRuns(&fileStore{root: root})
}

func openRuns(s store) (*Runs, error) {
	if s == nil {
		return nil, errors.New("bot: missing store")
	}
	runStore := &Runs{store: s, latest: make(map[string]RunRecord)}
	records, err := s.loadRuns()
	if err != nil {
		return nil, err
	}
	runStore.records = records
	for _, rec := range records {
		runStore.latest[rec.ID] = rec
	}
	return runStore, nil
}

func (s *Runs) Append(rec RunRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.StartedAt.IsZero() {
		rec.StartedAt = time.Now()
	}
	rec.EventIDs = append([]string(nil), rec.EventIDs...)
	rec.ChatIDs = append([]string(nil), rec.ChatIDs...)
	if err := s.store.appendRun(rec); err != nil {
		return err
	}
	s.records = append(s.records, rec)
	s.latest[rec.ID] = rec
	return nil
}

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

func (s *Runs) Record(id string) (RunRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.latest[id]
	return rec, ok
}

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
		if err := s.store.appendRun(next); err != nil {
			return out, err
		}
		s.records = append(s.records, next)
		s.latest[id] = next
		out = append(out, next)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
