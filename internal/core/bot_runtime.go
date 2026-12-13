package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/bot"
	"jijm/internal/memory"
)

// The bot runtime is the lifecycle layer between one project's Bot record and
// the internal/bot primitives: it opens the durable engine, supplies the
// Runner that executes one run as a turn on the bot chat's own sidecar, and
// exposes the one entry point the rest of the app drives
// (docs/project-bot.md 3, 7).
//
// A run is short-lived and serial. Every run does the same five things:
//
//  1. the engine claims a batch of deduped events from the inbox;
//  2. the batch is rendered as the run's turn text;
//  3. the bot chat's executor queues that turn on its one sidecar, which the
//     chat started under the bot prompt;
//  4. the turn runs there, answering bot tool calls through handleBotTool and
//     writing its rows to the chat document as it goes;
//  5. the inbox cursor advances only when the run reported success, and the
//     reply is left on the chat, where the turn already showed it.
//
// The runtime owns no goroutine and no ticker. The caller drives it with
// Enqueue and Tick, so the v1 boundary stays explicit: events survive a
// restart, but nothing runs while the app is closed.

const (
	// botRunTimeout bounds one run. A turn that never ends must not wedge the
	// serial worker forever; the failure leaves the batch retryable.
	botRunTimeout = 10 * time.Minute
	// botRunSummaryRunes bounds the summary stored in the run record.
	botRunSummaryRunes = 200
)

// BotChatTurnFunc runs one turn on the bot chat's own sidecar. The app
// supplies it from the chat executor path; the runtime never starts a sidecar
// of its own, so a bot chat has one owner and one session (bot_chat.go).
type BotChatTurnFunc func(ctx context.Context, snap BotRunSnapshot, text string) (BotTurnResult, error)

// BotRuntimeConfig is the app's side of one bot's runtime. Every hook is
// optional; OpenBotRuntime fills in the production default so a test can
// replace only the part it exercises.
type BotRuntimeConfig struct {
	// ProjectID is the project the bot belongs to and the boundary every
	// event, tool and chat is scoped to.
	ProjectID string
	// BotID is the bot's own identity, the value its chats carry in
	// Chat.BotID. Defaults to ProjectID, which is the primary bot's id.
	BotID string
	// Root is the bot's runtime directory; the SQLite database lives here
	// unless DBPath overrides it.
	Root string
	// DBPath is the SQLite database that backs the runtime. Empty means
	// <Root>/bot.db.
	DBPath string
	// Clock replaces the engine's time source in tests.
	Clock bot.Clock
	// ProactiveLevel selects the engine's notification policy.
	ProactiveLevel bot.ProactiveLevel
	// MaxEventsPerRun bounds how many inbox events one run may consume.
	MaxEventsPerRun int
	// Turn runs one turn on the bot chat's own sidecar. It is the only way a
	// run reaches a model: the app passes botChatEventTurn so the event batch
	// serializes with typed turns on the same session. A runtime without it
	// cannot run.
	Turn BotChatTurnFunc
	// Tool runs one bot tool call. Defaults to a no-tool runtime, which
	// answers every request with an error instead of hanging the sidecar.
	Tool func(ctx context.Context, chatID, op string, args json.RawMessage) (any, error)
	// OnSession records a new session id on the bot chat. It runs after the
	// turn, before ingest, so a failed ingest still leaves a resumable run.
	OnSession func(chatID, sessionID string)
}

// BotRunSnapshot is the UI-thread capture of everything one run may read. It
// is plain data so the run itself never touches App state: the app captures
// the bot chat, the project, the board, the active chats, the goals and the
// memory core before a run starts.
type BotRunSnapshot struct {
	ProjectID   string
	ProjectName string
	Bot         Bot
	PeerBots    []Bot
	// BotHome marks a home that is storage only; WorkProjects are the
	// directories the bot works in, whatever the home is.
	BotHome      bool
	WorkProjects []Project
	BotChat      Chat
	// Cwd is the local working directory the sidecar runs in and the
	// directory Claude Code names its transcript project after.
	Cwd            string
	Model          string
	Effort         string
	PermissionMode string
	Now            time.Time
	Board          ProjectBoard
	Chats          []BoardChat
	Terminals      []BotBoardTerminal
	Goals          []memory.Goal
	MemoryCore     string
}

// BotRuntime binds one project's bot to an internal/bot engine.
// BotTurnResult is one turn on the bot chat's sidecar: the assistant text the
// run reports and the session id the turn ran on.
type BotTurnResult struct {
	Reply     string
	SessionID string
}

// BotBoardTerminal is one project-scoped terminal projected onto project_board
// and the bot's scene snapshot.
type BotBoardTerminal struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Preset  string `json:"preset,omitempty"`
	Status  string `json:"status"`
	Host    string `json:"host,omitempty"`
}

type BotRuntime struct {
	projectID string
	botID     string
	root      string

	turn      BotChatTurnFunc
	tool      func(ctx context.Context, chatID, op string, args json.RawMessage) (any, error)
	onSession func(chatID, sessionID string)

	engine *bot.Engine
}

// OpenBotRuntime opens (or creates) the runtime state in the SQLite database
// at cfg.DBPath, or <cfg.Root>/bot.db when that is empty. Opening performs the
// engine's crash recovery: a run that the previous process left running is
// marked interrupted, and its events stay pending because the inbox cursor
// never advanced.
func OpenBotRuntime(cfg BotRuntimeConfig) (*BotRuntime, error) {
	projectID := strings.TrimSpace(cfg.ProjectID)
	if err := ValidateBotProjectID(projectID); err != nil {
		return nil, err
	}
	root := strings.TrimSpace(cfg.Root)
	if root == "" {
		return nil, errors.New("app: bot runtime root is empty")
	}
	botID := strings.TrimSpace(cfg.BotID)
	if botID == "" {
		botID = projectID
	}
	rt := &BotRuntime{
		projectID: projectID,
		botID:     botID,
		root:      root,
		turn:      cfg.Turn,
		tool:      cfg.Tool,
		onSession: cfg.OnSession,
	}
	opts := make([]bot.Option, 0, 4)
	if cfg.Clock != nil {
		opts = append(opts, bot.WithClock(cfg.Clock))
	}
	if cfg.ProactiveLevel != "" {
		opts = append(opts, bot.WithProactiveLevel(cfg.ProactiveLevel))
	}
	if cfg.MaxEventsPerRun > 0 {
		opts = append(opts, bot.WithMaxEventsPerRun(cfg.MaxEventsPerRun))
	}
	dbPath := strings.TrimSpace(cfg.DBPath)
	if dbPath == "" {
		dbPath = filepath.Join(root, BotRuntimeDBFileName)
	}
	engine, err := bot.OpenSQLite(dbPath, bot.RunnerFunc(rt.run), opts...)
	if err != nil {
		return nil, err
	}
	rt.engine = engine
	return rt, nil
}

// ProjectID is the project this runtime serves.
func (rt *BotRuntime) ProjectID() string { return rt.projectID }

// BotID is the bot identity work chats carry.
func (rt *BotRuntime) BotID() string { return rt.botID }

// Root is the runtime's state directory.
func (rt *BotRuntime) Root() string { return rt.root }

// Engine exposes the durable primitives for callers that enqueue events,
// schedule follow-ups or inspect the run journal.
func (rt *BotRuntime) Engine() *bot.Engine { return rt.engine }

// Close releases the runtime's SQLite store.
func (rt *BotRuntime) Close() error {
	if rt == nil || rt.engine == nil {
		return nil
	}
	return rt.engine.Close()
}

// Enqueue appends one event before any run may consume it.
func (rt *BotRuntime) Enqueue(event bot.Event) (bot.Event, bool, error) {
	return rt.engine.Enqueue(event)
}

// Tick runs at most one batch using snap as the run's scene. The snapshot is
// carried in the context, so two concurrent calls cannot hand each other's
// snapshot to a run; the engine's own single-flight guard rejects the second.
func (rt *BotRuntime) Tick(ctx context.Context, snap BotRunSnapshot) (bot.TickResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return rt.engine.Tick(context.WithValue(ctx, botSnapshotContextKey{}, snap))
}

type botSnapshotContextKey struct{}

// run is the engine's Runner: one batch, one turn on the bot chat's own
// session, one result. It never starts a sidecar: Turn is the chat executor
// path, so a typed turn and an event run share one owner and serialize.
func (rt *BotRuntime) run(ctx context.Context, req bot.RunRequest) (bot.RunResult, error) {
	snap, ok := ctx.Value(botSnapshotContextKey{}).(BotRunSnapshot)
	if !ok {
		return bot.RunResult{}, errors.New("app: bot run has no snapshot")
	}
	if strings.TrimSpace(snap.BotChat.ID) == "" {
		return bot.RunResult{}, errors.New("app: bot run has no bot chat")
	}
	if rt.turn == nil {
		return bot.RunResult{}, errors.New("app: bot runtime has no bot chat turn driver")
	}
	if snap.ProjectID == "" {
		snap.ProjectID = rt.projectID
	}
	if timeout := botRunTimeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	rt.applyProactiveLevel(snap.Bot)

	// The batch travels as the turn text, never in the system prompt: the
	// sidecar was started under the bot prompt and a resumed session must not
	// carry an older batch (BotEventsTurn).
	turnText := BotEventsTurn(BotEventsText(snap, req))
	result, turnErr := rt.turn(ctx, snap, turnText)
	sessionID := strings.TrimSpace(result.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(snap.BotChat.SessionID)
	}
	if sessionID != "" && rt.onSession != nil {
		rt.onSession(snap.BotChat.ID, sessionID)
	}
	if turnErr != nil {
		return bot.RunResult{SessionID: sessionID}, turnErr
	}
	// The reply already reached the bot chat as this turn's assistant text,
	// so enqueueing it in the outbox would show it twice (docs/project-bot.md
	// 7: the chat is the delivery surface for a run's answer).
	reply := strings.TrimSpace(result.Reply)
	return bot.RunResult{SessionID: sessionID, Summary: BotCapRunes(firstLine(reply), botRunSummaryRunes)}, nil
}

// applyProactiveLevel carries the Bot record's policy into the engine. The
// engine reads it when it dispatches the outbox after the run.
func (rt *BotRuntime) applyProactiveLevel(b Bot) {
	level := botProactiveLevel(b)
	if level != "" {
		rt.engine.SetProactiveLevel(level)
	}
}

// botProactiveLevel maps the app's Bot record value onto the engine's policy.
func botProactiveLevel(b Bot) bot.ProactiveLevel {
	switch strings.ToLower(strings.TrimSpace(b.ProactiveLevel)) {
	case BotProactiveNormal:
		return bot.ProactiveNormal
	case BotProactiveActive:
		return bot.ProactiveActive
	case BotProactiveQuiet:
		return bot.ProactiveQuiet
	}
	return bot.ProactiveQuiet
}

// firstLine is the first non-empty line of text, for a run summary.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// --- app wiring ------------------------------------------------------------
