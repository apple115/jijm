package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"jijm/internal/diag"
)

func TestStatusJSONPrintsMobileStateAndEmptyMetrics(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"status", "--json", "--settings", settings, "--mobile", mobile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status --json exit = %d, stderr = %q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "enabled:") {
		t.Fatalf("status --json printed the plain output: %q", stdout.String())
	}
	var report statusReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode status json: %v: %q", err, stdout.String())
	}
	if report.Enabled || report.Listening || report.Port != port {
		t.Fatalf("report = %#v", report)
	}
	if report.Devices == nil || len(report.Devices) != 0 {
		t.Fatalf("devices = %#v, want an empty list", report.Devices)
	}
	if report.Metrics.Counters == nil || len(report.Metrics.Counters) != 0 || report.Metrics.TS != "" {
		t.Fatalf("metrics = %#v, want an empty snapshot", report.Metrics)
	}
}

func TestStatusJSONReadsLastMetricsSnapshot(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)
	want := diag.NewSnapshot(
		map[string]int64{diag.CounterTurnsDone: 5, diag.CounterBlobPuts: 2},
		map[string]int64{"chats": 3},
		time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC),
	)
	if err := diag.WriteMetrics(diag.MetricsPath(settings), want); err != nil {
		t.Fatalf("write metrics: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"status", "--json", "--settings", settings, "--mobile", mobile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status --json exit = %d, stderr = %q", code, stderr.String())
	}
	var report statusReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode status json: %v: %q", err, stdout.String())
	}
	if report.Metrics.TS != want.TS {
		t.Fatalf("metrics ts = %q, want %q", report.Metrics.TS, want.TS)
	}
	if report.Metrics.Counters[diag.CounterTurnsDone] != 5 || report.Metrics.Counters[diag.CounterBlobPuts] != 2 {
		t.Fatalf("metrics counters = %#v", report.Metrics.Counters)
	}
	if report.Metrics.Gauges["chats"] != 3 {
		t.Fatalf("metrics gauges = %#v", report.Metrics.Gauges)
	}
}

func TestHostRuntimeWritesMetricsOnStop(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	writeMobileFile(t, mobile, false, 0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt, _, err := startHostRuntime(ctx, io.Discard)
	if err != nil {
		t.Fatalf("startHostRuntime: %v", err)
	}
	rt.counters.Inc(diag.CounterSyncBatches)
	rt.stop()

	snapshot, err := diag.ReadMetrics(diag.MetricsPath(settings))
	if err != nil {
		t.Fatalf("read metrics after stop: %v", err)
	}
	if snapshot.TS == "" {
		t.Fatal("metrics snapshot has no timestamp")
	}
	if snapshot.Counters[diag.CounterSyncBatches] != 1 {
		t.Fatalf("sync batches = %d, want 1", snapshot.Counters[diag.CounterSyncBatches])
	}
	if _, ok := snapshot.Gauges["chats"]; !ok {
		t.Fatalf("gauges = %#v, want chat counts", snapshot.Gauges)
	}
	if _, err := time.Parse(time.RFC3339Nano, snapshot.TS); err != nil {
		t.Fatalf("metrics ts %q is not RFC3339Nano: %v", snapshot.TS, err)
	}
}

func TestRunWritesJSONLogLines(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, true, port)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"run", "--settings", settings, "--mobile", mobile}, &stdout, &stderr)
	}()
	waitForText(t, &stderr, "listening on UDP")
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit = %d, stderr = %q", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not exit after cancel")
	}

	var record map[string]any
	for _, line := range strings.Split(strings.TrimSpace(stderr.String()), "\n") {
		if !strings.Contains(line, "listening on UDP") {
			continue
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("listener line is not JSON: %q: %v", line, err)
		}
	}
	if record == nil {
		t.Fatalf("no listener log line in %q", stderr.String())
	}
	ts, ok := record["ts"].(string)
	if !ok {
		t.Fatalf("listener ts = %#v", record["ts"])
	}
	if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
		t.Fatalf("listener ts %q is not RFC3339Nano: %v", ts, err)
	}
	if record["level"] != "info" {
		t.Fatalf("listener level = %#v", record["level"])
	}
	msg, _ := record["msg"].(string)
	if !strings.Contains(msg, "0 paired") {
		t.Fatalf("listener msg = %q", msg)
	}
}
