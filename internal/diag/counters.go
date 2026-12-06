package diag

import (
	"sync"
	"sync/atomic"
)

const (
	CounterTurnsStarted    = "turns_started"
	CounterTurnsDone       = "turns_done"
	CounterTurnsError      = "turns_error"
	CounterSyncBatches     = "sync_batches"
	CounterSyncMessages    = "sync_messages"
	CounterSyncErrors      = "sync_errors"
	CounterSyncClockSkew   = "sync_clock_skew_rejected"
	CounterBlobChecks      = "blob_checks"
	CounterBlobPuts        = "blob_puts"
	CounterBlobGets        = "blob_gets"
	CounterBlobPutBytes    = "blob_put_bytes"
	CounterBlobGetBytes    = "blob_get_bytes"
	CounterBlobErrors      = "blob_errors"
	CounterBotEvents       = "bot_events"
	CounterBotRuns         = "bot_runs"
	CounterBotRunErrors    = "bot_run_errors"
	CounterBotTimerSets    = "bot_timer_sets"
	CounterBotTimerCancels = "bot_timer_cancels"
)

type Registry struct {
	values sync.Map
}

func NewRegistry() *Registry {
	return &Registry{}
}

func (r *Registry) Inc(name string) {
	r.Add(name, 1)
}

func (r *Registry) Add(name string, delta int64) {
	if r == nil || name == "" || delta == 0 {
		return
	}
	value, _ := r.values.LoadOrStore(name, new(atomic.Int64))
	value.(*atomic.Int64).Add(delta)
}

func (r *Registry) Snapshot() map[string]int64 {
	out := make(map[string]int64)
	if r == nil {
		return out
	}
	r.values.Range(func(key, value any) bool {
		out[key.(string)] = value.(*atomic.Int64).Load()
		return true
	})
	return out
}
