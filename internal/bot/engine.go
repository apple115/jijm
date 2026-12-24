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
	ErrRunInProgress = errors.New("bot: a run is already in progress")

	ErrNoRunner = errors.New("bot: no runner configured")
)

type Runner interface {
	Run(ctx context.Context, req RunRequest) (RunResult, error)
}

type RunnerFunc func(ctx context.Context, req RunRequest) (RunResult, error)

func (f RunnerFunc) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	if f == nil {
		return RunResult{}, nil
	}
	return f(ctx, req)
}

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

type Option func(*engineConfig)

func WithClock(c Clock) Option { return func(cfg *engineConfig) { cfg.clock = c } }

func WithRunner(r Runner) Option { return func(cfg *engineConfig) { cfg.runner = r } }

func WithMaxEventsPerRun(n int) Option {
	return func(cfg *engineConfig) { cfg.maxEvents = n }
}

func WithMaxAttempts(n int) Option { return func(cfg *engineConfig) { cfg.maxAttempts = n } }

func WithSender(s Sender) Option { return func(cfg *engineConfig) { cfg.sender = s } }

func WithBoardSink(b BoardSink) Option { return func(cfg *engineConfig) { cfg.board = b } }

func WithProactiveLevel(level ProactiveLevel) Option {
	return func(cfg *engineConfig) { cfg.level = level }
}

func WithRatePolicy(p RatePolicy) Option { return func(cfg *engineConfig) { cfg.ratePolicy = p } }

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

func Open(root string, runner Runner, opts ...Option) (*Engine, error) {
	cfg := newEngineConfig(runner, opts)
	if err := ensureRoot(root); err != nil {
		return nil, err
	}
	return openEngine(root, &fileStore{root: root}, cfg)
}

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

func (e *Engine) Root() string { return e.root }

func (e *Engine) Close() error {
	if e == nil || e.store == nil {
		return nil
	}
	return e.store.close()
}

func (e *Engine) Inbox() *Inbox { return e.inbox }

func (e *Engine) Timers() *Timers { return e.timers }

func (e *Engine) Outbox() *Outbox { return e.outbox }

func (e *Engine) Runs() *Runs { return e.runs }

func (e *Engine) Clock() Clock { return e.clock }

func (e *Engine) SetProactiveLevel(level ProactiveLevel) {
	if level.valid() {
		e.level = level
	}
}

func (e *Engine) SetSender(sender Sender) { e.sender = sender }

func (e *Engine) SetBoardSink(board BoardSink) { e.board = board }

func (e *Engine) Enqueue(event Event) (Event, bool, error) {
	return e.inbox.Append(event)
}

func (e *Engine) ScheduleFollowUp(chatID string, at time.Time, payload []byte) (Timer, error) {
	return e.timers.AddFollowUp(chatID, at, payload)
}

func (e *Engine) Due(now time.Time) []Timer { return e.timers.Due(now) }

func (e *Engine) DispatchOutbox(ctx context.Context) (DispatchResult, error) {
	return e.outbox.Dispatch(ctx, e.sender, e.board, e.level)
}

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
