package core

import (
	"context"
	"encoding/json"

	"jijm/internal/model"
)

type ClaudeSession interface {
	Turn(ctx context.Context, text string, images ...model.ClaudeImage) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan model.ClaudeMessage
	RefreshCapabilities() error
	RespondControl(requestID string, response any) error
}

type ClaudeBotSession interface {
	Turn(ctx context.Context, text string, images ...model.ClaudeImage) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan model.ClaudeMessage
	BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

type ClaudeStarter interface {
	Start(ctx context.Context, opts ClaudeOptions) (ClaudeSession, error)
	StartBot(ctx context.Context, opts ClaudeOptions) (ClaudeBotSession, error)
	LocalModels() []model.ClaudeModelInfo
}

type NativeSession interface {
	Turn(ctx context.Context, text string, images ...model.ClaudeImage) error
	Interrupt(ctx context.Context) error
	Close() error
	Events() <-chan model.ClaudeMessage
	DecidePermission(requestID int, allow bool) error
	AnswerQuestion(requestID int, answers map[string]string) error
	RefreshModels()
}

type NativeFactory interface {
	Models(ctx context.Context, id model.EngineID, cwd string) ([]model.ChatModel, error)
	OpenNativeSession(ctx context.Context, id model.EngineID, path string, opts ClaudeOptions, resume, handoff string) (NativeSession, error)
}
