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
	Cwd            string
	Resume         string
	Model          string
	Effort         string
	PermissionMode string
	Instructions   string
	Stderr         io.Writer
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
	// ErrSessionNotFound reports an Open that was told to resume a native
	// session the engine does not have. Retrying the same id can only fail
	// again, so the caller clears the id and starts a new session instead.
	ErrSessionNotFound = errors.New("chat engine session not found")
)

// SessionNotFound reports whether err says the resumed native session is gone.
func SessionNotFound(err error) bool {
	return errors.Is(err, ErrSessionNotFound)
}

// sessionMissingError tags a start failure whose cause is a session the engine
// no longer has, keeping the engine's own message for the person to read.
func sessionMissingError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %v", ErrSessionNotFound, err)
}

// mentionsAny reports whether text contains one of needles, case-insensitively.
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
