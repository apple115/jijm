package core

import "strings"

// TerminalPreset is a user-configured quick-launch command (e.g. "agy") synced
// across paired devices via doc.Workspace.
type TerminalPreset struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Command      string            `json:"command"`
	HostCommands map[string]string `json:"host_commands,omitempty"`
	CreatedAt    int64             `json:"created_at,omitempty"`
}

// ResolveCommand returns the command to execute for hostID, falling back to
// the preset's default Command when no host-specific override is configured.
func (p TerminalPreset) ResolveCommand(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID != "" && len(p.HostCommands) > 0 {
		if override := strings.TrimSpace(p.HostCommands[hostID]); override != "" {
			return override
		}
	}
	return strings.TrimSpace(p.Command)
}
