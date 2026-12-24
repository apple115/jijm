package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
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

// AttachOptions sizes the stream's screen and chooses what the viewer may
// do. Cols and Rows are required: they are the viewer's size in cells, and
// must be 1..65535.
type AttachOptions struct {
	Cols, Rows uint16
	History    uint
	// Observe watches without typing or resizing: Write and Resize return
	// ErrObserveOnly, and the stream asks the core for RESIZE
	// notifications so the viewer can follow another viewer's size.
	Observe             bool
	ResizeNotifications bool
}

// ExecSpec is one machine.exec call. Argv runs the program as given; Line
// runs a shell line on that machine instead. Leave both empty to let hc
// reject the request. A zero Timeout keeps hc's default (60s).
type ExecSpec struct {
	On      string // machine name; empty is the core's machine
	Cwd     string
	Line    string
	Argv    []string
	Env     map[string]string
	Input   []byte
	Timeout time.Duration
}

// ExecResult is machine.exec's outcome. A nonzero Code or TimedOut is a
// result, not an error. Code is nil when a signal ended the program.
type ExecResult struct {
	Stdout    string
	Stderr    string
	Code      *int32
	Signal    *int32
	TimedOut  bool
	Truncated bool
	MS        uint64
}

// AttachCloseError is the reason the core gave when it closed an attach
// stream, such as a program that exited.
type AttachCloseError struct {
	Reason   string
	ExitCode *int32
	Signal   *int32
}

func (e *AttachCloseError) Error() string {
	var b strings.Builder
	b.WriteString("hc: attach closed")
	if e.Reason != "" {
		b.WriteString(": ")
		b.WriteString(e.Reason)
	}
	if e.ExitCode != nil {
		fmt.Fprintf(&b, " (exit code %d)", *e.ExitCode)
	}
	if e.Signal != nil {
		fmt.Fprintf(&b, " (signal %d)", *e.Signal)
	}
	return b.String()
}
