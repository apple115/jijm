package main

// The fixture's fake Mac: two fixed windows and one generated NV12 picture.
// It implements remote.ComputerBackend so the real QUIC server, the protocol's
// binary frames and the iOS decoder are exercised end to end without a screen,
// permissions or ScreenCaptureKit.
//
// Frames are encoded on demand. The server only calls ComputerFrame when every
// watching connection's send queue has room, so encoding here is naturally
// paced by the slowest watcher. A picture is re-encoded only when something
// changed (`dirty`), matching the real encoder's preference for a still image.

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"jijm/internal/computer"
	"jijm/internal/remote"
)

const (
	fixtureComputerWidth  = 900
	fixtureComputerHeight = 600

	fixtureComputerWindowA = 1
	fixtureComputerWindowB = 2
)

// fixtureWindows is the fixed list the phone's picker shows. A real list is
// dynamic; these two never are, so the smoke test can name window 1.
var fixtureWindows = []remote.ComputerWindow{
	{ID: fixtureComputerWindowA, PID: 8801, Owner: "Fixture", Name: "演示窗口", X: 40, Y: 40, W: 900, H: 600, OnScreen: true},
	{ID: fixtureComputerWindowB, PID: 8802, Owner: "Fixture", Name: "测试画面", X: 980, Y: 40, W: 900, H: 600, OnScreen: true},
}

// fixtureComputerProfile retunes the fixture encoder the way the app's
// profiles do: a target width, a nominal frame rate and a bitrate floor.
type fixtureComputerProfile struct {
	name         string
	width        int
	fps          int
	startBitrate int
	minBitrate   int
	quality      int
}

var fixtureComputerProfiles = map[string]fixtureComputerProfile{
	"auto":  {name: "auto", width: 1000, fps: 8, startBitrate: 600_000, minBitrate: 450_000, quality: 60},
	"sharp": {name: "sharp", width: 1280, fps: 8, startBitrate: 1_200_000, minBitrate: 700_000, quality: 75},
	"saver": {name: "saver", width: 720, fps: 4, startBitrate: 450_000, minBitrate: 450_000, quality: 45},
}

func fixtureComputerProfileFor(name string) fixtureComputerProfile {
	if profile, ok := fixtureComputerProfiles[name]; ok {
		return profile
	}
	return fixtureComputerProfiles["auto"]
}

// fixtureMarker is where the last click landed, in normalized coordinates.
type fixtureMarker struct {
	x, y float64
}

// fixtureVideoEncoder is the fixture's encoder seam. VideoToolbox is used on
// darwin when it starts; JPEG is both the fallback and the test path
// (JIJM_FIXTURE_JPEG=1).
type fixtureVideoEncoder interface {
	Encode(computer.Frame) (fixtureVideo, error)
	ForceKeyframe()
	Close()
}

// fixtureVideo is one encoded access unit or JPEG picture.
type fixtureVideo struct {
	data      []byte
	keyframe  bool
	mediaType string
	width     int
	height    int
}

// fixtureEncoderConfig is what an encoder needs at creation.
type fixtureEncoderConfig struct {
	width, height int
	fps           int
	bitrate       int
}

var errFixtureEncoderUnavailable = errors.New("fixture: native video encoder unavailable")

// newFixtureNativeEncoder is replaced on darwin by the VideoToolbox factory.
// Elsewhere the fixture stays on JPEG, which is also the forced fallback.
var newFixtureNativeEncoder = func(fixtureEncoderConfig) (fixtureVideoEncoder, error) {
	return nil, errFixtureEncoderUnavailable
}

// fixtureComputer is the whole computer surface. It keeps the shared state a
// real manager would: which window is mirrored, the pointer marker, the last
// input sentence and the encoder's lifetime.
type fixtureComputer struct {
	mu sync.Mutex

	watching      bool
	windowID      uint32
	profile       string
	seq           uint64
	dirty         bool
	forceKeyframe bool

	marker      *fixtureMarker
	inputStatus string

	encoder      fixtureVideoEncoder
	encoderJPEG  bool
	encoderW     int
	encoderH     int
	encoderName  string
	bitrate      int
	jpegForced   bool
	jpegFallback bool
}

func newFixtureComputer() *fixtureComputer {
	return &fixtureComputer{
		jpegForced: os.Getenv("JIJM_FIXTURE_JPEG") == "1",
	}
}

// close stops the encoder when the fixture exits.
func (c *fixtureComputer) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeEncoderLocked()
}

// ComputerWindows implements remote.ComputerBackend.
func (c *fixtureComputer) ComputerWindows() (remote.ComputerWindowsResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := remote.ComputerWindowsResult{
		Windows:     append([]remote.ComputerWindow(nil), fixtureWindows...),
		Permissions: fixtureComputerPermissions(),
		Status:      c.statusLocked(),
	}
	if c.watching {
		if window, ok := fixtureWindowByID(c.windowID); ok {
			result.Mirrored = &window
		}
	}
	return result, nil
}

// ComputerWatch implements remote.ComputerBackend. Every call is a fresh
// watch: the next ComputerFrame is dirty and forced to be an IDR, which is
// exactly what a reconnecting phone needs.
func (c *fixtureComputer) ComputerWatch(windowID uint32, profile string) (remote.ComputerStateResult, error) {
	window, ok := fixtureWindowByID(windowID)
	if !ok {
		return remote.ComputerStateResult{}, remote.ErrUnknownWindow
	}
	if profile == "" {
		profile = "auto"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.watching || c.windowID != windowID {
		// A new window starts with a clean picture; switching back does not
		// resurrect the old marker.
		c.marker = nil
		c.inputStatus = ""
	}
	c.watching = true
	c.windowID = window.ID
	c.profile = profile
	c.dirty = true
	c.forceKeyframe = true
	state := c.stateLocked()
	return state, nil
}

// ComputerUnwatch implements remote.ComputerBackend.
func (c *fixtureComputer) ComputerUnwatch() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watching = false
	c.dirty = false
	c.forceKeyframe = false
	c.closeEncoderLocked()
}

// ComputerState implements remote.ComputerBackend. Watching is left false;
// the server fills it per connection.
func (c *fixtureComputer) ComputerState() remote.ComputerStateResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stateLocked()
}

// ComputerFrame implements remote.ComputerBackend. It only encodes a dirty
// picture; a still window costs nothing until the next input.
func (c *fixtureComputer) ComputerFrame() (remote.ComputerFrame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.watching || !c.dirty {
		return remote.ComputerFrame{}, false
	}
	profile := fixtureComputerProfileFor(c.profile)
	picture := fixtureComputerPicture(c.windowID, c.marker, c.seq+1)
	width := min(profile.width, picture.W)
	height := picture.H * width / picture.W
	scaled := picture.Scaled(width, height)
	if scaled.W <= 0 || scaled.H <= 0 {
		return remote.ComputerFrame{}, false
	}

	video, err := c.encodeLocked(scaled, profile)
	if err != nil {
		// Leave dirty set: the next tick retries, normally on JPEG.
		return remote.ComputerFrame{}, false
	}
	if len(video.data) > remote.MaxComputerFrameBytes {
		// One picture cannot travel in one protocol frame. Lower the bitrate
		// and retry as a new IDR; never send a truncated picture.
		c.closeEncoderLocked()
		c.forceKeyframe = true
		if c.encoderJPEG {
			// The JPEG encoder already shrank what it could. Drop this
			// picture rather than re-encoding the same oversized one forever.
			c.dirty = false
			return remote.ComputerFrame{}, false
		}
		c.bitrate = max(profile.minBitrate, c.bitrate*3/4)
		return remote.ComputerFrame{}, false
	}

	c.seq++
	c.dirty = false
	c.forceKeyframe = false
	return remote.ComputerFrame{
		Seq:       c.seq,
		Width:     video.width,
		Height:    video.height,
		AtMS:      time.Now().UnixMilli(),
		MediaType: video.mediaType,
		Keyframe:  video.keyframe,
		Data:      video.data,
	}, true
}

// ComputerClick implements remote.ComputerBackend: the marker moves to the
// clicked point and the status sentence records it for the smoke test.
func (c *fixtureComputer) ComputerClick(x, y float64, button string, clicks int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.watching {
		return remote.ErrNoWindow
	}
	c.marker = &fixtureMarker{x: x, y: y}
	sentence := fmt.Sprintf("已点击 %.3f, %.3f", x, y)
	if button == "right" {
		sentence += "（右键）"
	}
	if clicks > 1 {
		sentence += fmt.Sprintf(" ×%d", clicks)
	}
	c.inputStatus = sentence
	c.dirty = true
	return nil
}

// ComputerScroll implements remote.ComputerBackend.
func (c *fixtureComputer) ComputerScroll(x, y, dx, dy float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.watching {
		return remote.ErrNoWindow
	}
	c.marker = &fixtureMarker{x: x, y: y}
	c.inputStatus = fmt.Sprintf("滚动 %.3f, %.3f", dx, dy)
	c.dirty = true
	return nil
}

// ComputerType implements remote.ComputerBackend.
func (c *fixtureComputer) ComputerType(text string, enter bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.watching {
		return remote.ErrNoWindow
	}
	sentence := fmt.Sprintf("输入 %d 字", utf8.RuneCountInString(text))
	if enter {
		sentence += " 并回车"
	}
	c.inputStatus = sentence
	c.dirty = true
	return nil
}

// ComputerKeys implements remote.ComputerBackend.
func (c *fixtureComputer) ComputerKeys(keys []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.watching {
		return remote.ErrNoWindow
	}
	c.inputStatus = "按键 " + strings.Join(keys, ", ")
	c.dirty = true
	return nil
}

// encodeLocked wraps encoder lifetime and the JPEG fallback. A VideoToolbox
// failure is retried once on JPEG in the same call, so one bad session does
// not stall the stream for a watch.
func (c *fixtureComputer) encodeLocked(frame computer.Frame, profile fixtureComputerProfile) (fixtureVideo, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		encoder := c.ensureEncoderLocked(frame.W, frame.H, profile)
		if encoder == nil {
			return fixtureVideo{}, errFixtureEncoderUnavailable
		}
		if c.forceKeyframe {
			encoder.ForceKeyframe()
		}
		video, err := encoder.Encode(frame)
		if err == nil {
			return video, nil
		}
		lastErr = err
		c.closeEncoderLocked()
		if c.encoderJPEG {
			break
		}
		// The next attempt must be the fallback, but the picture should
		// still be a complete one.
		c.jpegFallback = true
		c.forceKeyframe = true
	}
	return fixtureVideo{}, lastErr
}

// ensureEncoderLocked creates an encoder that matches the picture size and
// profile, or returns the existing one.
func (c *fixtureComputer) ensureEncoderLocked(width, height int, profile fixtureComputerProfile) fixtureVideoEncoder {
	wantJPEG := c.jpegForced || c.jpegFallback
	if c.encoder != nil && c.encoderW == width && c.encoderH == height &&
		c.encoderJPEG == wantJPEG && c.encoderName == profile.name {
		return c.encoder
	}
	c.closeEncoderLocked()
	if c.encoderName != profile.name {
		c.bitrate = profile.startBitrate
	}
	c.encoderName = profile.name
	c.encoderW, c.encoderH = width, height

	if !wantJPEG {
		encoder, err := newFixtureNativeEncoder(fixtureEncoderConfig{
			width: width, height: height, fps: profile.fps, bitrate: c.bitrate,
		})
		if err == nil {
			c.encoder = encoder
			c.encoderJPEG = false
			return encoder
		}
		c.jpegFallback = true
	}
	c.encoder = newFixtureJPEGEncoder(profile.quality)
	c.encoderJPEG = true
	return c.encoder
}

func (c *fixtureComputer) closeEncoderLocked() {
	if c.encoder != nil {
		c.encoder.Close()
	}
	c.encoder = nil
	c.encoderJPEG = false
	c.encoderW, c.encoderH = 0, 0
}

// stateLocked builds the state the phone shows. The status sentence carries
// the fixture's input evidence and the JPEG fallback notice.
func (c *fixtureComputer) stateLocked() remote.ComputerStateResult {
	state := remote.ComputerStateResult{
		Mirrored:    c.watching,
		Permissions: fixtureComputerPermissions(),
		Status:      c.statusLocked(),
	}
	if c.watching {
		if window, ok := fixtureWindowByID(c.windowID); ok {
			state.Window = &window
		}
	}
	return state
}

func (c *fixtureComputer) statusLocked() string {
	if !c.watching {
		return "没有镜像窗口"
	}
	window, _ := fixtureWindowByID(c.windowID)
	text := "正在镜像 " + window.Owner + " · " + window.Name
	if c.inputStatus != "" {
		text += "；" + c.inputStatus
	}
	if c.jpegForced || c.jpegFallback {
		text += "；画面降级：JPEG"
	}
	return text
}

func fixtureComputerPermissions() remote.ComputerPermissions {
	return remote.ComputerPermissions{ScreenCapture: true, Accessibility: true, PostEvent: true}
}

func fixtureWindowByID(id uint32) (remote.ComputerWindow, bool) {
	for _, window := range fixtureWindows {
		if window.ID == id {
			return window, true
		}
	}
	return remote.ComputerWindow{}, false
}

// fixtureComputerPicture paints a recognizable NV12 test picture: a title
// bar, three content cards, a moving packet marker and the last click.
func fixtureComputerPicture(windowID uint32, marker *fixtureMarker, seq uint64) computer.Frame {
	w, h := fixtureComputerWidth, fixtureComputerHeight
	cw, ch := (w+1)/2, (h+1)/2
	frame := computer.Frame{
		Y:        make([]byte, w*h),
		UV:       make([]byte, 2*cw*ch),
		YStride:  w,
		UVStride: 2 * cw,
		W:        w,
		H:        h,
		Seq:      seq,
	}
	for i := range frame.UV {
		frame.UV[i] = 128
	}

	accent := fixtureRGB{0x2f, 0x81, 0xf7}
	secondary := fixtureRGB{0x2e, 0xa0, 0x43}
	if windowID == fixtureComputerWindowB {
		accent = fixtureRGB{0xf5, 0x9e, 0x0b}
		secondary = fixtureRGB{0xa3, 0x71, 0xf7}
	}
	background := fixtureRGB{0x12, 0x16, 0x1e}
	card := fixtureRGB{0x1e, 0x25, 0x33}
	line := fixtureRGB{0x2c, 0x36, 0x48}
	text := fixtureRGB{0xd7, 0xdf, 0xea}
	muted := fixtureRGB{0x8a, 0x96, 0xa8}

	fillFixtureRect(&frame, 0, 0, w, h, background)
	fillFixtureRect(&frame, 0, 0, w, 64, accent)
	fillFixtureRect(&frame, 24, 20, 26, 26, text)
	fillFixtureRect(&frame, 64, 22, 220, 12, text)
	fillFixtureRect(&frame, 64, 42, 132, 7, muted)

	// Left card: a heading and three text lines.
	fillFixtureRect(&frame, 40, 104, 382, 212, card)
	fillFixtureRect(&frame, 40, 104, 382, 6, secondary)
	fillFixtureRect(&frame, 64, 132, 180, 12, text)
	for i := 0; i < 3; i++ {
		fillFixtureRect(&frame, 64, 170+i*36, 300-i*44, 8, line)
	}
	// Right card: a small two-column list.
	fillFixtureRect(&frame, 448, 104, 412, 212, card)
	fillFixtureRect(&frame, 448, 104, 412, 6, accent)
	fillFixtureRect(&frame, 472, 132, 140, 12, text)
	for i := 0; i < 4; i++ {
		fillFixtureRect(&frame, 472, 170+i*30, 96, 8, muted)
		fillFixtureRect(&frame, 584, 170+i*30, 232-i*20, 8, line)
	}
	// Wide card: three bars of different lengths.
	fillFixtureRect(&frame, 40, 344, 820, 190, card)
	fillFixtureRect(&frame, 40, 344, 820, 6, secondary)
	fillFixtureRect(&frame, 64, 372, 240, 12, text)
	for i := 0; i < 3; i++ {
		fillFixtureRect(&frame, 64, 410+i*34, 240+i*180, 10, line)
	}

	// Status bar and the moving packet: each new seq is visibly different,
	// which makes a decoded video stream obvious on the phone.
	fillFixtureRect(&frame, 0, 552, w, 48, card)
	fillFixtureRect(&frame, 24, 570, 10, 10, secondary)
	fillFixtureRect(&frame, 44, 572, 180, 7, muted)
	packetX := 120 + int(seq*53)%(w-240)
	fillFixtureRect(&frame, packetX, 568, 64, 14, accent)

	if marker != nil {
		cx := int(marker.x*float64(w) + 0.5)
		cy := int(marker.y*float64(h) + 0.5)
		cx = min(max(cx, 16), w-16)
		cy = min(max(cy, 16), h-16)
		fillFixtureRect(&frame, cx-16, cy-2, 32, 4, text)
		fillFixtureRect(&frame, cx-2, cy-16, 4, 32, text)
		fillFixtureRect(&frame, cx-5, cy-5, 10, 10, fixtureRGB{0xff, 0x6b, 0x4a})
	}
	return frame
}

// fixtureRGB is one painting color.
type fixtureRGB struct {
	r, g, b byte
}

// fillFixtureRect paints a rectangle in BT.709 video-range NV12. Chroma is
// written only for 2×2 blocks fully inside the rectangle, so a rectangle's
// color is exact where it matters and edges blend by at most one sample.
func fillFixtureRect(frame *computer.Frame, x, y, w, h int, c fixtureRGB) {
	x0, y0 := max(0, x), max(0, y)
	x1, y1 := min(frame.W, x+w), min(frame.H, y+h)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	luma, cb, cr := fixtureYUV(c)
	for py := y0; py < y1; py++ {
		row := frame.Y[py*frame.YStride:]
		for px := x0; px < x1; px++ {
			row[px] = luma
		}
	}
	cw, ch := (frame.W+1)/2, (frame.H+1)/2
	for cy := 0; cy < ch; cy++ {
		py0, py1 := 2*cy, min(2*cy+2, frame.H)
		if py0 < y0 || py1 > y1 {
			continue
		}
		for cx := 0; cx < cw; cx++ {
			px0, px1 := 2*cx, min(2*cx+2, frame.W)
			if px0 < x0 || px1 > x1 {
				continue
			}
			offset := cy*frame.UVStride + 2*cx
			frame.UV[offset] = cb
			frame.UV[offset+1] = cr
		}
	}
}

// fixtureYUV converts one RGB color to BT.709 video-range Y, Cb and Cr.
func fixtureYUV(c fixtureRGB) (byte, byte, byte) {
	r, g, b := float64(c.r), float64(c.g), float64(c.b)
	luma := 0.2126*r + 0.7152*g + 0.0722*b
	y := 16 + luma*219/255
	cb := 128 + (b-luma)*224/255/1.8556
	cr := 128 + (r-luma)*224/255/1.5748
	return fixtureClamp8(y), fixtureClamp8(cb), fixtureClamp8(cr)
}

func fixtureClamp8(v float64) byte {
	return byte(min(max(v, 0), 255) + 0.5)
}

// fixtureJPEGEncoder is the fallback: every picture is independently
// decodable. keyframe stays false because the flag only describes H.264; it
// lowers quality and then shrinks until the picture fits one protocol frame.
type fixtureJPEGEncoder struct {
	quality int
}

func newFixtureJPEGEncoder(quality int) *fixtureJPEGEncoder {
	if quality <= 0 {
		quality = 60
	}
	return &fixtureJPEGEncoder{quality: quality}
}

func (e *fixtureJPEGEncoder) ForceKeyframe() {}
func (e *fixtureJPEGEncoder) Close()         {}

func (e *fixtureJPEGEncoder) Encode(frame computer.Frame) (fixtureVideo, error) {
	source := frame
	width, height := source.W, source.H
	quality := e.quality
	shrinks := 0
	for attempt := 0; attempt < 6; attempt++ {
		rgba := source.RGBA()
		if rgba == nil {
			return fixtureVideo{}, errors.New("fixture: malformed NV12 frame")
		}
		picture := &image.RGBA{
			Pix: rgba, Stride: 4 * source.W,
			Rect: image.Rect(0, 0, source.W, source.H),
		}
		var buffer bytes.Buffer
		if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: quality}); err != nil {
			return fixtureVideo{}, err
		}
		if buffer.Len() <= remote.MaxComputerFrameBytes {
			return fixtureVideo{
				data:      buffer.Bytes(),
				keyframe:  false,
				mediaType: remote.ComputerMediaJPEG,
				width:     width,
				height:    height,
			}, nil
		}
		if quality > 20 {
			quality -= 15
			continue
		}
		if shrinks >= 3 {
			break
		}
		shrinks++
		nextWidth := max(2, source.W*85/100) &^ 1
		nextHeight := max(2, source.H*85/100) &^ 1
		scaled := source.Scaled(nextWidth, nextHeight)
		if scaled.W <= 0 || scaled.H <= 0 {
			break
		}
		source = scaled
		width, height = scaled.W, scaled.H
		quality = e.quality
	}
	return fixtureVideo{}, fmt.Errorf("fixture: JPEG frame exceeds %d bytes", remote.MaxComputerFrameBytes)
}

// ---------------------------------------------------------------------------
// remote.ComputerBackend forwarding on the fixture backend

func (b *fixtureBackend) ComputerWindows() (remote.ComputerWindowsResult, error) {
	return b.computer.ComputerWindows()
}

func (b *fixtureBackend) ComputerWatch(windowID uint32, profile string) (remote.ComputerStateResult, error) {
	return b.computer.ComputerWatch(windowID, profile)
}

func (b *fixtureBackend) ComputerUnwatch() { b.computer.ComputerUnwatch() }

func (b *fixtureBackend) ComputerState() remote.ComputerStateResult {
	return b.computer.ComputerState()
}

func (b *fixtureBackend) ComputerFrame() (remote.ComputerFrame, bool) {
	return b.computer.ComputerFrame()
}

func (b *fixtureBackend) ComputerClick(x, y float64, button string, clicks int) error {
	return b.computer.ComputerClick(x, y, button, clicks)
}

func (b *fixtureBackend) ComputerScroll(x, y, dx, dy float64) error {
	return b.computer.ComputerScroll(x, y, dx, dy)
}

func (b *fixtureBackend) ComputerType(text string, enter bool) error {
	return b.computer.ComputerType(text, enter)
}

func (b *fixtureBackend) ComputerKeys(keys []string) error {
	return b.computer.ComputerKeys(keys)
}
