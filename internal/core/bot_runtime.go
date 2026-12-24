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

const (
	botRunTimeout = 10 * time.Minute

	botRunSummaryRunes = 200
)

type BotChatTurnFunc func(ctx context.Context, snap BotRunSnapshot, text string) (BotTurnResult, error)

type BotRuntimeConfig struct {
	ProjectID string

	BotID string

	Root string

	DBPath string

	Clock bot.Clock

	ProactiveLevel bot.ProactiveLevel

	MaxEventsPerRun int

	Turn BotChatTurnFunc

	Tool func(ctx context.Context, chatID, op string, args json.RawMessage) (any, error)

	OnSession func(chatID, sessionID string)
}

type BotRunSnapshot struct {
	ProjectID   string
	ProjectName string
	Bot         Bot
	PeerBots    []Bot

	BotHome      bool
	WorkProjects []Project
	BotChat      Chat

	Cwd            string
	Model          string
	Effort         string
	PermissionMode string
	Now            time.Time
	Board          ProjectBoard
	Chats          []BoardChat
	Goals          []memory.Goal
	MemoryCore     string
}

type BotTurnResult struct {
	Reply     string
	SessionID string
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

func (rt *BotRuntime) ProjectID() string { return rt.projectID }

func (rt *BotRuntime) BotID() string { return rt.botID }

func (rt *BotRuntime) Root() string { return rt.root }

func (rt *BotRuntime) Engine() *bot.Engine { return rt.engine }

func (rt *BotRuntime) Close() error {
	if rt == nil || rt.engine == nil {
		return nil
	}
	return rt.engine.Close()
}

func (rt *BotRuntime) Enqueue(event bot.Event) (bot.Event, bool, error) {
	return rt.engine.Enqueue(event)
}

func (rt *BotRuntime) Tick(ctx context.Context, snap BotRunSnapshot) (bot.TickResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return rt.engine.Tick(context.WithValue(ctx, botSnapshotContextKey{}, snap))
}

type botSnapshotContextKey struct{}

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

	reply := strings.TrimSpace(result.Reply)
	return bot.RunResult{SessionID: sessionID, Summary: BotCapRunes(firstLine(reply), botRunSummaryRunes)}, nil
}

func (rt *BotRuntime) applyProactiveLevel(b Bot) {
	level := botProactiveLevel(b)
	if level != "" {
		rt.engine.SetProactiveLevel(level)
	}
}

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

func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
