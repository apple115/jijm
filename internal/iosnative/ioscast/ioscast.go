package ioscast

import (
	"io"

	"github.com/egoist/mygo/native"
)

//mygo:native
type CastView interface {
	native.View
	io.Closer

	EnqueueFrame(seq uint64, width, height int, atMS int64, mediaType string, keyframe bool, data []byte)

	RestartStream()

	TogglePiP()

	PiPSupported() bool

	OnNeedsKeyFrame(f func()) io.Closer

	OnPiPChanged(f func(active bool, errMsg string)) io.Closer
}
