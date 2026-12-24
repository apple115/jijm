package core

import "jijm/internal/model"

// CastVirtualDisplay owns a temporary virtual display attached to the
// desktop session until Close is called.
type CastVirtualDisplay interface {
	DisplayID() uint32
	Close()
}

// CastController sends pointer/keyboard input to the captured screen.
type CastController interface {
	Send(model.Input) error
	Close()
}
