package chatengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"jijm/internal/model"
)

type ID = model.EngineID

const (
	Claude = model.Claude
	Agy    = model.Agy
	Codex  = model.Codex
	Pi     = model.Pi
)

type Capabilities struct {
	Images bool
	Models bool
	Effort bool
}

type Model = model.ChatModel

type OpenOptions struct {
	Cwd             string
	Resume          string
	Model           string
	Effort          string
	PermissionMode  string
	Instructions    string
	ChatID          string
	BoardSocketPath string
	Stderr          io.Writer
}

type Image struct {
	MediaType string
	Data      []byte
}

type TurnInput struct {
	ID      string
	Text    string
	Handoff string
	Images  []Image
}

func (t TurnInput) Prompt() string {
	if t.Handoff == "" {
		return t.Text
	}
	return "Recent conversation for reference:\n\n" + t.Handoff + "\n\nCurrent user message:\n\n" + t.Text
}

type Engine interface {
	Open(ctx context.Context, opts OpenOptions) (Session, error)
}

type Session interface {
	Send(ctx context.Context, input TurnInput) error
	Stop(ctx context.Context, turnID string) error
	Events() <-chan Event
	Close() error
}

type Kind = model.ChatEventKind

const (
	SessionReady      = model.SessionReady
	TextDelta         = model.TextDelta
	TextFinal         = model.TextFinal
	TextFlush         = model.TextFlush
	ToolStart         = model.ToolStart
	ToolEnd           = model.ToolEnd
	TurnEnd           = model.TurnEnd
	ModelList         = model.ModelList
	ModelCurrent      = model.ModelCurrent
	CommandList       = model.CommandList
	Failure           = model.Failure
	PermissionRequest = model.PermissionRequest
	PermissionExpired = model.PermissionExpired
)

type Status = model.ChatEventStatus

const (
	Completed = model.Completed
	Canceled  = model.Canceled
	Failed    = model.Failed
)

type Event = model.ChatEvent

var (
	ErrClosed      = errors.New("chat engine is closed")
	ErrBusy        = errors.New("chat engine is already running a turn")
	ErrUnsupported = errors.New("chat engine does not support this operation")

	ErrSessionNotFound = model.ErrEngineSessionNotFound
)

func SessionNotFound(err error) bool {
	return errors.Is(err, ErrSessionNotFound)
}

func sessionMissingError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %v", ErrSessionNotFound, err)
}

func mentionsAny(text string, needles ...string) bool {
	text = strings.ToLower(text)
	for _, needle := range needles {
		if strings.Contains(text, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

type PermissionSession interface {
	DecidePermission(requestID int, allow bool) error
}

type QuestionSession interface {
	AnswerQuestion(requestID int, answers map[string]string) error
}
