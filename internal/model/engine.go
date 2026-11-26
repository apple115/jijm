package model

// EngineID names one chat engine.
type EngineID string

const (
	Claude EngineID = "claude"
	Agy    EngineID = "agy"
	Codex  EngineID = "codex"
)

// Name is the engine's display name.
func (id EngineID) Name() string {
	switch id {
	case Agy:
		return "agy"
	case Codex:
		return "Codex"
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
