package diag

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

type Level string

const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

const (
	maxLogFields     = 16
	maxLogFieldKey   = 64
	maxLogFieldValue = 1024
)

type Logger struct {
	mu sync.Mutex
	w  io.Writer
}

func NewLogger(w io.Writer) *Logger {
	if w == nil {
		w = io.Discard
	}
	return &Logger{w: w}
}

func (l *Logger) Debug(msg string, fields map[string]any) error {
	return l.Log(LevelDebug, msg, fields)
}

func (l *Logger) Info(msg string, fields map[string]any) error {
	return l.Log(LevelInfo, msg, fields)
}

func (l *Logger) Warn(msg string, fields map[string]any) error {
	return l.Log(LevelWarn, msg, fields)
}

func (l *Logger) Error(msg string, fields map[string]any) error {
	return l.Log(LevelError, msg, fields)
}

func (l *Logger) Log(level Level, msg string, fields map[string]any) error {
	if l == nil {
		return nil
	}
	record := make(map[string]any, maxLogFields+3)
	record["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	record["level"] = string(level)
	record["msg"] = msg
	keys := make([]string, 0, len(fields))
	for key := range fields {
		switch key {
		case "ts", "level", "msg":
			continue
		}
		if key == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > maxLogFields {
		keys = keys[:maxLogFields]
	}
	for _, key := range keys {
		record[truncateRunes(key, maxLogFieldKey)] = boundValue(fields[key])
	}
	data, err := json.Marshal(record)
	if err != nil {
		data, _ = json.Marshal(map[string]any{
			"ts": record["ts"], "level": string(level), "msg": msg, "error": err.Error(),
		})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.w.Write(append(data, '\n'))
	return err
}

func boundValue(value any) any {
	switch typed := value.(type) {
	case nil:
		return nil
	case string:
		return truncateRunes(typed, maxLogFieldValue)
	case bool, int, int64, float64, json.Number:
		return typed
	case error:
		return truncateRunes(typed.Error(), maxLogFieldValue)
	case fmt.Stringer:
		return truncateRunes(typed.String(), maxLogFieldValue)
	case time.Time:
		return typed.UTC().Format(time.RFC3339Nano)
	default:
		return truncateRunes(fmt.Sprintf("%v", typed), maxLogFieldValue)
	}
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
