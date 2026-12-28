package model

// EngineEnv wire types for the "engine.env" RPC: a paired client manages
// one target host's engine credential entries. Values travel only over the
// paired (AEAD) connection and are never returned in results.
type EngineEnvRequest struct {
	Action  string   `json:"action"` // list | set | unset | enable | disable | get_text | set_text
	Key     string   `json:"key,omitempty"`
	Value   string   `json:"value,omitempty"`   // set only
	Enabled *bool    `json:"enabled,omitempty"` // set only; nil means true
	Engines []string `json:"engines,omitempty"` // set only; empty = all engines
	Text    string   `json:"text,omitempty"`    // set_text only: whole export-format file
}

type EngineEnvEntryView struct {
	Key     string   `json:"key"`
	Enabled bool     `json:"enabled"`
	Engines []string `json:"engines,omitempty"`
	// Applied reports the host's own judgment: enabled and applicable to
	// an engine actually present on this host.
	Applied bool `json:"applied"`
}

type EngineEnvResult struct {
	Entries []EngineEnvEntryView `json:"entries,omitempty"`
	// Text is the export-format rendering for get_text; it contains
	// values by design (the paired client that asked is the owner).
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}
