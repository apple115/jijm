// Package hc talks to herdr-core through two plain `hc connect` stdio
// connections: one for JSON-RPC requests and responses, one for the
// events.subscribe stream (docs/architecture.md 4.2).
//
// Nothing in this package touches the UI. Handlers run on the connection's
// reader goroutine and receive plain data, so a caller can hand them to
// Window.Update.
package hc

import (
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

type State = model.State

var EmptyState = model.EmptyState

var StateFrom = model.StateFrom

type Snapshot = model.Snapshot

type Event = model.Event

type Missed = model.Missed

type ReadResult = model.ReadResult

type SendResult = model.SendResult

type KeysResult = model.KeysResult

type InterruptResult = model.InterruptResult

type MachineView = model.MachineView
