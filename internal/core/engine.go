package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"jijm/internal/model"
)

type EngineOptions struct {
	ChatID               string
	BoardSocketPath      string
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

type Engine interface {
	ID() model.EngineID
	Capabilities() model.EngineCapabilities
	Open(ctx context.Context, opts EngineOptions) (Turn, error)
}

type Turn interface {
	Send(ctx context.Context, text string, images ...model.Image) error
	Interrupt(ctx context.Context) error
	Decide(requestID int, allow bool) error
	Answer(requestID int, answers map[string]string) error
	Events() <-chan model.TurnEvent
	Close() error
}

type ModelRefresher interface {
	RefreshModels()
}

type CommandRefresher interface {
	RefreshCommands() error
}

type BotResponder interface {
	BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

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

func SessionMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, model.ErrEngineSessionNotFound) {
		return true
	}
	return SessionMissingText(err.Error())
}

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
