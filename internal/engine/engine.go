package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"jijm/internal/model"
)

type ID = model.EngineID

const (
	Claude = model.Claude
	Agy    = model.Agy
	Codex  = model.Codex
	Pi     = model.Pi
)

type Status = model.ChatEventStatus

const (
	Completed = model.Completed
	Canceled  = model.Canceled
	Failed    = model.Failed
)

type Kind uint8

const (
	Started Kind = iota + 1
	// TurnStart signals an autonomous engine turn beginning on its own
	// (e.g. a Claude Code /loop wakeup or CronCreate fire while idle).
	TurnStart
	TextDelta
	TextFinal
	ToolStart
	ToolEnd
	// TaskUpdate is one lifecycle change of a background task the engine
	// reports on its own: a background command, a monitor stream or a
	// background subagent (Claude Code's task-notification). ToolID carries
	// the tool call that started it, TaskID the engine's task id, Status the
	// new state, Text the engine's one-line summary.
	TaskUpdate
	PermissionRequest
	PermissionExpired
	Notice
	Ended
	Error
	Usage
	Models
	ModelCurrent
	Commands
	BotRequest
)

type Image struct {
	MediaType string
	Data      []byte
}

type Model struct {
	Value         string
	DisplayName   string
	Description   string
	ResolvedModel string
	Efforts       []string
	Default       bool
}

type Command struct {
	Name         string
	Description  string
	ArgumentHint string
	Aliases      []string
	Builtin      bool
}

type Event struct {
	Kind          Kind
	SessionID     string
	EngineSession bool
	TurnID        string
	ReplyID       string
	Text          string
	Subagent      bool
	ToolID        string
	TaskID        string
	ToolName      string
	Data          json.RawMessage
	Structured    json.RawMessage
	Status        Status
	IsError       bool
	Subtype       string
	Errors        []string
	Error         string
	Scope         string
	RequestID     int
	Note          string
	Models        []Model
	Model         string
	Commands      []Command
	Op            string
	Args          json.RawMessage
	Usage         json.RawMessage
}

type Options struct {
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

type Capabilities struct {
	Images       bool
	ModelCatalog bool
	Permissions  bool
}

type Engine interface {
	ID() ID
	Capabilities() Capabilities
	Open(ctx context.Context, opts Options) (Turn, error)
}

type Turn interface {
	Send(ctx context.Context, text string, images ...Image) error
	Interrupt(ctx context.Context) error
	Decide(requestID int, allow bool) error
	Answer(requestID int, answers map[string]string) error
	Events() <-chan Event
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

var ErrUnsupported = errors.New("chat engine does not support this operation")

var (
	registryMu sync.RWMutex
	registry   = map[ID]Engine{}
)

func Register(e Engine) {
	if e == nil {
		return
	}
	registryMu.Lock()
	registry[e.ID()] = e
	registryMu.Unlock()
}

func Open(ctx context.Context, id ID, opts Options) (Turn, error) {
	registryMu.RLock()
	adapter := registry[id]
	registryMu.RUnlock()
	if adapter == nil {
		return nil, fmt.Errorf("unsupported chat engine %q", string(id))
	}
	return adapter.Open(ctx, opts)
}

func CapabilitiesFor(id ID) Capabilities {
	registryMu.RLock()
	adapter := registry[id]
	registryMu.RUnlock()
	if adapter == nil {
		return Capabilities{}
	}
	return adapter.Capabilities()
}

func EffortChoices(models []Model, model string) []string {
	for _, entry := range models {
		if entry.Efforts == nil {
			continue
		}
		if (model != "" && entry.Value == model) || (model == "" && entry.Default) {
			return append([]string{""}, entry.Efforts...)
		}
	}
	return nil
}

func NewNative(id ID, path string) Engine {
	return nativeEngine{id: id, path: path}
}

func init() {
	Register(claudeEngine{})
	Register(nativeEngine{id: Agy})
	Register(nativeEngine{id: Codex})
	Register(nativeEngine{id: Pi})
}
