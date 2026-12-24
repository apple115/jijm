package model

import (
	"encoding/json"
	"errors"
)

// ErrEngineUnsupported reports a chat engine operation the selected
// engine does not support.
var ErrEngineUnsupported = errors.New("chat engine does not support this operation")

// ErrEngineSessionNotFound reports an Open that was told to resume a
// native session that no longer exists.
var ErrEngineSessionNotFound = errors.New("chat engine session not found")

// TurnKind classifies one chat engine event.
type TurnKind uint8

const (
	Started TurnKind = iota + 1
	// TurnStart signals an autonomous engine turn beginning on its own
	// (e.g. a Claude Code /loop wakeup or CronCreate fire while idle).
	TurnStart
	TurnTextDelta
	TurnTextFinal
	TurnToolStart
	TurnToolEnd
	// TaskUpdate is one lifecycle change of a background task the engine
	// reports on its own: a background command, a monitor stream or a
	// background subagent (Claude Code's task-notification). ToolID carries
	// the tool call that started it, TaskID the engine's task id, Status the
	// new state, Text the engine's one-line summary.
	TaskUpdate
	TurnPermissionRequest
	TurnPermissionExpired
	Notice
	Ended
	Error
	Usage
	Models
	TurnModelCurrent
	Commands
	BotRequest
)

// Image is one attached image in a chat turn.
type Image struct {
	MediaType string
	Data      []byte
}

// EngineModel is one selectable model and its effort levels.
type EngineModel struct {
	Value         string
	DisplayName   string
	Description   string
	ResolvedModel string
	Efforts       []string
	Default       bool
}

// EngineCommand is one slash command the engine offers.
type EngineCommand struct {
	Name         string
	Description  string
	ArgumentHint string
	Aliases      []string
	Builtin      bool
}

// TurnEvent is one event from a chat engine turn.
type TurnEvent struct {
	Kind          TurnKind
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
	Status        ChatEventStatus
	IsError       bool
	Subtype       string
	Errors        []string
	Error         string
	Scope         string
	RequestID     int
	Note          string
	Models        []EngineModel
	Model         string
	Commands      []EngineCommand
	Op            string
	Args          json.RawMessage
	Usage         json.RawMessage
}

// EngineCapabilities advertises what a chat engine can do.
type EngineCapabilities struct {
	Images       bool
	ModelCatalog bool
	Permissions  bool
}
