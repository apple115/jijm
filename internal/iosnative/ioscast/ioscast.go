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

	SetCursorPosition(nx, ny, sourceLogicalW, sourceLogicalH float64, visible bool)

	SetCursorImage(png []byte, width, height, hotX, hotY, scale float64, hidden bool)

	RestartStream()

	TogglePiP()

	PiPSupported() bool

	OnNeedsKeyFrame(f func()) io.Closer

	OnPiPChanged(f func(active bool, errMsg string)) io.Closer
}
