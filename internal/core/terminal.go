package core

import (
	"context"
	"io"

	"jijm/internal/model"
)

type TerminalConn interface {
	io.ReadWriteCloser

	Resize(cols, rows int) error

	Done() <-chan struct{}
}

type TerminalStream interface {
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Close() error
	Frame() (model.TerminalFrame, bool)
	SetWakeHook(fn func())
}

type TerminalConnector interface {
	TerminalAddress(ctx context.Context, target model.ProjectRef) (string, error)
	AttachTerminal(ctx context.Context, on, address string, cols, rows int) (TerminalConn, error)
}
