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

	"jijm/internal/model"
)

// ErrHCPath is reported when no hc executable was found.
var ErrHCPath = errors.New("hc: hc executable not found")

// Terminal, Status, ListResult, RunSpec, RunResult, FirstMessage and
// ErrNotConnected are defined in internal/model (wire/domain structs) so
// non-hc packages can name them without importing this transport package;
// aliased here for existing callers.
var ErrNotConnected = model.ErrNotConnected

type Terminal = model.Terminal

type Status = model.TerminalStatus

type ListResult = model.ListResult

type RunSpec = model.RunSpec

type RunResult = model.RunResult

type FirstMessage = model.FirstMessage

type RemoveResult = model.RemoveResult

// Snapshot is the terminal set returned by events.subscribe.
type Snapshot struct {
	Seq       uint64
	Terminals []Terminal
	// Reconnected is true for every snapshot after the first one: seq
	// resets with the connection, so it must not be compared across
	// connections (docs/architecture.md 4.2, 9.3).
	Reconnected bool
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
