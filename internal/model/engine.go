package model

import "encoding/json"

// EngineID names one chat engine.
type EngineID string

const (
	Claude EngineID = "claude"
	Agy    EngineID = "agy"
	Codex  EngineID = "codex"
	Pi     EngineID = "pi"
)

// Name is the engine's display name.
func (id EngineID) Name() string {
	switch id {
	case Agy:
		return "agy"
	case Codex:
		return "Codex"
	case Pi:
		return "Pi"
	case Claude, "":
		return "Claude Code"
	default:
		return string(id)
	}
}

// ErrorLabel is the short engine name used in failure rows.
func (id EngineID) ErrorLabel() string {
	if id == Claude || id == "" {
		return "Claude"
	}
	return id.Name()
}

// ChatEventKind identifies one normalized engine event.
type ChatEventKind uint8

const (
	SessionReady ChatEventKind = iota + 1
	TextDelta
	TextFinal
	TextFlush
	ToolStart
	ToolEnd
	TurnEnd
	ModelList
	ModelCurrent
	Failure
	PermissionRequest
	PermissionExpired
)

// ChatEventStatus identifies the terminal state of a turn or tool call.
type ChatEventStatus uint8

const (
	Completed ChatEventStatus = iota + 1
	Canceled
	Failed
)

// ChatModel describes one model advertised by an engine.
type ChatModel struct {
	ID               string
	Name             string
	Description      string
	ReasoningEfforts []string
	IsDefault        bool
}

// ChatEvent is one normalized event emitted by any chat engine session.
type ChatEvent struct {
	Kind       ChatEventKind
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
	Status     ChatEventStatus
	Error      string
	Models     []ChatModel
	RequestID  int
	Note       string
}
