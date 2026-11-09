//go:build darwin

package main

import (
	"jijm/internal/computer"
	"jijm/internal/computer/native"
	"jijm/internal/remote"
)

// The fixture uses the same VideoToolbox encoder as the app, so the smoke
// test's H.264 path is the real hardware path. JIJM_FIXTURE_JPEG or a failure
// to create the session leaves fixtureComputer on its JPEG fallback.
func init() {
	newFixtureNativeEncoder = newNativeFixtureEncoder
}

type nativeFixtureEncoder struct {
	encoder *native.H264Encoder
}

func newNativeFixtureEncoder(config fixtureEncoderConfig) (fixtureVideoEncoder, error) {
	encoder, err := native.NewH264Encoder(native.H264Config{
		Width:   config.width,
		Height:  config.height,
		FPS:     config.fps,
		Bitrate: config.bitrate,
	})
	if err != nil {
		return nil, err
	}
	return &nativeFixtureEncoder{encoder: encoder}, nil
}

func (e *nativeFixtureEncoder) Encode(frame computer.Frame) (fixtureVideo, error) {
	data, keyframe, err := e.encoder.Encode(native.NV12Frame{
		Y:        frame.Y,
		UV:       frame.UV,
		YStride:  frame.YStride,
		UVStride: frame.UVStride,
		W:        frame.W,
		H:        frame.H,
	})
	if err != nil {
		return fixtureVideo{}, err
	}
	return fixtureVideo{
		data:      data,
		keyframe:  keyframe,
		mediaType: remote.ComputerMediaH264,
		width:     frame.W,
		height:    frame.H,
	}, nil
}

func (e *nativeFixtureEncoder) ForceKeyframe() { e.encoder.ForceKeyframe() }

func (e *nativeFixtureEncoder) Close() { e.encoder.Close() }
