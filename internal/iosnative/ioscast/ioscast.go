// Package ioscast wraps VideoToolbox H.264/HEVC decoding, AVSampleBufferDisplayLayer,
// JPEG fallback, and Picture-in-Picture as a MyGo iOS native view.
package ioscast

import (
	"io"

	"github.com/egoist/mygo/native"
)

// CastView renders incoming remote screen frames on iOS and iPadOS.
//
//mygo:native
type CastView interface {
	native.View
	io.Closer
	// EnqueueFrame decodes and displays one H.264, HEVC, or JPEG frame.
	EnqueueFrame(seq uint64, width, height int, atMS int64, mediaType string, keyframe bool, data []byte)
	// RestartStream flushes the decoder and waits for the next keyframe.
	RestartStream()
	// TogglePiP enters or exits Picture-in-Picture when supported.
	TogglePiP()
	// PiPSupported reports whether AVPictureInPictureController is available.
	PiPSupported() bool
	// OnNeedsKeyFrame notifies Go when decode fails and a fresh keyframe is needed.
	OnNeedsKeyFrame(f func()) io.Closer
	// OnPiPChanged notifies Go when Picture-in-Picture state or error changes.
	OnPiPChanged(f func(active bool, errMsg string)) io.Closer
}
