package screencast

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// WincastFrameHeaderBytes is the fixed 33-byte binary header sent over the
	// Named Pipe ahead of each AVCC video access unit:
	//   [0..4]   uint32 payload length (big-endian)
	//   [4]      uint8  flags (bit0 = keyframe, bit1 = hevc)
	//   [5..9]   uint32 width
	//   [9..13]  uint32 height
	//   [13..17] float32 source aspect
	//   [17..33] float32[4] region (x, y, w, h)
	WincastFrameHeaderBytes = 33
	WincastMaxFrameBytes    = 16 << 20

	WincastFlagKeyframe byte = 1 << 0
	WincastFlagHEVC     byte = 1 << 1
)

// WriteWincastFrame serializes a screencast Frame into the 33-byte binary
// framing shared between tools/jijm-wincast and jijm-host.exe.
func WriteWincastFrame(w io.Writer, f Frame) error {
	if len(f.Data) > WincastMaxFrameBytes {
		return fmt.Errorf("screencast: frame payload %d exceeds limit", len(f.Data))
	}
	var hdr [WincastFrameHeaderBytes]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(f.Data)))
	var flags byte
	if f.Keyframe {
		flags |= WincastFlagKeyframe
	}
	if f.MediaType == "video/hevc" {
		flags |= WincastFlagHEVC
	}
	hdr[4] = flags
	binary.BigEndian.PutUint32(hdr[5:9], uint32(max(0, f.Width)))
	binary.BigEndian.PutUint32(hdr[9:13], uint32(max(0, f.Height)))
	binary.BigEndian.PutUint32(hdr[13:17], math.Float32bits(float32(f.SourceAspect)))
	rx, ry, rw, rh := float32(0), float32(0), float32(1), float32(1)
	if f.Region != nil {
		rx = float32(f.Region.X)
		ry = float32(f.Region.Y)
		rw = float32(f.Region.Width)
		rh = float32(f.Region.Height)
	}
	binary.BigEndian.PutUint32(hdr[17:21], math.Float32bits(rx))
	binary.BigEndian.PutUint32(hdr[21:25], math.Float32bits(ry))
	binary.BigEndian.PutUint32(hdr[25:29], math.Float32bits(rw))
	binary.BigEndian.PutUint32(hdr[29:33], math.Float32bits(rh))

	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(f.Data) > 0 {
		if _, err := w.Write(f.Data); err != nil {
			return err
		}
	}
	return nil
}

// ReadWincastFrame decodes one 33-byte-header AVCC video frame from r.
func ReadWincastFrame(r io.Reader) (Frame, error) {
	var hdr [WincastFrameHeaderBytes]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	n := binary.BigEndian.Uint32(hdr[0:4])
	if n > WincastMaxFrameBytes {
		return Frame{}, fmt.Errorf("screencast: wincast frame too large (%d)", n)
	}
	data := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(r, data); err != nil {
			return Frame{}, err
		}
	}
	flags := hdr[4]
	mediaType := "video/h264"
	if flags&WincastFlagHEVC != 0 {
		mediaType = "video/hevc"
	}
	rx := float64(math.Float32frombits(binary.BigEndian.Uint32(hdr[17:21])))
	ry := float64(math.Float32frombits(binary.BigEndian.Uint32(hdr[21:25])))
	rw := float64(math.Float32frombits(binary.BigEndian.Uint32(hdr[25:29])))
	rh := float64(math.Float32frombits(binary.BigEndian.Uint32(hdr[29:33])))
	var region *Region
	if rw > 0 && rh > 0 && (rx != 0 || ry != 0 || rw < 0.999 || rh < 0.999) {
		region = &Region{X: rx, Y: ry, Width: rw, Height: rh}
	}
	return Frame{
		Data:         data,
		Width:        int(binary.BigEndian.Uint32(hdr[5:9])),
		Height:       int(binary.BigEndian.Uint32(hdr[9:13])),
		Keyframe:     flags&WincastFlagKeyframe != 0,
		Region:       region,
		SourceAspect: float64(math.Float32frombits(binary.BigEndian.Uint32(hdr[13:17]))),
		MediaType:    mediaType,
	}, nil
}

type wincastCommand struct {
	ID         uint64              `json:"id,omitempty"`
	T          string              `json:"t"`
	Pipe       string              `json:"pipe,omitempty"`
	WindowID   uint32              `json:"window_id,omitempty"`
	DisplayID  uint32              `json:"display_id,omitempty"`
	FPS        int                 `json:"fps,omitempty"`
	MaxWidth   int                 `json:"max_width,omitempty"`
	Bitrate    int                 `json:"bitrate,omitempty"`
	Codec      string              `json:"codec,omitempty"`
	HideCursor bool                `json:"hide_cursor,omitempty"`
	Viewport   *Viewport           `json:"viewport,omitempty"`
	SkipMod    int                 `json:"skip_mod,omitempty"`
	Input      *Input              `json:"input,omitempty"`
	Virtual    *VirtualDisplaySpec `json:"virtual,omitempty"`
}

type wincastProbeResult struct {
	HardwareH264 bool   `json:"hardware_h264"`
	HardwareHEVC bool   `json:"hardware_hevc"`
	EncoderName  string `json:"encoder_name,omitempty"`
	HasVDD       bool   `json:"has_vdd"`
	VDDDisplayID uint32 `json:"vdd_display_id,omitempty"`
	Elevated     bool   `json:"elevated"`
	DPIAware     bool   `json:"dpi_aware"`
}

type wincastEvent struct {
	ID        uint64              `json:"id,omitempty"`
	T         string              `json:"t"`
	OK        bool                `json:"ok,omitempty"`
	Error     string              `json:"error,omitempty"`
	Status    string              `json:"status,omitempty"`
	Probe     *wincastProbeResult `json:"probe,omitempty"`
	Windows   []Window            `json:"windows,omitempty"`
	Apps      []App               `json:"apps,omitempty"`
	Frontmost *Window             `json:"frontmost,omitempty"`
	Cursor    *CursorShape        `json:"cursor,omitempty"`
	DisplayID uint32              `json:"display_id,omitempty"`
}

// ResolveWincastBinary locates the jijm-wincast sidecar binary using the same
// precedence as ResolveRDPBinary.
func ResolveWincastBinary() (string, error) {
	if env := strings.TrimSpace(os.Getenv("JIJM_WINCAST_BIN")); env != "" {
		if info, err := os.Stat(env); err == nil && !info.IsDir() {
			return env, nil
		}
		return "", fmt.Errorf("screencast: JIJM_WINCAST_BIN not found: %s", env)
	}
	name := "jijm-wincast"
	if runtime.GOOS == "windows" {
		name = "jijm-wincast.exe"
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, name))
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "tools", "jijm-wincast", "target", "release", name),
			filepath.Join(wd, "tools", "jijm-wincast", "target", "debug", name),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("screencast: jijm-wincast.exe not found next to jijm-host.exe")
}
