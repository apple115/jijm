package claude

// MCPServerConfig is the serializable subset of SDK transports owned by jijm.
// Tool policy is deliberately absent: configuring a connection grants no tools.
type MCPServerConfig struct {
	Type    string            `json:"type"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type MCPServerStatus struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	Source    string `json:"source,omitempty"`
	Scope     string `json:"scope,omitempty"`
	ToolCount *int   `json:"tool_count"`
	Error     string `json:"error,omitempty"`
}

// ManagedSkill points to a generated, validated instruction-only plugin.
type ManagedSkill struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// RefreshCapabilities reloads SDK skills and reports commands/models without
// replacing the session. Each result/error retains its existing frame type.
func (s *Session) RefreshCapabilities() error {
	return s.write(command{Type: "refresh_capabilities"})
}

func (s *Session) MCPStatus(requestID int) error {
	return s.write(command{Type: "mcp_status", RequestID: requestID})
}

// SetMCPServers replaces this session's dynamic connections. An empty map
// disconnects all jijm-managed servers. Acknowledgement arrives as mcp_status.
func (s *Session) SetMCPServers(servers map[string]MCPServerConfig, requestID int) error {
	return s.write(command{Type: "set_mcp_servers", MCPServers: servers, RequestID: requestID})
}

func (s *Session) ReconnectMCP(server string, requestID int) error {
	return s.write(command{Type: "reconnect_mcp", Server: server, RequestID: requestID})
}
