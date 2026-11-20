package host

import "context"

const CapabilityLimit = 64

const SkillDocumentLimit = 128 << 10

type MCPConfig struct {
	Type    string            `json:"type"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type ManagedSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Document    string `json:"document"`
	Enabled     bool   `json:"enabled"`
}

type ManagedMCP struct {
	Name    string    `json:"name"`
	Enabled bool      `json:"enabled"`
	Config  MCPConfig `json:"config"`
}

type MCPStatus struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	ToolCount *int   `json:"tool_count"`
}

type CapabilitySnapshot struct {
	ChatID     string         `json:"chat_id"`
	Revision   string         `json:"revision"`
	ScopeKey   string         `json:"scope_key,omitempty"`
	ScopeLabel string         `json:"scope_label,omitempty"`
	ScopePath  string         `json:"scope_path,omitempty"`
	Skills     []ManagedSkill `json:"skills"`
	MCP        []ManagedMCP   `json:"mcp"`
	MCPStatus  []MCPStatus    `json:"mcp_status,omitempty"`
	MCPLoaded  bool           `json:"mcp_loaded,omitempty"`
	MCPPending bool           `json:"mcp_pending,omitempty"`
	Error      string         `json:"error,omitempty"`
}

type CapabilitySave struct {
	Revision string         `json:"revision"`
	Skills   []ManagedSkill `json:"skills"`
	MCP      []ManagedMCP   `json:"mcp"`
}

type CapabilityControl interface {
	Load(ctx context.Context, chatID string) (CapabilitySnapshot, error)
	Save(ctx context.Context, chatID string, save CapabilitySave) (CapabilitySnapshot, error)
	ImportSkill(ctx context.Context, chatID, dir string) (ManagedSkill, error)
	MCP(ctx context.Context, chatID, action, name string) error
	CanManage() bool
}

type ChatControl interface {
	Restart(ctx context.Context, chatID string) error
	CanRestart() bool
}

type FilesSearchResult struct {
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated,omitempty"`
}

type FileSearch interface {
	SearchFiles(ctx context.Context, project ProjectRef, query string, limit int) (FilesSearchResult, error)
	CanSearch() bool
}
