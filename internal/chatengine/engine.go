package chatengine

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"jijm/internal/model"
)

type ID = model.EngineID

const (
	Claude = model.Claude
	Agy    = model.Agy
	Codex  = model.Codex
)

type Capabilities struct {
	Images bool
	Models bool
	Effort bool
}

type Model struct {
	ID               string
	Name             string
	Description      string
	ReasoningEfforts []string
	IsDefault        bool
}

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

type Kind uint8

const (
	SessionReady Kind = iota + 1
	TextDelta
	TextFinal
	TextFlush
	ToolStart
	ToolEnd
	TurnEnd
	ModelList
	ModelCurrent
	Failure
)

type Status uint8

const (
	Completed Status = iota + 1
	Canceled
	Failed
)

type Event struct {
	Kind       Kind
	TurnID     string
	SessionID  string
	ReplyID    string
	Text       string
	Subagent   bool
	ToolID     string
	ToolName   string
	Model      string
	Data       json.RawMessage
	Structured json.RawMessage
	Status     Status
	Error      string
	Models     []Model
}

var (
	ErrClosed = errors.New("chat engine is closed")
	ErrBusy   = errors.New("chat engine is already running a turn")
)
