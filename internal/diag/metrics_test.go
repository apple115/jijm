package diag

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteReadMetrics(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, MetricsFileName)
	now := time.Date(2026, 12, 6, 10, 30, 0, 0, time.UTC)
	snapshot := NewSnapshot(
		map[string]int64{CounterTurnsDone: 4, CounterBlobPuts: 2},
		map[string]int64{"chats": 7},
		now,
	)
	if err := WriteMetrics(path, snapshot); err != nil {
		t.Fatalf("WriteMetrics: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read metrics: %v", err)
	}
	if len(raw) == 0 || raw[0] != '{' {
		t.Fatalf("metrics file is not JSON: %q", raw)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != MetricsFileName {
			t.Fatalf("atomic write left %q behind", entry.Name())
		}
	}

	got, err := ReadMetrics(path)
	if err != nil {
		t.Fatalf("ReadMetrics: %v", err)
	}
	if got.TS != "2026-12-06T10:30:00Z" {
		t.Fatalf("ts = %q", got.TS)
	}
	if got.Counters[CounterTurnsDone] != 4 || got.Counters[CounterBlobPuts] != 2 {
		t.Fatalf("counters = %#v", got.Counters)
	}
	if got.Gauges["chats"] != 7 {
		t.Fatalf("gauges = %#v", got.Gauges)
	}
}

func TestReadMetricsMissingAndEmpty(t *testing.T) {
	dir := t.TempDir()
	_, err := ReadMetrics(filepath.Join(dir, MetricsFileName))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing metrics error = %v, want ErrNotExist", err)
	}
	snapshot := EmptySnapshot()
	if snapshot.Counters == nil {
		t.Fatal("EmptySnapshot has nil counters")
	}
	if snapshot.TS != "" || len(snapshot.Gauges) != 0 {
		t.Fatalf("EmptySnapshot = %#v", snapshot)
	}
}

func TestMetricsPath(t *testing.T) {
	if got := MetricsPath("/home/user/.config/jijm/settings.json"); got != "/home/user/.config/jijm/"+MetricsFileName {
		t.Fatalf("MetricsPath = %q", got)
	}
	if got := MetricsPath("  "); got != "" {
		t.Fatalf("empty MetricsPath = %q", got)
	}
}

func TestWriteMetricsRejectsEmptyPath(t *testing.T) {
	if err := WriteMetrics("", EmptySnapshot()); err == nil {
		t.Fatal("WriteMetrics accepted an empty path")
	}
}
