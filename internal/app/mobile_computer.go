package app

// The phone's computer view shares the desktop's one computer.Manager: the
// same capture, the same mirrored window and the same input path. This file
// projects that state onto the remote protocol and runs the encoder that
// turns the manager's NV12 frames into the phone's frame stream.
//
// The encoder deliberately has no latest-wins slot. It encodes one frame,
// publishes it to a single pending slot and blocks until the server takes it
// (ComputerFrame). When a send queue backs up, the server stops taking
// frames, so the encode goroutine stalls on its own before touching the next
// picture. An encoded frame is therefore never overwritten, which matters
// for H.264 where dropping a P-frame breaks every frame that references it.

import (
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"sync"
	"sync/atomic"
	"time"

	"jijm/internal/computer"
	"jijm/internal/remote"
)

// var _ keeps the App's computer surface honest at compile time.
var _ remote.ComputerBackend = (*App)(nil)

const (
	// computerActiveWindow is how long after an input the encoder runs at
	// the profile's active rate. The person is watching the result then, so
	// the picture should keep up; afterwards it drops back to the idle rate.
	computerActiveWindow = 1200 * time.Millisecond

	// computerCongestionWait is how long publish may wait for the sender
	// before the encoder treats the interval as backpressure and lowers its
	// bitrate. A normal server tick takes frames within 100 ms.
	computerCongestionWait = 500 * time.Millisecond
	// computerBitratePeriod is how often the encoder adjusts the bitrate:
	// three quarters on backpressure, fifteen percent up otherwise.
	computerBitratePeriod = 2 * time.Second
)

// mobileComputerMaxWidth is the widest picture the phone's encoder takes.
// The capture can now be up to computer.MaxCaptureWidth (2560) wide, but the
// phone stream keeps its old ceiling: encoding a wider picture would multiply
// H.264 memory copies and bandwidth without a visible gain on a phone.
const mobileComputerMaxWidth = 1280

// mobileComputerProfile maps a protocol profile to picture width, frame
// cadence and bitrate range. Widths are targets, never upscales, and never
// exceed mobileComputerMaxWidth.
type mobileComputerProfile struct {
	name           string
	width          int
	fps            int
	idleInterval   time.Duration
	activeInterval time.Duration
	minBitrate     int
	startBitrate   int
	maxBitrate     int
	jpegQuality    int
}

var mobileComputerProfiles = map[string]mobileComputerProfile{
	"auto": {
		name: "auto", width: 1000, fps: 8,
		idleInterval: 250 * time.Millisecond, activeInterval: 120 * time.Millisecond,
		minBitrate: 450_000, startBitrate: 600_000, maxBitrate: 1_500_000,
		jpegQuality: 60,
	},
	"sharp": {
		name: "sharp", width: 1280, fps: 8,
		idleInterval: 200 * time.Millisecond, activeInterval: 125 * time.Millisecond,
		minBitrate: 700_000, startBitrate: 1_200_000, maxBitrate: 2_000_000,
		jpegQuality: 75,
	},
	"saver": {
		name: "saver", width: 720, fps: 4,
		idleInterval: 500 * time.Millisecond, activeInterval: 250 * time.Millisecond,
		minBitrate: 450_000, startBitrate: 450_000, maxBitrate: 800_000,
		jpegQuality: 45,
	},
}

// mobileProfile returns the named profile, defaulting to auto. The server
// rejects unknown names; this keeps direct callers safe.
func mobileProfile(name string) mobileComputerProfile {
	if profile, ok := mobileComputerProfiles[name]; ok {
		return profile
	}
	return mobileComputerProfiles["auto"]
}

// encodedComputerFrame is one encoded picture waiting for the server. taken
// carries the sender's credit: the encode goroutine waits on it after
// publishing, so it never encodes over a frame that has not been consumed.
type encodedComputerFrame struct {
	seq       uint64
	width     int
	height    int
	atMS      int64
	mediaType string
	keyframe  bool
	data      []byte
	gen       uint64
	taken     chan struct{}
}

// mobileEncodedVideo is one encoder output. width and height may differ from
// the input after a fallback encoder shrinks a picture to fit the budget.
type mobileEncodedVideo struct {
	data      []byte
	mediaType string
	keyframe  bool
	width     int
	height    int
}

// mobileVideoEncoder is the platform encoder seam. H.264 is the primary
// implementation; the JPEG encoder is both the fallback and the test double
// that runs anywhere.
type mobileVideoEncoder interface {
	Encode(computer.Frame) (mobileEncodedVideo, error)
	SetBitrate(bitsPerSecond int)
	ForceKeyframe()
	Close()
}

// mobileEncoderConfig is what an encoder needs to know at creation.
type mobileEncoderConfig struct {
	width, height int
	fps           int
	bitrate       int
	profile       mobileComputerProfile
}

var errMobileVideoEncoderUnavailable = errors.New("computer: no video encoder")

// newMobileVideoEncoder is replaced on darwin by the VideoToolbox factory.
// Everywhere else, or when it fails, the mobile stream uses JPEG.
var newMobileVideoEncoder = func(mobileEncoderConfig) (mobileVideoEncoder, error) {
	return nil, errMobileVideoEncoderUnavailable
}

// mobileComputer is the encoder's lifetime and the pending frame handoff.
// Its zero value is ready; watch starts it and unwatch stops it. Code outside
// this file touches it only through App's ComputerBackend methods.
type mobileComputer struct {
	mu       sync.Mutex
	watching int
	profile  string
	manager  *computer.Manager
	gen      uint64
	stop     chan struct{}
	kick     chan struct{}
	force    bool

	pending   atomic.Pointer[encodedComputerFrame]
	seq       atomic.Uint64
	lastInput atomic.Int64
	// jpegMode is true while the running encoder is the JPEG fallback. The
	// run goroutine owns the value; ComputerState only reads it to append the
	// degradation notice the phone shows.
	jpegMode atomic.Bool

	// newEncoder is a test seam. Production uses newMobileVideoEncoder.
	newEncoder func(mobileEncoderConfig) (mobileVideoEncoder, error)
}

// watch starts the encoder, or retunes the running one. Every call forces a
// keyframe: a new watcher, a reconnect and a repeated watch all need an IDR
// before they can decode anything.
func (m *mobileComputer) watch(manager *computer.Manager, profile string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.manager = manager
	m.profile = profile
	m.watching = 1
	m.force = true
	if m.kick == nil {
		m.kick = make(chan struct{}, 1)
	}
	if m.stop != nil {
		m.signalLocked()
		return
	}
	m.gen++
	m.stop = make(chan struct{})
	// A fresh session starts on H.264 until the encoder says otherwise; the
	// fallback flag belongs to the run goroutine and is set when it creates
	// a JPEG encoder.
	m.jpegMode.Store(false)
	go m.run(m.gen, m.stop, manager)
	m.signalLocked()
}

// unwatch stops the encoder and returns the generation it left behind. The
// last published frame is dropped so a later watch cannot start on a stale
// picture. Returning the generation closes the race where a new watch starts
// between unwatch and ComputerUnwatch's UI work: the caller compares this
// token instead of reading a value a newer watch may already own.
func (m *mobileComputer) unwatch() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.watching == 0 && m.stop == nil {
		return m.gen
	}
	m.watching = 0
	if m.stop != nil {
		close(m.stop)
		m.stop = nil
	}
	m.gen++
	m.pending.Store(nil)
	return m.gen
}

// stop ends the encoder when the app exits.
func (m *mobileComputer) stopStream() {
	m.unwatch()
}

// generation identifies the current watch session. ComputerUnwatch's UI
// work is skipped when a newer watch already started.
func (m *mobileComputer) generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gen
}

// noteInput marks that a person just acted, which raises the frame rate
// briefly and nudges the encoder to look for a new picture immediately.
func (m *mobileComputer) noteInput() {
	m.lastInput.Store(time.Now().UnixNano())
	m.kickNow()
}

func (m *mobileComputer) kickNow() {
	m.mu.Lock()
	channel := m.kick
	m.mu.Unlock()
	if channel == nil {
		return
	}
	select {
	case channel <- struct{}{}:
	default:
	}
}

func (m *mobileComputer) signalLocked() {
	if m.kick == nil {
		return
	}
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

func (m *mobileComputer) currentProfile() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.profile == "" {
		return "auto"
	}
	return m.profile
}

func (m *mobileComputer) active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.watching > 0
}

// take hands the pending frame to the server and returns the encoder's
// credit. It is the consumption point of the backpressure contract.
func (m *mobileComputer) take() (*encodedComputerFrame, bool) {
	frame := m.pending.Swap(nil)
	if frame == nil {
		return nil, false
	}
	m.mu.Lock()
	current := m.gen
	m.mu.Unlock()
	if frame.gen != current {
		return nil, false
	}
	select {
	case frame.taken <- struct{}{}:
	default:
	}
	return frame, true
}

// publish stores one encoded frame and waits until the sender takes it (or
// the watch ends). Only one frame can be pending, so an encoded picture is
// never overwritten.
func (m *mobileComputer) publish(gen uint64, stop <-chan struct{}, frame *encodedComputerFrame) bool {
	m.mu.Lock()
	if gen != m.gen {
		m.mu.Unlock()
		return false
	}
	m.pending.Store(frame)
	m.mu.Unlock()
	select {
	case <-frame.taken:
		return true
	case <-stop:
		m.mu.Lock()
		if gen == m.gen {
			m.pending.CompareAndSwap(frame, nil)
		}
		m.mu.Unlock()
		return false
	}
}

// run is the encode loop. It is the only writer of its encoder, so profile
// and window changes are handled here without locking the manager.
func (m *mobileComputer) run(gen uint64, stop chan struct{}, manager *computer.Manager) {
	var (
		encoder        mobileVideoEncoder
		encoderJPEG    bool
		encoderWidth   int
		encoderHeight  int
		encoderProfile string
		activeName     string
		activeWindow   uint32
		lastCRC        uint32
		haveCRC        bool
		lastEncode     time.Time
		bitrate        int
		lastBitrate    = time.Now()
		congested      bool
		encodedInSpan  int
		failures       int
		useJPEG        bool
	)
	defer func() {
		if encoder != nil {
			encoder.Close()
		}
	}()

	for {
		profile := mobileProfile(m.currentProfile())
		interval := profile.idleInterval
		if last := m.lastInput.Load(); last != 0 && time.Since(time.Unix(0, last)) < computerActiveWindow {
			interval = profile.activeInterval
		}
		delay := time.Duration(0)
		if !lastEncode.IsZero() {
			delay = interval - time.Since(lastEncode)
		}
		if !waitComputerTick(stop, m.tickChannel(), delay) {
			return
		}

		frame, ok := manager.LatestFrame()
		if !ok {
			lastEncode = time.Now()
			continue
		}

		m.mu.Lock()
		force := m.force
		m.force = false
		m.mu.Unlock()
		windowID := uint32(0)
		if window, ok := manager.Window(); ok {
			windowID = window.ID
		}
		profileChanged := profile.name != activeName
		if windowID != activeWindow || profileChanged {
			force = true
			activeWindow = windowID
		}
		if profileChanged {
			bitrate = profile.startBitrate
			congested = false
			encodedInSpan = 0
		}
		activeName = profile.name

		crc := computerFrameCRC(frame)
		if !force && haveCRC && crc == lastCRC {
			// Nothing changed: do not spend a bit on an identical picture.
			// A forced frame still goes out so a profile change is visible
			// even over a still window.
			lastEncode = time.Now()
			continue
		}
		lastCRC, haveCRC = crc, true

		// The desktop capture may be much wider than the phone needs. Scale
		// it down here, once, so the encoder and the wire keep their old
		// size and byte budget.
		targetWidth := min(profile.width, mobileComputerMaxWidth, frame.W)
		if targetWidth < 2 {
			lastEncode = time.Now()
			continue
		}
		targetHeight := frame.H * targetWidth / frame.W
		scaled := frame.Scaled(targetWidth, targetHeight)
		if scaled.W <= 0 || scaled.H <= 0 {
			lastEncode = time.Now()
			continue
		}

		if encoder == nil || encoderWidth != scaled.W || encoderHeight != scaled.H ||
			encoderJPEG != useJPEG || profile.name != encoderProfile {
			if encoder != nil {
				encoder.Close()
				encoder = nil
			}
			encoder, encoderJPEG = m.createEncoder(scaled.W, scaled.H, profile, bitrate, useJPEG)
			encoderWidth, encoderHeight = scaled.W, scaled.H
			encoderProfile = profile.name
			force = true
		}

		started := time.Now()
		if force {
			encoder.ForceKeyframe()
		}
		output, err := encoder.Encode(scaled)
		lastEncode = time.Now()
		if err != nil {
			encoder.Close()
			encoder = nil
			failures++
			if failures >= 2 && !encoderJPEG {
				useJPEG = true
			}
			m.mu.Lock()
			m.force = true
			m.mu.Unlock()
			continue
		}
		failures = 0
		if len(output.data) > remote.MaxComputerFrameBytes {
			// This picture cannot travel as one frame. Restart with a
			// smaller bitrate and force an IDR; never send a truncated one.
			encoder.Close()
			encoder = nil
			bitrate = max(profile.minBitrate, bitrate*3/4)
			m.mu.Lock()
			m.force = true
			m.mu.Unlock()
			continue
		}

		encoded := &encodedComputerFrame{
			seq:       m.seq.Add(1),
			width:     output.width,
			height:    output.height,
			atMS:      time.Now().UnixMilli(),
			mediaType: output.mediaType,
			keyframe:  output.keyframe,
			data:      output.data,
			gen:       gen,
			taken:     make(chan struct{}, 1),
		}
		if !m.publish(gen, stop, encoded) {
			return
		}
		if waited := time.Since(started); waited > computerCongestionWait {
			congested = true
		}
		encodedInSpan++

		if time.Since(lastBitrate) >= computerBitratePeriod && encodedInSpan > 0 {
			switch {
			case congested:
				bitrate = max(profile.minBitrate, bitrate*3/4)
			default:
				bitrate = min(profile.maxBitrate, bitrate*115/100)
			}
			bitrate = min(max(bitrate, profile.minBitrate), profile.maxBitrate)
			encoder.SetBitrate(bitrate)
			congested = false
			encodedInSpan = 0
			lastBitrate = time.Now()
		}
	}
}

// tickChannel returns the loop's wake-up channel without racing watch.
func (m *mobileComputer) tickChannel() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kick
}

// createEncoder prefers VideoToolbox and falls back to JPEG. The returned
// bool says the encoder is the JPEG fallback, which the loop uses to keep a
// profile and window change from silently restarting H.264 after two
// failures.
func (m *mobileComputer) createEncoder(width, height int, profile mobileComputerProfile, bitrate int, useJPEG bool) (mobileVideoEncoder, bool) {
	config := mobileEncoderConfig{
		width: width, height: height, fps: profile.fps,
		bitrate: bitrate, profile: profile,
	}
	if !useJPEG {
		factory := newMobileVideoEncoder
		if m.newEncoder != nil {
			factory = m.newEncoder
		}
		if encoder, err := factory(config); err == nil {
			encoder.ForceKeyframe()
			m.jpegMode.Store(false)
			return encoder, false
		}
	}
	m.jpegMode.Store(true)
	return newJPEGVideoEncoder(config), true
}

// degraded reports whether the phone is receiving JPEG fallback pictures, so
// the status sentence can say so. It is safe from the UI thread.
func (m *mobileComputer) degraded() bool {
	return m.jpegMode.Load()
}

// waitComputerTick sleeps until delay or a kick. It reports false when the
// watch stopped.
func waitComputerTick(stop <-chan struct{}, kick <-chan struct{}, delay time.Duration) bool {
	if delay <= 0 {
		select {
		case <-stop:
			return false
		case <-kick:
			return true
		default:
			return true
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-stop:
		return false
	case <-kick:
		return true
	case <-timer.C:
		return true
	}
}

// computerFrameCRC hashes the visible luma rows. Chroma follows luma closely
// enough for change detection, and the phone only needs to be spared
// identical pictures.
func computerFrameCRC(frame computer.Frame) uint32 {
	if frame.W <= 0 || frame.H <= 0 || frame.YStride < frame.W ||
		int64(frame.YStride)*int64(frame.H-1)+int64(frame.W) > int64(len(frame.Y)) {
		return 0
	}
	hash := crc32.NewIEEE()
	for y := 0; y < frame.H; y++ {
		start := y * frame.YStride
		hash.Write(frame.Y[start : start+frame.W])
	}
	return hash.Sum32()
}

// jpegVideoEncoder is the fallback and the test encoder: it re-encodes the
// NV12 picture as JPEG, shrinking or lowering quality until it fits one
// protocol frame. keyframe stays false: the flag only describes H.264, and a
// JPEG is a complete picture regardless.
type jpegVideoEncoder struct {
	quality int
}

func newJPEGVideoEncoder(config mobileEncoderConfig) mobileVideoEncoder {
	quality := config.profile.jpegQuality
	if quality <= 0 {
		quality = 60
	}
	return &jpegVideoEncoder{quality: quality}
}

func (e *jpegVideoEncoder) ForceKeyframe() {}
func (e *jpegVideoEncoder) SetBitrate(int) {}
func (e *jpegVideoEncoder) Close()         {}

func (e *jpegVideoEncoder) Encode(frame computer.Frame) (mobileEncodedVideo, error) {
	source := frame
	width, height := source.W, source.H
	quality := e.quality
	shrinks := 0
	// Six attempts cover lowering the quality to its floor and, if a
	// detailed picture still will not fit, three 15% shrinks.
	for attempt := 0; attempt < 6; attempt++ {
		rgba := source.RGBA()
		if rgba == nil {
			return mobileEncodedVideo{}, errors.New("computer: malformed NV12 frame")
		}
		picture := &image.RGBA{
			Pix: rgba, Stride: 4 * source.W,
			Rect: image.Rect(0, 0, source.W, source.H),
		}
		var buffer bytes.Buffer
		if err := jpeg.Encode(&buffer, picture, &jpeg.Options{Quality: quality}); err != nil {
			return mobileEncodedVideo{}, err
		}
		if buffer.Len() <= remote.MaxComputerFrameBytes {
			return mobileEncodedVideo{
				data:      buffer.Bytes(),
				mediaType: remote.ComputerMediaJPEG,
				keyframe:  false,
				width:     width,
				height:    height,
			}, nil
		}
		// Lower the quality first; shrink only when the floor is reached.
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
	return mobileEncodedVideo{}, fmt.Errorf("computer: JPEG frame exceeds %d bytes", remote.MaxComputerFrameBytes)
}

// ---------------------------------------------------------------------------
// remote.ComputerBackend on App

// ComputerWindows lists the windows a phone may mirror, with the same quiet
// filtering the desktop picker uses.
func (a *App) ComputerWindows() (remote.ComputerWindowsResult, error) {
	manager := a.computerManager()
	windows, err := manager.List(a.computerContext())
	if err != nil {
		if errors.Is(err, computer.ErrUnavailable) {
			return remote.ComputerWindowsResult{}, remote.ErrUnsupported
		}
		return remote.ComputerWindowsResult{}, mapComputerError(err)
	}
	visible := computerVisibleWindows(windows)
	perms, status := manager.Status()
	result := remote.ComputerWindowsResult{
		Windows:     make([]remote.ComputerWindow, len(visible)),
		Permissions: remoteComputerPermissions(perms),
	}
	for i, window := range visible {
		result.Windows[i] = remoteComputerWindow(window)
	}
	mirrored, ok := manager.Window()
	result.Status = a.computerStatusForPhone(status, mirrored, ok, perms)
	if ok {
		window := remoteComputerWindow(mirrored)
		result.Mirrored = &window
	}
	return result, nil
}

// ComputerWatch reconciles the shared mirror with the phone's request. Every
// call is meaningful: a new window switches the capture, a new profile
// retunes the encoder and forces a fresh IDR, and a stopped desktop mirror
// starts again. It never opens the inspector or changes the selected tab.
func (a *App) ComputerWatch(windowID uint32, profile string) (remote.ComputerStateResult, error) {
	manager := a.computerManager()
	window, mirrored := manager.Window()
	owned := !mirrored || window.ID != windowID
	if owned {
		if err := manager.Mirror(a.computerContext(), windowID); err != nil {
			return remote.ComputerStateResult{}, mapComputerError(err)
		}
	}
	a.mobileComputer.watch(manager, mobileProfile(profile).name)
	a.postMobileWatchState(windowID, owned)
	return a.ComputerState(), nil
}

// ComputerUnwatch ends this phone's lease. The capture survives when the
// desktop is showing the same mirror; otherwise it is released so no
// unowned ScreenCaptureKit stream keeps running.
func (a *App) ComputerUnwatch() {
	generation := a.mobileComputer.unwatch()
	a.computerPostUI(func() {
		if a.mobileComputer.generation() != generation {
			// A newer watch took over; its UI state wins.
			return
		}
		p := &a.computer
		showing := a.computerPanelShowingMirror()
		p.mobileMirror = false
		if showing {
			return
		}
		p.mirrorReq++
		p.wantID = 0
		p.mirroring = false
		p.ownerChatID = ""
		p.mirrorErr = ""
		a.clearComputerPicture()
		if manager := a.computerManagerIfAny(); manager != nil {
			manager.ClearMirror()
		}
	})
}

// ComputerState is the cheap UI-thread projection Publish compares every
// tick. Watching is filled by the server per connection.
func (a *App) ComputerState() remote.ComputerStateResult {
	manager := a.computerManager()
	perms, status := manager.Status()
	window, mirrored := manager.Window()
	result := remote.ComputerStateResult{
		Mirrored:    mirrored,
		Permissions: remoteComputerPermissions(perms),
		Status:      a.computerStatusForPhone(status, window, mirrored, perms),
	}
	if mirrored {
		projected := remoteComputerWindow(window)
		result.Window = &projected
	}
	return result
}

// ComputerFrame takes the newest encoded frame. Taking it is what lets the
// encoder produce the next one.
func (a *App) ComputerFrame() (remote.ComputerFrame, bool) {
	frame, ok := a.mobileComputer.take()
	if !ok {
		return remote.ComputerFrame{}, false
	}
	return remote.ComputerFrame{
		Seq: frame.seq, Width: frame.width, Height: frame.height, AtMS: frame.atMS,
		MediaType: frame.mediaType, Keyframe: frame.keyframe, Data: frame.data,
	}, true
}

// ComputerClick clicks the normalized point of the shared mirror.
func (a *App) ComputerClick(x, y float64, button string, clicks int) error {
	defer a.mobileComputer.noteInput()
	return mapComputerError(a.computerManager().Click(a.computerContext(), x, y, button, clicks))
}

// ComputerScroll scrolls at the dragged point, which is what the phone's
// gesture means.
func (a *App) ComputerScroll(x, y, dx, dy float64) error {
	defer a.mobileComputer.noteInput()
	return mapComputerError(a.computerManager().ScrollAt(a.computerContext(), x, y, dx, dy))
}

// ComputerType types text into the shared mirror.
func (a *App) ComputerType(text string, enter bool) error {
	defer a.mobileComputer.noteInput()
	return mapComputerError(a.computerManager().Type(a.computerContext(), text, enter))
}

// ComputerKeys presses each named combination in order.
func (a *App) ComputerKeys(keys []string) error {
	defer a.mobileComputer.noteInput()
	manager := a.computerManager()
	for _, combo := range keys {
		code, mods, text, err := computer.ParseKeyCombo(combo)
		if err != nil {
			return err
		}
		if err := manager.Keys(a.computerContext(), code, mods, text); err != nil {
			return mapComputerError(err)
		}
	}
	return nil
}

// postMobileWatchState mirrors the phone's choice into the desktop panel's
// display state without opening it or moving focus.
func (a *App) postMobileWatchState(windowID uint32, owned bool) {
	a.computerPostUI(func() {
		p := &a.computer
		p.mobileMirror = true
		p.wantID = windowID
		p.mirroring = true
		p.mirrorErr = ""
		if owned {
			// The phone chose a new window; no chat owns it, so the next
			// desktop chat that opens the tab may claim it.
			p.ownerChatID = ""
			p.frameSeq, p.frameW, p.frameH = 0, 0, 0
			a.clearComputerPicture()
		}
	})
}

// computerStatusForPhone adds the desktop-owned degradation notice to the
// shared status sentence. The phone cannot know an encoder fell back from
// the state alone, and the smoke test checks this exact phrase.
func (a *App) computerStatusForPhone(status string, window computer.Window, mirrored bool, perms computer.Permissions) string {
	text := computerMobileStatus(status, window, mirrored, perms)
	if mirrored && a.mobileComputer.degraded() {
		text += "；画面降级：JPEG"
	}
	return text
}

// computerMobileStatus is the Chinese sentence the phone shows. The manager
// speaks in English diagnostics, so the common states are translated and
// anything else falls back to the manager's own text.
func computerMobileStatus(status string, window computer.Window, mirrored bool, perms computer.Permissions) string {
	if mirrored {
		return "正在镜像 " + computerWindowLabel(window)
	}
	if status == computer.ErrUnavailable.Error() {
		return "电脑控制不可用"
	}
	switch {
	case !perms.ScreenCapture:
		return "缺少屏幕录制权限"
	case !perms.Accessibility:
		return "缺少辅助功能权限"
	}
	if status == "" {
		return "没有镜像窗口"
	}
	return status
}

func remoteComputerPermissions(perms computer.Permissions) remote.ComputerPermissions {
	return remote.ComputerPermissions{
		ScreenCapture: perms.ScreenCapture,
		Accessibility: perms.Accessibility,
		PostEvent:     perms.PostEvent,
	}
}

func remoteComputerWindow(window computer.Window) remote.ComputerWindow {
	return remote.ComputerWindow{
		ID: window.ID, PID: window.PID, Owner: window.Owner, Name: window.Name,
		X: window.X, Y: window.Y, W: window.W, H: window.H, OnScreen: window.OnScreen,
	}
}

// mapComputerError translates the manager's sentinels into the protocol's
// error codes.
func mapComputerError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, computer.ErrNoWindow):
		return remote.ErrNoWindow
	case errors.Is(err, computer.ErrPermission):
		return remote.ErrPermission
	case errors.Is(err, computer.ErrUnknownWindow):
		return remote.ErrUnknownWindow
	case errors.Is(err, computer.ErrUnavailable):
		return remote.ErrUnsupported
	default:
		return err
	}
}
