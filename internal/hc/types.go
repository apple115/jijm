package hc

import (
	"errors"

	"jijm/internal/model"
)

var ErrHCPath = errors.New("hc: hc executable not found")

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
