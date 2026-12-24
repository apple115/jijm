package core

import "strings"

type TerminalPreset struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Command      string            `json:"command"`
	HostCommands map[string]string `json:"host_commands,omitempty"`
	CreatedAt    int64             `json:"created_at,omitempty"`
}

func (p TerminalPreset) ResolveCommand(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID != "" && len(p.HostCommands) > 0 {
		if override := strings.TrimSpace(p.HostCommands[hostID]); override != "" {
			return override
		}
	}
	return strings.TrimSpace(p.Command)
}
