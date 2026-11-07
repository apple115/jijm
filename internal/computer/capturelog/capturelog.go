// Package capturelog writes temporary diagnostics for the computer capture
// pipeline to /tmp/jijm-capture.log. Logging is enabled by the presence of
// the sentinel file /tmp/jijm-capture-debug, checked once per capture start.
// With no sentinel every call is a single atomic load and the code does no
// work, so production capture is unchanged.
package capturelog

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// SentinelPath enables diagnostics when it exists.
	SentinelPath = "/tmp/jijm-capture-debug"
	// LogPath receives the diagnostic lines.
	LogPath = "/tmp/jijm-capture.log"
	// maxLines caps the log so a stuck capture cannot fill the disk.
	maxLines = 2000
)

var (
	enabled atomic.Bool

	mu     sync.Mutex
	file   *os.File
	opened bool
	lines  int
)

// Check re-reads the sentinel. Callers invoke it once per capture start.
// When the sentinel exists the log file is created (or truncated) on first
// use and logging is enabled; otherwise logging stays off.
func Check() {
	if _, err := os.Stat(SentinelPath); err != nil {
		enabled.Store(false)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if !opened {
		f, err := os.OpenFile(LogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			enabled.Store(false)
			return
		}
		file = f
		opened = true
	}
	enabled.Store(true)
}

// Enabled reports whether diagnostics are on for this capture.
func Enabled() bool { return enabled.Load() }

// Sampled is the shared sampling cadence: the first 400 events, then every
// 100th.
func Sampled(n uint64) bool { return n <= 400 || n%100 == 0 }

// Logf appends one timestamped line. I/O errors are ignored so diagnostics
// can never fail a capture.
func Logf(format string, args ...any) {
	if !enabled.Load() {
		return
	}
	line := time.Now().UTC().Format("2006-01-02T15:04:05.000000Z") + " " + fmt.Sprintf(format, args...)
	mu.Lock()
	defer mu.Unlock()
	if file == nil || lines >= maxLines {
		return
	}
	if _, err := file.WriteString(line + "\n"); err != nil {
		return
	}
	lines++
}
