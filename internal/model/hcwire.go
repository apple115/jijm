package model

import (
	"encoding/json"
	"errors"
)

// ErrNotConnected is reported by List while the RPC connection is down.
var ErrNotConnected = errors.New("hc: not connected")

// Terminal is the part of an hc terminal this milestone uses
// (docs/architecture.md 8.1).
type Terminal struct {
	Address    string            `json:"address"`
	Name       *string           `json:"name,omitempty"`
	State      string            `json:"state"` // live / finished / lost / removed
	Status     *TerminalStatus   `json:"status,omitempty"`
	Turn       uint64            `json:"turn"`
	Title      string            `json:"title"`
	Labels     map[string]string `json:"labels,omitempty"`
	Parent     *string           `json:"parent,omitempty"`
	Cwd        string            `json:"cwd"`
	Foreground json.RawMessage   `json:"foreground,omitempty"`
	CreatedMS  uint64            `json:"created_ms"`
	FinishedMS *uint64           `json:"finished_ms,omitempty"`
	ExitCode   *int32            `json:"exit_code,omitempty"`
	Reason     *string           `json:"reason,omitempty"`
	Reported   bool              `json:"reported"`
}

// TerminalStatus is the OSC 7501 status hc reports for a terminal.
type TerminalStatus struct {
	State    string `json:"state"` // idle / working / done / blocked / error
	Kind     string `json:"kind,omitempty"`
	Progress *uint8 `json:"progress,omitempty"`
	App      string `json:"app,omitempty"`
	Title    string `json:"title,omitempty"`
	Msg      string `json:"msg,omitempty"`
}

// RunSpec starts a worker in a new terminal (docs/architecture.md 4.4).
// Argv[0] may name a template; when it does, Argv[1:] becomes the first
// message, which is why templates carry the task.
type RunSpec struct {
	Env           map[string]string
	Argv          []string
	Name          string
	Cwd           string
	On            string
	Labels        map[string]string
	NoParent      bool
	OutliveParent bool
	Wait          bool
}

// RemoveResult is terminal.rm: the address that was removed.
type RemoveResult struct {
	Removed string `json:"removed"`
}

// RunResult is terminal.run: the terminal plus whether a template's first
// message went in.
type RunResult struct {
	Terminal
	FirstMessage *FirstMessage `json:"first_message,omitempty"`
	Output       *string       `json:"output,omitempty"`
}

// FirstMessage reports a template run's first message.
type FirstMessage struct {
	Sent    bool    `json:"sent"`
	Started *bool   `json:"started,omitempty"`
	Turn    *uint64 `json:"turn,omitempty"`
	Reason  *string `json:"reason,omitempty"`
}

// ListResult is the result of terminal.list, the same projection the GUI
// keeps from events.subscribe.
type ListResult struct {
	Seq       uint64
	Terminals []Terminal
}
