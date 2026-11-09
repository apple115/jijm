package computer

import "testing"

// nv12Frame returns a w×h frame of one luma value and one chroma sample.
func nv12Frame(w, h int, y, cb, cr byte) Frame {
	cw, ch := (w+1)/2, (h+1)/2
	frame := Frame{
		Y: make([]byte, w*h), UV: make([]byte, 2*cw*ch),
		YStride: w, UVStride: 2 * cw, W: w, H: h,
	}
	for i := range frame.Y {
		frame.Y[i] = y
	}
	for i := 0; i < len(frame.UV); i += 2 {
		frame.UV[i], frame.UV[i+1] = cb, cr
	}
	return frame
}

func TestFrameRGBABT709VideoRange(t *testing.T) {
	tests := []struct {
		name      string
		y, cb, cr byte
		want      [3]byte
	}{
		{"video black", 16, 128, 128, [3]byte{0, 0, 0}},
		{"video white", 235, 128, 128, [3]byte{255, 255, 255}},
		{"mid grey", 126, 128, 128, [3]byte{128, 128, 128}},
		{"red", 63, 102, 240, [3]byte{255, 0, 0}},
		{"green", 173, 42, 26, [3]byte{0, 255, 0}},
		{"blue", 32, 240, 118, [3]byte{0, 0, 255}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pix := nv12Frame(2, 2, test.y, test.cb, test.cr).RGBA()
			if len(pix) != 16 {
				t.Fatalf("length = %d, want 16", len(pix))
			}
			for i := 0; i < len(pix); i += 4 {
				got := [3]byte{pix[i], pix[i+1], pix[i+2]}
				if pix[i+3] != 255 {
					t.Fatalf("pixel %d alpha = %d, want 255", i/4, pix[i+3])
				}
				for k := range 3 {
					if diff := int(got[k]) - int(test.want[k]); diff < -2 || diff > 2 {
						t.Fatalf("pixel %d = %v, want %v within 2", i/4, got, test.want)
					}
				}
			}
		})
	}
}

func TestFrameRGBAReadsPlanesAtTheirStrides(t *testing.T) {
	// 2×2 luma in rows of 4 bytes, chroma in rows of 4 bytes, with padding
	// bytes that would change the picture if they were read as samples.
	frame := Frame{
		W: 2, H: 2, YStride: 4, UVStride: 4,
		Y:  []byte{16, 16, 0xEE, 0xEE, 16, 16, 0xEE, 0xEE},
		UV: []byte{128, 128, 0xEE, 0xEE, 128, 128, 0xEE, 0xEE},
	}
	pix := frame.RGBA()
	for i := 0; i < len(pix); i += 4 {
		if pix[i] != 0 || pix[i+1] != 0 || pix[i+2] != 0 || pix[i+3] != 255 {
			t.Fatalf("pixel %d = %v, want black", i/4, pix[i:i+4])
		}
	}
}

func TestFrameRGBAOddSize(t *testing.T) {
	// A window capped by aspect ratio can have an odd side; the chroma grid
	// rounds up.
	pix := nv12Frame(3, 3, 16, 128, 128).RGBA()
	if len(pix) != 4*3*3 {
		t.Fatalf("length = %d, want 36", len(pix))
	}
	for i := 0; i < len(pix); i += 4 {
		if pix[i] != 0 || pix[i+1] != 0 || pix[i+2] != 0 || pix[i+3] != 255 {
			t.Fatalf("pixel %d = %v, want black", i/4, pix[i:i+4])
		}
	}
}

func TestFrameRGBARejectsIncompletePlanes(t *testing.T) {
	valid := nv12Frame(4, 4, 16, 128, 128)
	tests := []struct {
		name  string
		frame Frame
	}{
		{"zero size", Frame{W: 0, H: 0}},
		{"short luma", Frame{Y: valid.Y[:10], UV: valid.UV, YStride: 4, UVStride: 4, W: 4, H: 4}},
		{"short chroma", Frame{Y: valid.Y, UV: valid.UV[:4], YStride: 4, UVStride: 4, W: 4, H: 4}},
		{"short luma stride", Frame{Y: valid.Y, UV: valid.UV, YStride: 3, UVStride: 4, W: 4, H: 4}},
		{"odd chroma stride", Frame{Y: valid.Y, UV: make([]byte, 32), YStride: 4, UVStride: 5, W: 4, H: 4}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if pix := test.frame.RGBA(); pix != nil {
				t.Fatalf("RGBA returned %d bytes for an incomplete frame", len(pix))
			}
		})
	}
}

func TestFrameScaledAveragesBoxes(t *testing.T) {
	// A 4×4 picture whose left half is video black (16) and right half is
	// mid grey (126); scaling to 2×2 must average each box, not sample it.
	frame := Frame{
		Y: []byte{
			16, 16, 126, 126,
			16, 16, 126, 126,
			16, 16, 126, 126,
			16, 16, 126, 126,
		},
		UV:       []byte{128, 128, 64, 128, 128, 128, 192, 128},
		YStride:  4,
		UVStride: 4,
		W:        4, H: 4,
	}
	scaled := frame.Scaled(2, 2)
	if scaled.W != 2 || scaled.H != 2 || scaled.YStride != 2 || scaled.UVStride != 2 {
		t.Fatalf("scaled = %+v", scaled)
	}
	if scaled.Y[0] != 16 || scaled.Y[1] != 126 || scaled.Y[2] != 16 || scaled.Y[3] != 126 {
		t.Fatalf("luma = %v, want the box averages", scaled.Y)
	}
	// The target's one chroma sample averages all four source samples.
	if len(scaled.UV) != 2 || scaled.UV[0] != 128 || scaled.UV[1] != 128 {
		t.Fatalf("chroma = %v, want 128,128", scaled.UV)
	}
	if scaled.Seq != frame.Seq {
		t.Fatalf("scaled seq = %d, want %d", scaled.Seq, frame.Seq)
	}
}

func TestFrameScaledReadsPlanesAtTheirStrides(t *testing.T) {
	// A 2-pixel-wide picture in 4-byte rows: each row's last two bytes are
	// padding that would change the average if read as samples.
	frame := Frame{
		Y: []byte{
			16, 16, 0xEE, 0xEE,
			16, 16, 0xEE, 0xEE,
			200, 200, 0xEE, 0xEE,
			200, 200, 0xEE, 0xEE,
		},
		UV:       []byte{128, 128, 0xEE, 0xEE, 128, 128, 0xEE, 0xEE},
		YStride:  4,
		UVStride: 4,
		W:        2, H: 4,
	}
	scaled := frame.Scaled(2, 2)
	if scaled.W != 2 || scaled.H != 2 {
		t.Fatalf("scaled = %+v", scaled)
	}
	for i, want := range []byte{16, 16, 200, 200} {
		if scaled.Y[i] != want {
			t.Fatalf("luma[%d] = %d, want %d", i, scaled.Y[i], want)
		}
	}
	if len(scaled.UV) != 2 || scaled.UV[0] != 128 || scaled.UV[1] != 128 {
		t.Fatalf("chroma = %v, want 128,128", scaled.UV)
	}
}

func TestFrameScaledNeverUpscalesAndRoundsEven(t *testing.T) {
	frame := nv12Frame(5, 5, 100, 128, 128)
	// No upscaling, and the odd source side rounds down for 420v.
	if up := frame.Scaled(10, 10); up.W != 4 || up.H != 4 {
		t.Fatalf("upscaled to %d×%d", up.W, up.H)
	}
	if even := nv12Frame(4, 4, 100, 128, 128).Scaled(10, 10); even.W != 4 || even.H != 4 {
		t.Fatalf("larger target changed an even frame to %d×%d", even.W, even.H)
	}
	scaled := frame.Scaled(3, 3)
	if scaled.W != 2 || scaled.H != 2 {
		t.Fatalf("odd target = %d×%d, want 2×2", scaled.W, scaled.H)
	}
	// One axis may shrink while the other stays at the source size.
	wide := nv12Frame(6, 4, 100, 128, 128).Scaled(8, 2)
	if wide.W != 6 || wide.H != 2 {
		t.Fatalf("mixed target = %d×%d, want 6×2", wide.W, wide.H)
	}
}

func TestFrameScaledRejectsInvalidFrames(t *testing.T) {
	if got := (Frame{W: 4, H: 4}).Scaled(2, 2); got.W != 0 || got.H != 0 {
		t.Fatalf("invalid frame scaled to %+v", got)
	}
}

func TestFrameValidIgnoresTrailingPadding(t *testing.T) {
	frame := nv12Frame(4, 4, 16, 128, 128)
	frame.Y = append(frame.Y, 0xEE)
	frame.UV = append(frame.UV, 0xEE, 0xEE)
	if !frame.valid() {
		t.Fatal("a frame with trailing padding was rejected")
	}
}
