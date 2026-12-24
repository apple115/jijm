package core

import (
	"context"
	"encoding/json"

	"jijm/internal/model"
)

// ClaudeSession is one open Claude CLI chat session: the surface the
// engine translator consumes. *claude.ClaudeModel implements it.
type ClaudeSession interface {
	Turn(ctx context.Context, text string, images ...model.ClaudeImage) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan model.ClaudeMessage
	RefreshCapabilities() error
	RespondControl(requestID string, response any) error
}

// ClaudeBotSession is one open bot-protocol session.
type ClaudeBotSession interface {
	Turn(ctx context.Context, text string, images ...model.ClaudeImage) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan model.ClaudeMessage
	BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

// ClaudeStarter starts Claude sessions. Composition roots inject the
// internal/claude implementation.
type ClaudeStarter interface {
	Start(ctx context.Context, opts ClaudeOptions) (ClaudeSession, error)
	StartBot(ctx context.Context, opts ClaudeOptions) (ClaudeBotSession, error)
	LocalModels() []model.ClaudeModelInfo
}

// NativeSession is one open native-engine (Pi/Codex/Agy) chat session in
// Claude-message shape. *chatengine.MessageSession implements it.
type NativeSession interface {
	Turn(ctx context.Context, text string, images ...model.ClaudeImage) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan model.ClaudeMessage
	DecidePermission(requestID int, allow bool) error
	AnswerQuestion(requestID int, answers map[string]string) error
	RefreshModels()
}

// NativeFactory reaches the native engines: their model catalogs and
// chat sessions. Composition roots inject the internal/chatengine
// implementation.
type NativeFactory interface {
	Models(ctx context.Context, id model.EngineID, cwd string) ([]model.ChatModel, error)
	OpenNativeSession(ctx context.Context, id model.EngineID, path string, opts ClaudeOptions, resume, handoff string) (NativeSession, error)
}
