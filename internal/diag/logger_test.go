package diag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func decodeLogLine(t *testing.T, line string) map[string]any {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		t.Fatalf("log line is not JSON: %q: %v", line, err)
	}
	return record
}

func TestLoggerWritesJSONLines(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf)
	if err := logger.Info("hello", map[string]any{"chat_id": "c1", "count": 3, "ok": true}); err != nil {
		t.Fatalf("Info: %v", err)
	}
	if err := logger.Error("boom", nil); err != nil {
		t.Fatalf("Error: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2: %q", len(lines), buf.String())
	}
	first := decodeLogLine(t, lines[0])
	if first["level"] != "info" || first["msg"] != "hello" {
		t.Fatalf("first record = %#v", first)
	}
	if first["chat_id"] != "c1" || first["count"] != float64(3) || first["ok"] != true {
		t.Fatalf("first fields = %#v", first)
	}
	ts, ok := first["ts"].(string)
	if !ok {
		t.Fatalf("ts = %#v, want a string", first["ts"])
	}
	if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
		t.Fatalf("ts %q is not RFC3339Nano: %v", ts, err)
	}
	second := decodeLogLine(t, lines[1])
	if second["level"] != "error" || second["msg"] != "boom" {
		t.Fatalf("second record = %#v", second)
	}
	if _, ok := second["chat_id"]; ok {
		t.Fatalf("second record inherited fields: %#v", second)
	}
}

func TestLoggerBoundsAndReservesFields(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf)
	fields := map[string]any{
		"ts":     "override",
		"level":  "override",
		"msg":    "override",
		"a_long": strings.Repeat("a", maxLogFieldValue*4),
	}
	for i := 0; i < maxLogFields*4; i++ {
		fields[fmt.Sprintf("k%03d", i)] = i
	}
	if err := logger.Log(LevelWarn, "bounded", fields); err != nil {
		t.Fatalf("Log: %v", err)
	}

	record := decodeLogLine(t, strings.TrimSpace(buf.String()))
	if record["level"] != "warn" || record["msg"] != "bounded" {
		t.Fatalf("reserved fields were overridden: %#v", record)
	}
	if record["ts"] == "override" {
		t.Fatalf("ts field was overridden: %#v", record)
	}
	if long, ok := record["a_long"].(string); !ok || len([]rune(long)) != maxLogFieldValue {
		t.Fatalf("long field length = %d, want %d", len([]rune(fmt.Sprint(record["a_long"]))), maxLogFieldValue)
	}
	fieldCount := 0
	for key := range record {
		switch key {
		case "ts", "level", "msg":
		default:
			fieldCount++
		}
	}
	if fieldCount != maxLogFields {
		t.Fatalf("field count = %d, want %d: %#v", fieldCount, maxLogFields, record)
	}
}

func TestLoggerSerializesConcurrentLines(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = logger.Info("concurrent", map[string]any{"i": i})
		}(i)
	}
	wg.Wait()

	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if record := decodeLogLine(t, line); record["msg"] != "concurrent" {
			t.Fatalf("record = %#v", record)
		}
	}
}
