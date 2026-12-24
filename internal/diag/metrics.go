package diag

import (
	"encoding/json"
	"errors"
	"jijm/internal/fileutil"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const MetricsFileName = "host-metrics.json"

type Snapshot struct {
	TS       string           `json:"ts,omitempty"`
	Counters map[string]int64 `json:"counters"`
	Gauges   map[string]int64 `json:"gauges,omitempty"`
}

func EmptySnapshot() Snapshot {
	return Snapshot{Counters: map[string]int64{}}
}

func NewSnapshot(counters, gauges map[string]int64, now time.Time) Snapshot {
	if counters == nil {
		counters = map[string]int64{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	return Snapshot{
		TS:       now.UTC().Format(time.RFC3339Nano),
		Counters: counters,
		Gauges:   gauges,
	}
}

func MetricsPath(settingsPath string) string {
	settingsPath = strings.TrimSpace(settingsPath)
	if settingsPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settingsPath), MetricsFileName)
}

func WriteMetrics(path string, snapshot Snapshot) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("diag: metrics path is empty")
	}
	if snapshot.Counters == nil {
		snapshot.Counters = map[string]int64{}
	}
	return fileutil.WriteJSONAtomicWithOptions(path, snapshot, fileutil.AtomicWriteOptions{
		Perm: 0o600, DirPerm: 0o700, NoSync: true,
	})
}

func ReadMetrics(path string) (Snapshot, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return EmptySnapshot(), err
	}
	var snapshot Snapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return EmptySnapshot(), err
	}
	if snapshot.Counters == nil {
		snapshot.Counters = map[string]int64{}
	}
	return snapshot, nil
}
