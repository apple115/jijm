package bot

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

var (
	// ErrRunInProgress means Tick was called while another run was active.
	ErrRunInProgress = errors.New("bot: a run is already in progress")
	// ErrNoRunner means events are pending but the caller supplied no Runner.
	ErrNoRunner = errors.New("bot: no runner configured")
)

// Runner executes one batch. The application supplies the implementation; the
// package only schedules it and records before/after state.
type Runner interface {
	Run(ctx context.Context, req RunRequest) (RunResult, error)
}

// RunnerFunc adapts a function to Runner.
type RunnerFunc func(ctx context.Context, req RunRequest) (RunResult, error)

// Run calls f.
func (f RunnerFunc) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	if f == nil {
		return RunResult{}, nil
	}
	return f(ctx, req)
}

// TickResult reports what one Tick did.
type TickResult struct {
	Ran         bool           `json:"ran"`
	RunID       string         `json:"run_id,omitempty"`
	Events      int            `json:"events,omitempty"`
	Groups      int            `json:"groups,omitempty"`
	TimersFired int            `json:"timers_fired,omitempty"`
	RunError    string         `json:"run_error,omitempty"`
	Dispatch    DispatchResult `json:"dispatch"`
}

type engineConfig struct {
	clock       Clock
	runner      Runner
	maxEvents   int
	maxAttempts int
	sender      Sender
	board       BoardSink
	level       ProactiveLevel
	ratePolicy  RatePolicy
}

// Option configures an Engine.
type Option func(*engineConfig)

// WithClock replaces the time source (tests use a fake clock).
func WithClock(c Clock) Option { return func(cfg *engineConfig) { cfg.clock = c } }

// WithRunner replaces the Runner supplied to Open.
func WithRunner(r Runner) Option { return func(cfg *engineConfig) { cfg.runner = r } }

// WithMaxEventsPerRun bounds how many raw events one run may consume.
func WithMaxEventsPerRun(n int) Option {
	return func(cfg *engineConfig) { cfg.maxEvents = n }
}

// WithMaxAttempts bounds retries for one event before escalation.
func WithMaxAttempts(n int) Option { return func(cfg *engineConfig) { cfg.maxAttempts = n } }

// WithSender enables notification delivery from Tick.
func WithSender(s Sender) Option { return func(cfg *engineConfig) { cfg.sender = s } }

// WithBoardSink receives quiet, board-only updates from Tick.
func WithBoardSink(b BoardSink) Option { return func(cfg *engineConfig) { cfg.board = b } }

// WithProactiveLevel selects the notification policy (quiet by default).
func WithProactiveLevel(level ProactiveLevel) Option {
	return func(cfg *engineConfig) { cfg.level = level }
}

// WithRatePolicy configures outbox rate limiting.
func WithRatePolicy(p RatePolicy) Option { return func(cfg *engineConfig) { cfg.ratePolicy = p } }

// Engine owns the runtime primitives for one bot. It starts no goroutines and
// its Run is synchronous: callers drive it with Enqueue, ScheduleFollowUp,
// Tick and DispatchOutbox.
type Engine struct {
	root   string
	clock  Clock
	runner Runner
	store  store
	inbox  *Inbox
	timers *Timers
	outbox *Outbox
	runs   *Runs

	maxEvents int
	sender    Sender
	board     BoardSink
	level     ProactiveLevel
	busy      atomic.Bool
}

// Open loads or creates all file-backed bot state under root. If a previous
// process stopped in the middle of a run, that run is marked interrupted; its
// events remain pending because the inbox cursor never advanced.
func Open(root string, runner Runner, opts ...Option) (*Engine, error) {
	cfg := newEngineConfig(runner, opts)
	if err := ensureRoot(root); err != nil {
		return nil, err
	}
	return openEngine(root, &fileStore{root: root}, cfg)
}

// OpenSQLite loads or creates all bot state in the SQLite database at dbPath.
// It is the production backend: WAL, transactions and the same engine
// semantics as Open. Engine.Root reports the database's directory.
func OpenSQLite(dbPath string, runner Runner, opts ...Option) (*Engine, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("bot: empty SQLite path")
	}
	cfg := newEngineConfig(runner, opts)
	st, err := openSQLiteStore(dbPath)
	if err != nil {
		return nil, err
	}
	engine, err := openEngine(filepath.Dir(dbPath), st, cfg)
	if err != nil {
		_ = st.close()
		return nil, err
	}
	return engine, nil
}

func newEngineConfig(runner Runner, opts []Option) engineConfig {
	cfg := engineConfig{
		clock:       SystemClock(),
		runner:      runner,
		maxEvents:   20,
		maxAttempts: 3,
		level:       ProactiveQuiet,
		ratePolicy:  DefaultRatePolicy(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.clock == nil {
		cfg.clock = SystemClock()
	}
	if cfg.maxEvents <= 0 {
		cfg.maxEvents = 20
	}
	if cfg.maxAttempts <= 0 {
		cfg.maxAttempts = 3
	}
	if !cfg.level.valid() {
		cfg.level = ProactiveQuiet
	}
	return cfg
}

func openEngine(root string, st store, cfg engineConfig) (*Engine, error) {
	inbox, err := openInbox(st, cfg.clock, cfg.maxAttempts)
	if err != nil {
		return nil, err
	}
	timers, err := openTimers(st, cfg.clock)
	if err != nil {
		return nil, err
	}
	outbox, err := openOutbox(st, cfg.clock, cfg.ratePolicy)
	if err != nil {
		return nil, err
	}
	runs, err := openRuns(st)
	if err != nil {
		return nil, err
	}
	if _, err := runs.MarkRunningInterrupted(cfg.clock.Now()); err != nil {
		return nil, err
	}
	return &Engine{
		root:      root,
		clock:     cfg.clock,
		runner:    cfg.runner,
		store:     st,
		inbox:     inbox,
		timers:    timers,
		outbox:    outbox,
		runs:      runs,
		maxEvents: cfg.maxEvents,
		sender:    cfg.sender,
		board:     cfg.board,
		level:     cfg.level,
	}, nil
}

// Root returns the state directory.
func (e *Engine) Root() string { return e.root }

// Close releases the durable store. It does not flush anything for the file
// backend, which writes every change synchronously; a SQLite engine closes
// its database handle.
func (e *Engine) Close() error {
	if e == nil || e.store == nil {
		return nil
	}
	return e.store.close()
}

// Inbox exposes the durable event log.
func (e *Engine) Inbox() *Inbox { return e.inbox }

// Timers exposes the follow-up timer set.
func (e *Engine) Timers() *Timers { return e.timers }

// Outbox exposes the queued outbound messages.
func (e *Engine) Outbox() *Outbox { return e.outbox }

// Runs exposes the run journal.
func (e *Engine) Runs() *Runs { return e.runs }

// Clock returns the engine's clock.
func (e *Engine) Clock() Clock { return e.clock }

// SetProactiveLevel changes the notification policy.
func (e *Engine) SetProactiveLevel(level ProactiveLevel) {
	if level.valid() {
		e.level = level
	}
}

// SetSender changes the notification delivery mechanism.
func (e *Engine) SetSender(sender Sender) { e.sender = sender }

// SetBoardSink changes the board-only update sink.
func (e *Engine) SetBoardSink(board BoardSink) { e.board = board }

// Enqueue durably appends one event before it can be consumed.
func (e *Engine) Enqueue(event Event) (Event, bool, error) {
	return e.inbox.Append(event)
}

// ScheduleFollowUp persists a one-shot follow-up timer.
func (e *Engine) ScheduleFollowUp(chatID string, at time.Time, payload []byte) (Timer, error) {
	return e.timers.AddFollowUp(chatID, at, payload)
}

// Due returns follow-up timers due at or before now without firing them.
func (e *Engine) Due(now time.Time) []Timer { return e.timers.Due(now) }

// DispatchOutbox drains board-only decisions and rate-limited notifications
// using the engine's sender and sink.
func (e *Engine) DispatchOutbox(ctx context.Context) (DispatchResult, error) {
	return e.outbox.Dispatch(ctx, e.sender, e.board, e.level)
}

// Tick runs at most one batch. It first turns due timers into events, then
// claims a batch, runs it, writes the after-run record, advances the inbox
// cursor on success (or records a retry on failure), and finally dispatches
// the outbox. A concurrent Tick returns ErrRunInProgress immediately.
func (e *Engine) Tick(ctx context.Context) (TickResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !e.busy.CompareAndSwap(false, true) {
		return TickResult{}, ErrRunInProgress
	}
	defer e.busy.Store(false)

	var result TickResult
	now := e.clock.Now()
	fired, err := e.timers.FireDue(now, e.inbox)
	if err != nil {
		return result, err
	}
	result.TimersFired = len(fired)

	batch, err := e.inbox.Claim(e.maxEvents)
	if err != nil {
		return result, err
	}
	if batch.Len() > 0 {
		if e.runner == nil {
			return result, ErrNoRunner
		}
		req := RunRequest{
			ID:        eventID("run", now, runtimeSeq.Add(1)),
			Groups:    batch.Groups,
			StartedAt: now,
		}
		rec := RunRecord{
			ID:        req.ID,
			Status:    RunStatusRunning,
			EventIDs:  req.EventIDs(),
			ChatIDs:   batchChatIDs(batch),
			StartedAt: now,
		}
		if err := e.runs.Append(rec); err != nil {
			return result, err
		}
		result.Ran = true
		result.RunID = req.ID
		result.Events = batch.Len()
		result.Groups = len(batch.Groups)

		runResult, runErr := e.runner.Run(ctx, req)
		finished := e.clock.Now()
		rec.FinishedAt = &finished
		rec.SessionID = runResult.SessionID
		rec.Summary = runResult.Summary
		if runErr != nil {
			rec.Status = RunStatusFailed
			rec.Error = runErr.Error()
			result.RunError = runErr.Error()
		} else {
			rec.Status = RunStatusCompleted
		}
		if err := e.runs.Append(rec); err != nil {
			return result, err
		}
		if runErr != nil {
			if _, err := e.inbox.Fail(batch, runErr.Error()); err != nil {
				return result, err
			}
		} else if err := e.inbox.Complete(batch); err != nil {
			return result, err
		}
	}

	result.Dispatch, err = e.outbox.Dispatch(ctx, e.sender, e.board, e.level)
	if err != nil {
		return result, err
	}
	return result, nil
}

func batchChatIDs(b *Batch) []string {
	var out []string
	seen := make(map[string]bool)
	for _, group := range b.Groups {
		if group.ChatID == "" || seen[group.ChatID] {
			continue
		}
		seen[group.ChatID] = true
		out = append(out, group.ChatID)
	}
	return out
}
