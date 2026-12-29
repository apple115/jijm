package model

import (
	"encoding/json"
	"errors"
)

var ErrEngineUnsupported = errors.New("chat engine does not support this operation")

var ErrEngineSessionNotFound = errors.New("chat engine session not found")

type TurnKind uint8

const (
	Started TurnKind = iota + 1

	TurnStart
	TurnTextDelta
	TurnTextFinal
	TurnToolStart
	TurnToolEnd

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

type Image struct {
	MediaType string
	Data      []byte
}

type EngineModel struct {
	Value         string
	DisplayName   string
	Description   string
	ResolvedModel string
	Efforts       []string
	Default       bool
}

type EngineCommand struct {
	Name         string
	Description  string
	ArgumentHint string
	Aliases      []string
	Builtin      bool
}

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
	Silence       string
	HoldNote      string
}

type EngineCapabilities struct {
	Images       bool
	ModelCatalog bool
	Permissions  bool
}
