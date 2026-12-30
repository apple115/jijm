package screencast

import (
	"bytes"
	"math"
	"testing"
)

func TestWincastBinaryFrameRoundTrip(t *testing.T) {
	in := Frame{
		Data:         []byte{0x00, 0x00, 0x00, 0x04, 0x67, 0x42, 0x00, 0x1e},
		Width:        2560,
		Height:       1440,
		Keyframe:     true,
		SourceAspect: 16.0 / 9.0,
		MediaType:    "video/hevc",
		Region:       &Region{X: 0.25, Y: 0.1, Width: 0.5, Height: 0.5},
	}
	var buf bytes.Buffer
	if err := WriteWincastFrame(&buf, in); err != nil {
		t.Fatalf("WriteWincastFrame: %v", err)
	}
	if buf.Len() != WincastFrameHeaderBytes+len(in.Data) {
		t.Fatalf("encoded len = %d, want %d", buf.Len(), WincastFrameHeaderBytes+len(in.Data))
	}
	got, err := ReadWincastFrame(&buf)
	if err != nil {
		t.Fatalf("ReadWincastFrame: %v", err)
	}
	if !bytes.Equal(got.Data, in.Data) || got.Width != 2560 || got.Height != 1440 || !got.Keyframe || got.MediaType != "video/hevc" {
		t.Fatalf("got = %+v", got)
	}
	if math.Abs(got.SourceAspect-in.SourceAspect) > 1e-4 {
		t.Fatalf("aspect = %f, want %f", got.SourceAspect, in.SourceAspect)
	}
	if got.Region == nil || math.Abs(got.Region.X-0.25) > 1e-4 || math.Abs(got.Region.Width-0.5) > 1e-4 {
		t.Fatalf("region = %+v", got.Region)
	}

	// Full-frame (Region == nil) stays nil after round-trip.
	full := Frame{Data: []byte{1, 2, 3}, Width: 1920, Height: 1080, MediaType: "video/h264", SourceAspect: 1.5}
	buf.Reset()
	if err := WriteWincastFrame(&buf, full); err != nil {
		t.Fatal(err)
	}
	gotFull, err := ReadWincastFrame(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if gotFull.Region != nil || gotFull.Keyframe || gotFull.MediaType != "video/h264" {
		t.Fatalf("gotFull = %+v", gotFull)
	}
}
