package model

import "time"

type SSHTarget struct {
	Address     string
	User        string
	Fingerprint string
}

type SSHSource struct {
	File   string
	Unit   string
	Filter bool
}

type SSHDockerPolicy struct {
	Enabled    bool     `json:"enabled,omitempty"`
	Containers []string `json:"containers,omitempty"`
	Filter     bool     `json:"filter,omitempty"`
}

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

func (r SSHResource) Active() bool {
	return !r.Disabled && (len(r.Sources) > 0 || r.Docker.Enabled)
}

type SSHContainer struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	Status string `json:"status"`
	Ports  string `json:"ports,omitempty"`
}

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
