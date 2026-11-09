//go:build darwin

package app

import (
	"jijm/internal/computer"
	"jijm/internal/computer/native"
	"jijm/internal/remote"
)

// The phone frame stream prefers the hardware H.264 encoder. A machine or
// build where VideoToolbox refuses to start falls back to JPEG in
// mobileComputer.createEncoder; nothing here tries to be clever about it.
func init() {
	newMobileVideoEncoder = newNativeMobileVideoEncoder
}

// nativeMobileVideoEncoder adapts native.H264Encoder's self-contained NV12
// interface to the manager's frame type.
type nativeMobileVideoEncoder struct {
	encoder *native.H264Encoder
}

func newNativeMobileVideoEncoder(config mobileEncoderConfig) (mobileVideoEncoder, error) {
	encoder, err := native.NewH264Encoder(native.H264Config{
		Width:   config.width,
		Height:  config.height,
		FPS:     config.fps,
		Bitrate: config.bitrate,
	})
	if err != nil {
		return nil, err
	}
	return &nativeMobileVideoEncoder{encoder: encoder}, nil
}

func (e *nativeMobileVideoEncoder) Encode(frame computer.Frame) (mobileEncodedVideo, error) {
	data, keyframe, err := e.encoder.Encode(native.NV12Frame{
		Y:        frame.Y,
		UV:       frame.UV,
		YStride:  frame.YStride,
		UVStride: frame.UVStride,
		W:        frame.W,
		H:        frame.H,
	})
	if err != nil {
		return mobileEncodedVideo{}, err
	}
	return mobileEncodedVideo{
		data:      data,
		mediaType: remote.ComputerMediaH264,
		keyframe:  keyframe,
		width:     frame.W,
		height:    frame.H,
	}, nil
}

func (e *nativeMobileVideoEncoder) SetBitrate(bitsPerSecond int) {
	_ = e.encoder.SetBitrate(bitsPerSecond)
}

func (e *nativeMobileVideoEncoder) ForceKeyframe() { e.encoder.ForceKeyframe() }

func (e *nativeMobileVideoEncoder) Close() { e.encoder.Close() }
