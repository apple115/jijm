package core

import (
	"context"
	"io"

	"jijm/internal/model"
)

// TerminalConn is one open terminal attachment.
type TerminalConn interface {
	io.ReadWriteCloser
	// Resize asks the host to draw its screen at this size.
	Resize(cols, rows int) error
	// Done is closed when the attachment ends, on its own or by Close.
	Done() <-chan struct{}
}

// TerminalStream is the framed-VT stream a terminal panel consumes:
// the write side of an attachment plus its queued frames. It is not a
// TerminalConn (it has no Read); *host.FrameStream implements it.
type TerminalStream interface {
	Write(p []byte) (int, error)
	Resize(cols, rows int) error
	Close() error
	Frame() (model.TerminalFrame, bool)
	SetWakeHook(fn func())
}

// TerminalConnector reaches a terminal on this machine: it resolves the
// hc address an attachment follows and opens the attach stream.
type TerminalConnector interface {
	TerminalAddress(ctx context.Context, target model.ProjectRef) (string, error)
	AttachTerminal(ctx context.Context, on, address string, cols, rows int) (TerminalConn, error)
}
