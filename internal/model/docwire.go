package model

import (
	"errors"
)

// ChatSummary holds the compact conversation metadata derived for chat lists
// and snapshots without keeping full item slices resident.
type ChatSummary struct {
	Preview        string
	AssistantTurns int
	LastExecError  string
	// ExecRunning is the durable running marker on a user item (the
	// executing host wrote it; it survives restarts and syncs with the
	// chat document to whichever host is looking).
	ExecRunning bool
}

// SyncBlobRef is one attachment reference inside a chat document along with
// the row metadata the blob sync pass filters on.
type SyncBlobRef struct {
	ID     string
	Kind   string
	Author string
	State  string
}

// ChatFileRefJSON is the persisted form of a file chip. chatFileRef has
// unexported fields, so JSON would otherwise write an empty object.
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

// SyncWorkspaceDoc is the document id of the shared workspace document.
const SyncWorkspaceDoc = "workspace"

// ErrLocked means the local documents are open in another jijm instance.
var ErrLocked = errors.New("app: local documents are open in another jijm instance")

// ErrWorkspaceNotEmpty means the workspace already has projects or chats.
var ErrWorkspaceNotEmpty = errors.New("app: workspace already has projects or chats; v1 does not merge workspaces")

// ErrWorkspaceJoined means the host already joined a workspace.
var ErrWorkspaceJoined = errors.New("app: host already joined a workspace; v1 does not merge workspaces")
