package model

import "time"

// SSHTarget is where an SSH log resource lives.
type SSHTarget struct {
	Address     string
	User        string
	Fingerprint string
}

// SSHSource is one readable log source on a target.
type SSHSource struct {
	File   string
	Unit   string
	Filter bool
}

// SSHDockerPolicy bounds which containers a resource may read.
type SSHDockerPolicy struct {
	Enabled    bool     `json:"enabled,omitempty"`
	Containers []string `json:"containers,omitempty"`
	Filter     bool     `json:"filter,omitempty"`
}

// SSHResource is one saved SSH log resource for a project.
type SSHResource struct {
	SSHTarget
	PasswordFile   string   `json:"password_file"`
	Projects       []string `json:"project_ids"`
	Sources        map[string]SSHSource
	Docker         SSHDockerPolicy `json:"docker,omitempty"`
	Disabled       bool
	MaxLines       int `json:"max_lines,omitempty"`
	MaxOutputKiB   int `json:"max_output_kib,omitempty"`
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// Active reports whether the resource is enabled and grants at least one
// read-only capability (Docker or log sources).
func (r SSHResource) Active() bool {
	return !r.Disabled && (len(r.Sources) > 0 || r.Docker.Enabled)
}

// SSHContainer is one Docker container on a target.
type SSHContainer struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	Status string `json:"status"`
	Ports  string `json:"ports,omitempty"`
}

// SSHLogsAuditEntry is one recorded bridge operation.
type SSHLogsAuditEntry struct {
	ID       string    `json:"operation_id"`
	Project  string    `json:"project_id"`
	Chat     string    `json:"chat_id"`
	Target   string    `json:"target,omitempty"`
	Source   string    `json:"source,omitempty"`
	Command  string    `json:"command,omitempty"`
	Error    string    `json:"error,omitempty"`
	Time     time.Time `json:"time"`
	Duration int64     `json:"duration_ms"`
	Status   string    `json:"status"`
}
