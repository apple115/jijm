package model

import "encoding/json"

// SlashCommand describes one command or skill advertised by Claude CLI init.
type ClaudeSlashCommand struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ArgumentHint string   `json:"argument_hint"`
	Aliases      []string `json:"aliases,omitempty"`
	Builtin      bool     `json:"builtin,omitempty"`
}

// ModelInfo describes one model choice available to the chat composer.
type ClaudeModelInfo struct {
	Value         string                `json:"value"`
	DisplayName   string                `json:"display_name"`
	Description   string                `json:"description"`
	ResolvedModel string                `json:"resolved_model,omitempty"`
	Reasoning     *ClaudeModelReasoning `json:"reasoning,omitempty"`
}

// ClaudeMessage is one frame emitted by ClaudeModel to package app.
type ClaudeMessage struct {
	Type        string               `json:"type"` // ready / commands / models / model / bot_request / event / engine_event / turn_end / error / closed
	PID         int                  `json:"pid,omitempty"`
	SessionID   string               `json:"session_id,omitempty"`
	Event       json.RawMessage      `json:"event,omitempty"`
	EngineEvent *ChatEvent           `json:"engine_event,omitempty"`
	Subtype     string               `json:"subtype,omitempty"`
	Errors      []string             `json:"errors,omitempty"`
	IsError     bool                 `json:"is_error,omitempty"`
	Error       string               `json:"error,omitempty"`
	Queued      *int                 `json:"count,omitempty"`
	Commands    []ClaudeSlashCommand `json:"commands,omitempty"`
	Models      []ClaudeModelInfo    `json:"models,omitempty"`
	Model       string               `json:"model,omitempty"`
	Scope       string               `json:"scope,omitempty"`
	RequestID   int                  `json:"request_id,omitempty"`
	Selected    *string              `json:"selected,omitempty"`
	Known       bool                 `json:"known,omitempty"`
	Effective   *string              `json:"effective,omitempty"`
	Mode        string               `json:"mode,omitempty"`
	Op          string               `json:"op,omitempty"`
	Args        json.RawMessage      `json:"args,omitempty"`
	Payload     json.RawMessage      `json:"payload,omitempty"`
	OK          bool                 `json:"ok,omitempty"`
}

// ClaudeImage is one image attached to a user turn.
type ClaudeImage struct {
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

type ClaudeModelReasoning struct {
	Efforts   []string `json:"efforts"`
	IsDefault bool     `json:"is_default,omitempty"`
}

type StreamKind uint8

const (
	StreamSessionReady StreamKind = iota + 1
	StreamCommands
	StreamModels
	StreamModelCurrent
	StreamPermissionRequest
	StreamPermissionExpired
	StreamUsage
	StreamEngineEvent
	StreamTurnEnd
	StreamBotRequest
	StreamError
	StreamTextDelta
	StreamTextFlush
	StreamTextFinal
	StreamUserText
	StreamToolStart
	StreamToolEnd
	StreamControlRequest
	StreamResult
	StreamTurnStart
)

type StreamFact struct {
	Kind          StreamKind
	SessionID     string
	EngineSession bool
	Commands      []ClaudeSlashCommand
	Models        []ClaudeModelInfo
	Model         string
	RequestID     int
	ToolName      string
	Data          json.RawMessage
	Note          string
	Usage         json.RawMessage
	EngineEvent   *ChatEvent
	IsError       bool
	Subtype       string
	Errors        []string
	Error         string
	Scope         string
	Op            string
	Args          json.RawMessage
	Text          string
	MessageID     string
	UUID          string
	Index         int
	BlockIndex    int
	BlockCount    int
	StreamIndex   int
	StreamKnown   bool
	Compact       bool
	Parent        string
	IsSidechain   bool
	ToolID        string
	Structured    json.RawMessage
	ControlID     string
}
