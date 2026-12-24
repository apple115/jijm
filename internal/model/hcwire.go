package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrNotConnected = errors.New("hc: not connected")

type Terminal struct {
	Address    string            `json:"address"`
	Name       *string           `json:"name,omitempty"`
	State      string            `json:"state"`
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

type TerminalStatus struct {
	State    string `json:"state"`
	Kind     string `json:"kind,omitempty"`
	Progress *uint8 `json:"progress,omitempty"`
	App      string `json:"app,omitempty"`
	Title    string `json:"title,omitempty"`
	Msg      string `json:"msg,omitempty"`
}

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

type RemoveResult struct {
	Removed string `json:"removed"`
}

type RunResult struct {
	Terminal
	FirstMessage *FirstMessage `json:"first_message,omitempty"`
	Output       *string       `json:"output,omitempty"`
}

type FirstMessage struct {
	Sent    bool    `json:"sent"`
	Started *bool   `json:"started,omitempty"`
	Turn    *uint64 `json:"turn,omitempty"`
	Reason  *string `json:"reason,omitempty"`
}

type ListResult struct {
	Seq       uint64
	Terminals []Terminal
}

type Snapshot struct {
	Seq       uint64
	Terminals []Terminal

	Reconnected bool
}

type Event struct {
	Seq      uint64
	Type     string
	Terminal string
	Data     json.RawMessage
}

type Missed struct {
	Seq       uint64
	Terminals []Terminal
}

type ReadResult struct {
	Text     string  `json:"text"`
	Complete bool    `json:"complete"`
	How      string  `json:"how"`
	Why      *string `json:"why,omitempty"`
}

type SendResult struct {
	Turn    uint64  `json:"turn"`
	Status  *string `json:"status,omitempty"`
	Started *bool   `json:"started,omitempty"`
}

type KeysResult struct {
	Turn   uint64  `json:"turn"`
	Status *string `json:"status,omitempty"`
}

type InterruptResult struct {
	Key     string `json:"key"`
	Outcome string `json:"outcome"`
}

type MachineView struct {
	Name      string  `json:"name"`
	Target    string  `json:"target"`
	ID        string  `json:"id"`
	Host      string  `json:"host"`
	Version   string  `json:"version"`
	State     string  `json:"state"`
	Session   *string `json:"session,omitempty"`
	Temporary bool    `json:"temporary,omitempty"`
	Via       bool    `json:"via,omitempty"`
	Why       *string `json:"why,omitempty"`
	SinceMS   *uint64 `json:"since_ms,omitempty"`
}

type AttachOptions struct {
	Cols, Rows uint16
	History    uint

	Observe             bool
	ResizeNotifications bool
}

type ExecSpec struct {
	On      string
	Cwd     string
	Line    string
	Argv    []string
	Env     map[string]string
	Input   []byte
	Timeout time.Duration
}

type ExecResult struct {
	Stdout    string
	Stderr    string
	Code      *int32
	Signal    *int32
	TimedOut  bool
	Truncated bool
	MS        uint64
}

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
