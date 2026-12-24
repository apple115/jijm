package core

import "jijm/internal/model"

type CastVirtualDisplay interface {
	DisplayID() uint32
	Close()
}

type CastController interface {
	Send(model.Input) error
	Close()
}
