//go:build darwin

package native

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestH264AVCCKeepsLengthPrefixedUnits(t *testing.T) {
	// The first NAL is 256 bytes long, so its length prefix is 00 00 01 00:
	// a naive "starts with 00 00 01" check would mistake it for Annex B.
	first := bytes.Repeat([]byte{0x65}, 256)
	second := []byte{0x41, 0x9a}
	var data []byte
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(first)))
	data = append(data, header[:]...)
	data = append(data, first...)
	binary.BigEndian.PutUint32(header[:], uint32(len(second)))
	data = append(data, header[:]...)
	data = append(data, second...)

	got := h264AVCC(data)
	if !bytes.Equal(got, data) {
		t.Fatalf("AVCC input was rewritten: %d → %d bytes", len(data), len(got))
	}
	got[0] = 0xff
	if data[0] != 0x00 {
		t.Fatal("h264AVCC returned the caller's buffer instead of a copy")
	}
}

func TestH264AVCCConvertsAnnexB(t *testing.T) {
	// 4-byte start code, then a 3-byte start code for the second NAL. The
	// trailing zero is a start-code prefix, not payload.
	data := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1f,
		0x00, 0x00, 0x01, 0x68, 0xce, 0x3c, 0x80,
		0x00,
	}
	got := h264AVCC(data)
	want := []byte{
		0x00, 0x00, 0x00, 0x04, 0x67, 0x42, 0x00, 0x1f,
		0x00, 0x00, 0x00, 0x04, 0x68, 0xce, 0x3c, 0x80,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("converted = %x, want %x", got, want)
	}
}

func TestH264AVCCLeavesShortOrBareBuffersAlone(t *testing.T) {
	for _, data := range [][]byte{
		nil,
		{0x65},
		{0x65, 0x88, 0x84, 0x00},
		{0x65, 0x88, 0x84, 0x21},
	} {
		if got := h264AVCC(data); !bytes.Equal(got, data) {
			t.Fatalf("h264AVCC(%x) = %x", data, got)
		}
	}
}

func TestH264KeyframePayloadPrefixesSPSAndPPS(t *testing.T) {
	sps := []byte{0x67, 0x42, 0x00, 0x1f}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	access := []byte{0x00, 0x00, 0x00, 0x02, 0x65, 0x88}

	payload := h264KeyframePayload(access, sps, pps)
	offset := 0
	read := func() []byte {
		length := int(binary.BigEndian.Uint16(payload[offset:]))
		offset += 2
		value := payload[offset : offset+length]
		offset += length
		return value
	}
	if got := read(); !bytes.Equal(got, sps) {
		t.Fatalf("SPS = %x, want %x", got, sps)
	}
	if got := read(); !bytes.Equal(got, pps) {
		t.Fatalf("PPS = %x, want %x", got, pps)
	}
	if !bytes.Equal(payload[offset:], access) {
		t.Fatalf("access unit = %x, want %x", payload[offset:], access)
	}
}

func TestValidNV12(t *testing.T) {
	valid := NV12Frame{
		Y: make([]byte, 8*6), UV: make([]byte, 8*3),
		YStride: 8, UVStride: 8, W: 8, H: 6,
	}
	if !validNV12(valid) {
		t.Fatal("valid frame rejected")
	}
	tests := []struct {
		name  string
		frame NV12Frame
	}{
		{"zero size", NV12Frame{}},
		{"short luma", NV12Frame{Y: valid.Y[:20], UV: valid.UV, YStride: 8, UVStride: 8, W: 8, H: 6}},
		{"short chroma", NV12Frame{Y: valid.Y, UV: valid.UV[:4], YStride: 8, UVStride: 8, W: 8, H: 6}},
		{"narrow luma stride", NV12Frame{Y: valid.Y, UV: valid.UV, YStride: 7, UVStride: 8, W: 8, H: 6}},
		{"odd chroma stride", NV12Frame{Y: valid.Y, UV: valid.UV, YStride: 8, UVStride: 7, W: 8, H: 6}},
		{"narrow chroma stride", NV12Frame{Y: valid.Y, UV: valid.UV, YStride: 8, UVStride: 6, W: 8, H: 6}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if validNV12(test.frame) {
				t.Fatal("invalid frame accepted")
			}
		})
	}
}
