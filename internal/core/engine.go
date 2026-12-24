package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"jijm/internal/model"
)

// EngineOptions starts one chat engine turn session.
type EngineOptions struct {
	ChatID               string
	Cwd                  string
	Resume               string
	Model                string
	Effort               string
	PermissionMode       string
	SystemPrompt         string
	Handoff              string
	BotChat              bool
	BotContextProvider   func() string
	ClaudePath           string
	SSHLogsMCPConfig     string
	ForkSession          bool
	NoSessionPersistence bool
	Stderr               io.Writer
}

// Engine is one chat engine implementation.
type Engine interface {
	ID() model.EngineID
	Capabilities() model.EngineCapabilities
	Open(ctx context.Context, opts EngineOptions) (Turn, error)
}

// Turn is one open chat engine session.
type Turn interface {
	Send(ctx context.Context, text string, images ...model.Image) error
	Interrupt(ctx context.Context) error
	Decide(requestID int, allow bool) error
	Answer(requestID int, answers map[string]string) error
	Events() <-chan model.TurnEvent
	Close() error
}

// ModelRefresher refreshes an engine's model catalog on demand.
type ModelRefresher interface {
	RefreshModels()
}

// CommandRefresher refreshes an engine's command list on demand.
type CommandRefresher interface {
	RefreshCommands() error
}

// BotResponder answers a bot tool request from inside a turn.
type BotResponder interface {
	BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

// EngineEffortChoices returns the effort levels offered for model (or the
// default model when model is empty), prefixed with "" (engine default).
func EngineEffortChoices(models []model.EngineModel, modelName string) []string {
	for _, entry := range models {
		if entry.Efforts == nil {
			continue
		}
		if (modelName != "" && entry.Value == modelName) || (modelName == "" && entry.Default) {
			return append([]string{""}, entry.Efforts...)
		}
	}
	return nil
}

// SessionMissing reports whether a start error says the native session
// the chat was resuming no longer exists.
func SessionMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, model.ErrEngineSessionNotFound) {
		return true
	}
	return SessionMissingText(err.Error())
}

// SessionMissingText reports whether engine error text names a native
// session the engine could not find.
func SessionMissingText(text string) bool {
	return mentionsAny(text,
		"no conversation found",
		"conversation not found",
		"session does not exist",
		"is not a uuid",
	)
}

func mentionsAny(text string, needles ...string) bool {
	if text == "" {
		return false
	}
	lower := strings.ToLower(text)
	for _, needle := range needles {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
