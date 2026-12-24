package engine

import (
	"context"
	"fmt"
	"sync"

	"jijm/internal/core"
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

// Kind, Image, Model, Command, Event, Options, Capabilities, Engine,
// Turn and the refresher/responder interfaces are defined in
// internal/core and internal/model; aliased here for existing callers.
type Kind = model.TurnKind

const (
	Started           = model.Started
	TurnStart         = model.TurnStart
	TextDelta         = model.TurnTextDelta
	TextFinal         = model.TurnTextFinal
	ToolStart         = model.TurnToolStart
	ToolEnd           = model.TurnToolEnd
	TaskUpdate        = model.TaskUpdate
	PermissionRequest = model.TurnPermissionRequest
	PermissionExpired = model.TurnPermissionExpired
	Notice            = model.Notice
	Ended             = model.Ended
	Error             = model.Error
	Usage             = model.Usage
	Models            = model.Models
	ModelCurrent      = model.TurnModelCurrent
	Commands          = model.Commands
	BotRequest        = model.BotRequest
)

type Image = model.Image

type Model = model.EngineModel

type Command = model.EngineCommand

type Event = model.TurnEvent

type Options = core.EngineOptions

type Capabilities = model.EngineCapabilities

type Engine = core.Engine

type Turn = core.Turn

type ModelRefresher = core.ModelRefresher

type CommandRefresher = core.CommandRefresher

type BotResponder = core.BotResponder

var ErrUnsupported = model.ErrEngineUnsupported

var EffortChoices = core.EngineEffortChoices

var (
	registryMu sync.RWMutex
	registry   = map[ID]Engine{}
)

// claudeStarter and nativeFactory are the composition root's wiring
// for the concrete session engines. jijm-host sets both (its engine
// adapter init); an unwired registry answers ErrUnsupported.
var (
	claudeStarter core.ClaudeStarter
	nativeFactory core.NativeFactory
)

// SetClaudeStarter wires the Claude session starter (cmd/jijm-host).
func SetClaudeStarter(starter core.ClaudeStarter) { claudeStarter = starter }

// SetNativeFactory wires the native-engine factory (cmd/jijm-host).
func SetNativeFactory(factory core.NativeFactory) { nativeFactory = factory }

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

func NewNative(id ID, path string) Engine {
	return nativeEngine{id: id, path: path}
}

func init() {
	Register(claudeEngine{})
	Register(nativeEngine{id: Agy})
	Register(nativeEngine{id: Codex})
	Register(nativeEngine{id: Pi})
}
