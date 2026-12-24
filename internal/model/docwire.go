package model

import (
	"errors"
)

type ChatSummary struct {
	Preview        string
	AssistantTurns int
	LastExecError  string

	ExecRunning bool
}

type SyncBlobRef struct {
	ID     string
	Kind   string
	Author string
	State  string
}

type ChatFileRefJSON struct {
	Path           string `json:"path"`
	Dir            bool   `json:"dir,omitempty"`
	Line           int    `json:"line,omitempty"`
	Tool           bool   `json:"tool,omitempty"`
	Counted        bool   `json:"counted,omitempty"`
	Added          int    `json:"added,omitempty"`
	Deleted        int    `json:"deleted,omitempty"`
	Patch          string `json:"patch,omitempty"`
	BeforeSnapshot string `json:"before_snapshot,omitempty"`
	AfterSnapshot  string `json:"after_snapshot,omitempty"`
	BeforeText     string `json:"before_text,omitempty"`
	AfterText      string `json:"after_text,omitempty"`
	Confidence     string `json:"confidence,omitempty"`
	Truncated      bool   `json:"truncated,omitempty"`
}

const SyncWorkspaceDoc = "workspace"

var ErrLocked = errors.New("app: local documents are open in another jijm instance")

var ErrWorkspaceNotEmpty = errors.New("app: workspace already has projects or chats; v1 does not merge workspaces")

var ErrWorkspaceJoined = errors.New("app: host already joined a workspace; v1 does not merge workspaces")
