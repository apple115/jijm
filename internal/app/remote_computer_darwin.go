//go:build darwin

package app

import (
	"errors"

	"jijm/internal/computer/native"
)

// nativeRemoteComputerDecoder adapts VideoToolbox's NV12 frames to the
// panel's decoder seam. The native sentinel is translated here so the shared
// code never imports a darwin-only package.
type nativeRemoteComputerDecoder struct {
	decoder *native.H264Decoder
}

func init() {
	newRemoteComputerDecoder = func() (remoteComputerDecoder, error) {
		decoder, err := native.NewH264Decoder()
		if err != nil {
			return nil, err
		}
		return &nativeRemoteComputerDecoder{decoder: decoder}, nil
	}
}

func (d *nativeRemoteComputerDecoder) Decode(payload []byte, seq uint64) (remoteComputerPicture, error) {
	frame, err := d.decoder.Decode(payload, seq)
	if err != nil {
		if errors.Is(err, native.ErrH264NoKeyframe) {
			return remoteComputerPicture{}, errRemoteComputerNoKeyframe
		}
		return remoteComputerPicture{}, err
	}
	return remoteComputerPicture{
		Y:        frame.Y,
		UV:       frame.UV,
		YStride:  frame.YStride,
		UVStride: frame.UVStride,
		W:        frame.W,
		H:        frame.H,
		Seq:      frame.Seq,
	}, nil
}

func (d *nativeRemoteComputerDecoder) Close() {
	d.decoder.Close()
}
