package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"jijm/internal/screencast"
)

// ScreenCastBackend is provided by the Mac GUI process. Capability checks and
// capture run outside the UI thread.
type ScreenCastBackend interface {
	ScreenCastAvailable() bool
	CaptureScreen(context.Context, screencast.Config, func(context.Context, screencast.Frame) error) error
}

// screenCastPermissionBackend asks the host to trigger the macOS Screen
// Recording prompt when a client checks casting availability.
type screenCastPermissionBackend interface {
	RequestScreenCastPermission()
}

type screenCastSourceBackend interface {
	ScreenCastWindows(context.Context) ([]screencast.Window, error)
}

type screenCastAppsBackend interface {
	ScreenCastApps(context.Context) ([]screencast.App, error)
}

type screenCastControlBackend interface {
	CanControlScreen() bool
	NewScreenController(uint32) screencast.Controller
}

// screenCastControlPermissionBackend asks the host for Accessibility access
// when a client starts controlling the screen without it.
type screenCastControlPermissionBackend interface {
	RequestScreenControlPermission()
}

type screenCastVirtualBackend interface {
	NewVirtualDisplay(screencast.VirtualDisplaySpec) (screencast.VirtualDisplay, error)
	NewDisplayController(uint32) screencast.Controller
}

// screenCastStats counts one cast session's pacing outcomes for the log
// line written when the stream ends; it is the baseline record for how
// often the link could not keep up with the encoder.
type screenCastStats struct {
	written          atomic.Int64
	dropped          atomic.Int64
	keyframeRequests atomic.Int64
}

type ScreenCastHello = screenCastHello
type ScreenCastCapability = screenCastCapability
type ScreenCastFrameHeader = screenCastFrameHeader

type screenCastHello struct {
	WindowID uint32                         `json:"window_id"`
	Virtual  *screencast.VirtualDisplaySpec `json:"virtual,omitempty"`
	// Codec is the viewer's preferred video codec ("hevc"); empty means
	// H.264. Unknown values fall back to H.264.
	Codec string `json:"codec,omitempty"`
}

type screenCastCapability struct {
	Available      bool     `json:"available"`
	CanControl     bool     `json:"can_control"`
	VirtualDisplay bool     `json:"virtual_display,omitempty"`
	Codecs         []string `json:"codecs,omitempty"`
	Reason         string   `json:"reason,omitempty"`
}

type screenCastFrameHeader struct {
	Seq        uint64             `json:"seq"`
	Width      int                `json:"width"`
	Height     int                `json:"height"`
	AtMS       int64              `json:"at_ms"`
	MediaType  string             `json:"media_type"`
	Keyframe   bool               `json:"keyframe"`
	Region     *screencast.Region `json:"screen_region,omitempty"`
	Aspect     float64            `json:"screen_aspect,omitempty"`
	CanControl *bool              `json:"screen_can_control,omitempty"`
	CanType    *bool              `json:"screen_can_type,omitempty"`
}

// A real-time frame may wait this long for network backpressure to clear.
// Capture keeps only the latest raw frame while delivery is blocked, so a
// slow link lowers the frame rate instead of closing the stream.
const screenCastWriteTimeout = 8 * time.Second

var tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")

const (
	screenCastRequiresDirectConnection = "direct_connection_required"
	screenCastRequiresPermission       = "screen_recording_permission_required"
)

func (c *conn) allowsScreenCast() bool {
	if c.relayed {
		// The WSS relay has already completed the pairing handshake, so its
		// authenticated stream may carry screen video just like LAN,
		// Tailscale, loopback, or a direct private-network connection.
		return true
	}
	ip, err := netip.ParseAddr(c.remoteAddr)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || tailnetIPv4.Contains(ip)
}

func screenCastCapabilityFor(c *conn) *screenCastCapability {
	backend, ok := c.srv.backend.(ScreenCastBackend)
	if !ok {
		return nil
	}
	capability := &screenCastCapability{}
	if !c.allowsScreenCast() {
		capability.Reason = screenCastRequiresDirectConnection
		return capability
	}
	if !backend.ScreenCastAvailable() {
		if requester, ok := backend.(screenCastPermissionBackend); ok {
			requester.RequestScreenCastPermission()
		}
		capability.Reason = screenCastRequiresPermission
		return capability
	}
	capability.Available = true
	capability.Codecs = []string{"h264", "hevc"}
	if control, ok := backend.(screenCastControlBackend); ok {
		capability.CanControl = control.CanControlScreen()
	}
	if _, ok := backend.(screenCastVirtualBackend); ok {
		capability.VirtualDisplay = true
	}
	return capability
}

func (c *conn) serveScreenCast(params screenCastHello) {
	backend, ok := c.srv.backend.(ScreenCastBackend)
	if !c.allowsScreenCast() || !ok || !backend.ScreenCastAvailable() {
		if ok && c.allowsScreenCast() {
			if requester, ok := backend.(screenCastPermissionBackend); ok {
				requester.RequestScreenCastPermission()
			}
		}
		c.writeScreenCastStatus("当前连接或 Mac 录屏权限不允许投屏")
		return
	}
	if !c.acquireScreenCast() {
		c.writeScreenCastStatus("这台 Mac 正在投屏")
		return
	}
	defer c.srv.casting.CompareAndSwap(c, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	frameControl := &screencast.FrameControl{}
	stats := &screenCastStats{}
	castBitrate := 12_000_000
	if c.relayed {
		castBitrate = 2_000_000
	}
	pacer := newFramePacer(castBitrate)
	rateController := newScreenCastRateController(castBitrate)

	var windowID uint32
	var displayID uint32
	var controller screencast.Controller
	if params.Virtual != nil {
		vb, ok := backend.(screenCastVirtualBackend)
		if !ok || !params.Virtual.Valid() {
			c.writeScreenCastStatus("当前 Mac 不支持该虚拟桌面配置")
			return
		}
		vd, err := vb.NewVirtualDisplay(*params.Virtual)
		if err != nil {
			c.srv.logf("screen cast virtual display: %v", err)
			c.writeScreenCastStatus("无法创建 Mac 虚拟桌面")
			return
		}
		defer vd.Close()
		displayID = vd.DisplayID()
		controller = vb.NewDisplayController(displayID)
		controller = requestControlPermission(backend, controller)
	} else {
		windowID = params.WindowID
		if control, ok := backend.(screenCastControlBackend); ok {
			controller = control.NewScreenController(windowID)
		}
		controller = requestControlPermission(backend, controller)
	}
	viewports := make(chan screencast.Viewport, 1)
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		defer cancel()
		if controller != nil {
			defer controller.Close()
		}
		for {
			frame, err := readWireFrame(c.stream)
			if err != nil || len(frame) > 32<<10 {
				return
			}
			data, err := c.codec.Open(DirectionC2S, frame)
			if err != nil {
				return
			}
			var input screencast.Input
			if json.Unmarshal(data, &input) != nil || input.Action == "" {
				return
			}
			if input.Action == "viewport" {
				if input.Viewport != nil && input.Viewport.Valid() {
					// Only the latest viewport matters if the encoder is still
					// finishing a previous change.
					select {
					case <-viewports:
					default:
					}
					viewports <- *input.Viewport
				}
				continue
			}
			if input.Action == "keyframe" {
				// The viewer lost its decode reference; ask for a fresh
				// keyframe instead of waiting out the GOP interval.
				// FrameControl throttles repeats.
				stats.keyframeRequests.Add(1)
				frameControl.RequestKeyFrame()
				continue
			}
			if input.Action == "cast_stats" {
				report := screenCastStatsReport{
					Frames: input.ReceivedFrames, SeqGaps: input.SeqGaps,
					Freezes: input.Freezes, KeyframeRequests: input.KeyframeRequests,
					WindowMS: input.WindowMS,
				}
				report.clamp()
				before := rateController.currentBps()
				if bps, changed := rateController.apply(report); changed {
					pacer.setBitrate(bps)
					frameControl.SetBitrateBps(bps)
					c.srv.logf("screen cast bitrate %d -> %d (frames=%d gaps=%d freezes=%d keyframes=%d)",
						before, bps, report.Frames, report.SeqGaps, report.Freezes, report.KeyframeRequests)
				}
				continue
			}
			if controller != nil {
				if input.Action == "release" {
					controller.Close()
				} else if err := controller.Send(input); err != nil {
					c.srv.logf("screen cast input: %v", err)
				}
			}
		}
	}()
	defer func() {
		_ = c.stream.SetReadDeadline(time.Now())
		<-inputDone
	}()

	var seq uint64
	config := screencast.Config{WindowID: windowID, DisplayID: displayID, Control: frameControl}
	if c.relayed {
		config.FPS = 30
		config.MaxWidth = 1920
	} else {
		// Direct LAN links carry 2K-class 60 fps. The encoder budget is
		// scaled down for a cropped viewport in native capture.
		config.FPS = 60
		config.MaxWidth = 2560
	}
	config.Bitrate = castBitrate
	if params.Codec == "hevc" {
		config.Codec = "hevc"
	}
	defer func() {
		c.srv.logf("screen cast paced: written=%d dropped=%d keyframe_requests=%d final_bitrate=%d relayed=%v",
			stats.written.Load(), stats.dropped.Load(), stats.keyframeRequests.Load(),
			rateController.currentBps(), c.relayed)
	}()
	for ctx.Err() == nil {
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan screenCaptureResult, 1)
		go c.captureScreenCast(runCtx, backend, controller, config, &seq, pacer, frameControl, stats, done)
		select {
		case next := <-viewports:
			for config.Viewport != nil && next == *config.Viewport {
				select {
				case next = <-viewports:
				case result := <-done:
					stop()
					c.screenCastEnded(ctx, result)
					return
				case <-ctx.Done():
					stop()
					<-done
					return
				}
			}
			stop()
			if result := <-done; result.writeFailed {
				c.screenCastEnded(ctx, result)
				return
			}
			config.Viewport = &next
		case result := <-done:
			stop()
			if config.Viewport != nil && !result.wroteFrame && !result.writeFailed && ctx.Err() == nil {
				// If this Mac rejects a capture configuration, keep the
				// original stream and let the phone zoom locally.
				c.srv.logf("screen cast viewport fallback: %v", result.err)
				config.Viewport = nil
				continue
			}
			c.screenCastEnded(ctx, result)
			return
		case <-ctx.Done():
			stop()
			<-done
			return
		}
	}
}

type screenCaptureResult struct {
	err         error
	wroteFrame  bool
	writeFailed bool
}

func (c *conn) captureScreenCast(ctx context.Context, backend ScreenCastBackend, controller screencast.Controller,
	config screencast.Config, seq *uint64, pacer *framePacer, frameControl *screencast.FrameControl,
	stats *screenCastStats, done chan<- screenCaptureResult) {
	result := screenCaptureResult{}
	result.err = backend.CaptureScreen(ctx, config, func(ctx context.Context, frame screencast.Frame) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		*seq++
		canControl := controller != nil
		canType := canControl
		if keys, ok := controller.(interface{ KeyboardAvailable() bool }); ok && frame.Keyframe {
			canType = keys.KeyboardAvailable()
		}
		// Pace before timestamping: AtMS becomes the viewer's PTS, so it
		// should mark when the frame is written, not when it was encoded.
		// The reservation estimates the sealed size (header + AEAD
		// overhead) from the access unit; a few hundred bytes of slack
		// per frame does not skew the bucket.
		wait, accepted := pacer.reserve(len(frame.Data)+256, frame.Keyframe)
		if !accepted {
			// Writing this frame would queue it behind a full pacer
			// window; drop it whole and recover at the next keyframe.
			stats.dropped.Add(1)
			frameControl.RequestKeyFrame()
			return screencast.ErrFrameDropped
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		}
		mediaType := frame.MediaType
		if mediaType == "" {
			mediaType = "video/h264"
		}
		payload, err := packScreenCastFrame(screenCastFrameHeader{
			Seq: *seq, Width: frame.Width, Height: frame.Height, AtMS: time.Now().UnixMilli(),
			MediaType: mediaType, Keyframe: frame.Keyframe, Region: frame.Region, Aspect: frame.SourceAspect,
			CanControl: &canControl, CanType: &canType,
		}, frame.Data)
		if err != nil {
			return err
		}
		err = c.writeScreenCastContext(ctx, payload)
		if err == nil {
			stats.written.Add(1)
		}
		result.writeFailed = err != nil
		result.wroteFrame = result.wroteFrame || err == nil
		return err
	})
	done <- result
}

func (c *conn) screenCastEnded(ctx context.Context, result screenCaptureResult) {
	if result.err == nil || ctx.Err() != nil {
		return
	}
	// A failed write may have left part of an AEAD frame on the stream.
	if !result.writeFailed {
		c.writeScreenCastStatus("Mac 投屏已停止")
	}
	c.srv.logf("screen cast ended: %v", result.err)
}

// requestControlPermission asks the host to guide the user to Accessibility
// access when a controller could not be created for lack of it.
func requestControlPermission(backend any, controller screencast.Controller) screencast.Controller {
	if controller != nil {
		return controller
	}
	control, ok := backend.(screenCastControlBackend)
	if !ok || control.CanControlScreen() {
		return nil
	}
	if requester, ok := backend.(screenCastControlPermissionBackend); ok {
		requester.RequestScreenControlPermission()
	}
	return nil
}

func (c *conn) acquireScreenCast() bool {
	active := &c.srv.casting
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	retry := time.NewTicker(25 * time.Millisecond)
	defer retry.Stop()
	for {
		if active.CompareAndSwap(nil, c) {
			return true
		}
		old := active.Load()
		if old != nil {
			if old.authenticatedDeviceID() != c.authenticatedDeviceID() {
				return false
			}
			old.close()
		}
		select {
		case <-c.done:
			return false
		case <-deadline.C:
			return false
		case <-retry.C:
		}
	}
}

func packScreenCastFrame(header screenCastFrameHeader, data []byte) ([]byte, error) {
	raw, err := json.Marshal(event{Event: "computer.frame", Data: header})
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFrameSize-5-len(raw)-32 {
		return nil, errors.New("screen cast frame exceeds transport limit")
	}
	payload := make([]byte, 5+len(raw)+len(data))
	binary.BigEndian.PutUint32(payload[1:5], uint32(len(raw)))
	copy(payload[5:], raw)
	copy(payload[5+len(raw):], data)
	return payload, nil
}

func (c *conn) writeScreenCastStatus(message string) {
	raw, err := json.Marshal(event{Event: "screen_cast.error", Data: noticeEvent{Text: message, IsError: true}})
	if err != nil || c.writeScreenCast(raw) != nil {
		return
	}
	if stream, ok := c.stream.(*quic.Stream); ok && stream.Close() == nil {
		// A FIN allows the final status to arrive. Reset only the read side.
		stream.CancelRead(streamCancelCode)
		c.closeDisarmed.Store(true)
	}
}

func (c *conn) writeScreenCast(payload []byte) error {
	return c.writeScreenCastContext(context.Background(), payload)
}

func (c *conn) writeScreenCastContext(ctx context.Context, payload []byte) error {
	frame := c.codec.Seal(DirectionS2C, payload)
	if frame == nil {
		return errors.New("could not seal screen cast frame")
	}
	if stream, ok := c.stream.(interface {
		WriteScreenCastFrame(context.Context, []byte) error
	}); ok {
		return stream.WriteScreenCastFrame(ctx, frame)
	}
	if err := c.stream.SetWriteDeadline(time.Now().Add(screenCastWriteTimeout)); err != nil {
		return err
	}
	n, err := c.stream.Write(frame)
	if err == nil && n != len(frame) {
		return io.ErrShortWrite
	}
	return err
}

func (c *conn) respondScreenCastApps(id int64) {
	backend, ok := c.srv.backend.(screenCastAppsBackend)
	if !ok || !c.allowsScreenCast() {
		c.respondError(id, "unsupported", "这台主机不支持 App 列表")
		return
	}
	if !c.castSourceQuery.CompareAndSwap(false, true) {
		c.respondError(id, "busy", "正在获取 Mac 的 App")
		return
	}
	go func() {
		defer c.castSourceQuery.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		apps, err := backend.ScreenCastApps(ctx)
		if err != nil {
			c.srv.logf("screen cast apps: %v", err)
			c.respondError(id, "screen_cast", "无法获取 Mac 上的 App")
			return
		}
		c.respond(id, apps)
	}()
}

func (c *conn) respondScreenCastWindows(id int64) {
	backend, ok := c.srv.backend.(screenCastSourceBackend)
	if !ok || !c.allowsScreenCast() {
		c.respondError(id, "unsupported", "这台主机不支持投屏")
		return
	}
	if !c.castSourceQuery.CompareAndSwap(false, true) {
		c.respondError(id, "busy", "正在获取 Mac 窗口")
		return
	}
	go func() {
		defer c.castSourceQuery.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		windows, err := backend.ScreenCastWindows(ctx)
		if err != nil {
			c.srv.logf("screen cast windows: %v", err)
			c.respondError(id, "screen_cast", "无法获取 Mac 窗口")
			return
		}
		c.respond(id, windows)
	}()
}
