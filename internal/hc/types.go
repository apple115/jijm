// Package hc talks to herdr-core through two plain `hc connect` stdio
// connections: one for JSON-RPC requests and responses, one for the
// events.subscribe stream (docs/architecture.md 4.2).
//
// Nothing in this package touches the UI. Handlers run on the connection's
// reader goroutine and receive plain data, so a caller can hand them to
// Window.Update.
package hc

import (
	"encoding/json"
	"errors"
)

// ErrHCPath is reported when no hc executable was found.
var ErrHCPath = errors.New("hc: hc executable not found")

// ErrNotConnected is reported by List while the RPC connection is down.
var ErrNotConnected = errors.New("hc: not connected")

// Terminal is the part of an hc terminal this milestone uses
// (docs/architecture.md 8.1).
type Terminal struct {
	Address    string            `json:"address"`
	Name       *string           `json:"name,omitempty"`
	State      string            `json:"state"` // live / finished / lost / removed
	Status     *Status           `json:"status,omitempty"`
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

// Status is the OSC 7501 status hc reports for a terminal.
type Status struct {
	State    string `json:"state"` // idle / working / done / blocked / error
	Kind     string `json:"kind,omitempty"`
	Progress *uint8 `json:"progress,omitempty"`
	App      string `json:"app,omitempty"`
	Title    string `json:"title,omitempty"`
	Msg      string `json:"msg,omitempty"`
}

// Snapshot is the terminal set returned by events.subscribe.
type Snapshot struct {
	Seq       uint64
	Terminals []Terminal
	// Reconnected is true for every snapshot after the first one: seq
	// resets with the connection, so it must not be compared across
	// connections (docs/architecture.md 4.2, 9.3).
	Reconnected bool
}

// ListResult is the result of terminal.list, the same projection the GUI
// keeps from events.subscribe.
type ListResult struct {
	Seq       uint64
	Terminals []Terminal
}

// Event is one notification of the events.subscribe stream.
type Event struct {
	Seq      uint64
	Type     string // created / restarted / finished / lost / removed / status / turn / ...
	Terminal string
	Data     json.RawMessage
}

// Missed tells the GUI that it missed notifications and gives the
// terminals to rebuild from (docs/architecture.md 7.2).
type Missed struct {
	Seq       uint64
	Terminals []Terminal
}

// ReadResult is terminal.read: the screen plus the history asked for.
// Complete is false when part of what was asked for may be missing, and
// Why says why only the screen came back (working / blocked / error).
type ReadResult struct {
	Text     string  `json:"text"`
	Complete bool    `json:"complete"`
	How      string  `json:"how"` // screen / history / stitched
	Why      *string `json:"why,omitempty"`
}

// SendResult is terminal.send: the turn the text went into and the status
// it saw. Started is nil when the program does not report status.
type SendResult struct {
	Turn    uint64  `json:"turn"`
	Status  *string `json:"status,omitempty"`
	Started *bool   `json:"started,omitempty"`
}

// KeysResult is terminal.keys.
type KeysResult struct {
	Turn   uint64  `json:"turn"`
	Status *string `json:"status,omitempty"`
}

// InterruptResult is terminal.interrupt: the key pressed and what came of
// it (stopped / exited / still_working / unknown).
type InterruptResult struct {
	Key     string `json:"key"`
	Outcome string `json:"outcome"`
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

// MachineView is one entry of machine.list: a configured remote core and
// its line now.
type MachineView struct {
	Name      string  `json:"name"`
	Target    string  `json:"target"`
	ID        string  `json:"id"`
	Host      string  `json:"host"`
	Version   string  `json:"version"`
	State     string  `json:"state"` // connecting / connected / needs_login / unreachable
	Session   *string `json:"session,omitempty"`
	Temporary bool    `json:"temporary,omitempty"`
	Via       bool    `json:"via,omitempty"`
	Why       *string `json:"why,omitempty"`
	SinceMS   *uint64 `json:"since_ms,omitempty"`
}
