package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"jijm/internal/core"
	"jijm/internal/model"
	"math"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

type ScreenCastBackend = core.ScreenCastBackend

type screenCastPermissionBackend interface {
	RequestScreenCastPermission()
}

type screenCastSourceBackend interface {
	ScreenCastWindows(context.Context) ([]model.Window, error)
}

type screenCastAppsBackend interface {
	ScreenCastApps(context.Context) ([]model.App, error)
}

type screenCastControlBackend interface {
	CanControlScreen() bool
	NewScreenController(uint32) core.CastController
}

type screenCastControlPermissionBackend interface {
	RequestScreenControlPermission()
}

type screenCastVirtualBackend interface {
	NewVirtualDisplay(model.VirtualDisplaySpec) (core.CastVirtualDisplay, error)
	NewDisplayController(uint32) core.CastController
}

type screenCastVirtualAvailabilityBackend interface {
	HasVirtualDisplay() bool
}

type screenCastCursorBackend interface {
	WatchScreenCastCursor(context.Context, func(model.CursorShape))
}

type screenCastStats struct {
	written          atomic.Int64
	dropped          atomic.Int64
	keyframeRequests atomic.Int64
}

type ScreenCastHello = screenCastHello
type ScreenCastCapability = model.ScreenCastCapability
type ScreenCastFrameHeader = screenCastFrameHeader

type screenCastHello struct {
	WindowID   uint32                    `json:"window_id"`
	Virtual    *model.VirtualDisplaySpec `json:"virtual,omitempty"`
	HideCursor bool                      `json:"hide_cursor,omitempty"`

	Codec string `json:"codec,omitempty"`
}

type screenCastAck struct {
	Seq uint64 `json:"seq"`
}

const motionDatagramPayloadSize = 16

func packMotionDatagram(x, y float64) [motionDatagramPayloadSize]byte {
	var buf [motionDatagramPayloadSize]byte
	binary.BigEndian.PutUint64(buf[0:8], math.Float64bits(x))
	binary.BigEndian.PutUint64(buf[8:16], math.Float64bits(y))
	return buf
}

func unpackMotionDatagram(data []byte) (x, y float64, ok bool) {
	if len(data) != motionDatagramPayloadSize {
		return 0, 0, false
	}
	x = math.Float64frombits(binary.BigEndian.Uint64(data[0:8]))
	y = math.Float64frombits(binary.BigEndian.Uint64(data[8:16]))
	if math.IsNaN(x) || math.IsNaN(y) || x < 0 || x > 1 || y < 0 || y > 1 {
		return 0, 0, false
	}
	return x, y, true
}

const maxCastReliableQueue = 256

type castInputQueue struct {
	mu             sync.Mutex
	wake           chan struct{}
	closed         bool
	lastMoveSeq    uint64
	hasPendingMove bool
	pendingMove    model.Input
	reliable       []model.Input
}

func newCastInputQueue() *castInputQueue {
	return &castInputQueue{wake: make(chan struct{}, 1)}
}

func (q *castInputQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *castInputQueue) PushMove(input model.Input) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	if input.Seq > 0 {
		if input.Seq <= q.lastMoveSeq {
			return false
		}
		q.lastMoveSeq = input.Seq
	}
	q.pendingMove = input
	q.hasPendingMove = true
	q.signal()
	return true
}

func (q *castInputQueue) PushReliable(input model.Input) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	// Drop any superseded move so it never runs after a click, press, or key.
	q.hasPendingMove = false
	if input.Seq > q.lastMoveSeq {
		q.lastMoveSeq = input.Seq
	}
	if n := len(q.reliable); n > 0 {
		tail := &q.reliable[n-1]
		if input.Action == "scroll" && tail.Action == "scroll" {
			tail.DX = clampScrollDelta(tail.DX + input.DX)
			tail.DY = clampScrollDelta(tail.DY + input.DY)
			tail.X = input.X
			tail.Y = input.Y
			if input.Seq > tail.Seq {
				tail.Seq = input.Seq
			}
			q.signal()
			return true
		}
		if input.Action == "drag" && tail.Action == "drag" {
			*tail = input
			q.signal()
			return true
		}
	}
	if len(q.reliable) >= maxCastReliableQueue {
		copy(q.reliable, q.reliable[1:])
		q.reliable[len(q.reliable)-1] = input
	} else {
		q.reliable = append(q.reliable, input)
	}
	q.signal()
	return true
}

func clampScrollDelta(v float64) float64 {
	if v > 500 {
		return 500
	}
	if v < -500 {
		return -500
	}
	return v
}

func (q *castInputQueue) Pop(ctx context.Context) (model.Input, bool) {
	for {
		q.mu.Lock()
		if len(q.reliable) > 0 {
			item := q.reliable[0]
			copy(q.reliable, q.reliable[1:])
			q.reliable = q.reliable[:len(q.reliable)-1]
			q.mu.Unlock()
			return item, true
		}
		if q.hasPendingMove {
			item := q.pendingMove
			q.hasPendingMove = false
			q.mu.Unlock()
			return item, true
		}
		if q.closed {
			q.mu.Unlock()
			return model.Input{}, false
		}
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return model.Input{}, false
		case <-q.wake:
		}
	}
}

func (q *castInputQueue) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

type screenCastCapability struct {
	Available      bool     `json:"available"`
	CanControl     bool     `json:"can_control"`
	VirtualDisplay bool     `json:"virtual_display,omitempty"`
	Codecs         []string `json:"codecs,omitempty"`
	Reason         string   `json:"reason,omitempty"`
}

type screenCastFrameHeader struct {
	Seq        uint64        `json:"seq"`
	Width      int           `json:"width"`
	Height     int           `json:"height"`
	AtMS       int64         `json:"at_ms"`
	MediaType  string        `json:"media_type"`
	Keyframe   bool          `json:"keyframe"`
	Region     *model.Region `json:"screen_region,omitempty"`
	Aspect     float64       `json:"screen_aspect,omitempty"`
	CanControl *bool         `json:"screen_can_control,omitempty"`
	CanType    *bool         `json:"screen_can_type,omitempty"`
}

const screenCastWriteTimeout = 8 * time.Second

var tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")

const (
	screenCastRequiresDirectConnection = "direct_connection_required"
	screenCastRequiresPermission       = "screen_recording_permission_required"
)

func (c *conn) allowsScreenCast() bool {
	if c.relayed {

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
	if vb, ok := backend.(screenCastVirtualBackend); ok {
		hasVD := true
		if avail, ok := vb.(screenCastVirtualAvailabilityBackend); ok {
			hasVD = avail.HasVirtualDisplay()
		}
		capability.VirtualDisplay = hasVD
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

	frameControl := &model.FrameControl{}
	stats := &screenCastStats{}
	castBitrate := 12_000_000
	if c.relayed {
		castBitrate = 2_000_000
	}
	rateController := newScreenCastRateController(castBitrate)
	pacer := newFramePacer(rateController.currentBps())
	// Pre-encode gate: capture skips encoding frames the pacer would
	// certainly drop (see FrameControl.EncodeGate).
	frameControl.EncodeGate = func(estimatedBytes int) bool {
		return !pacer.wouldReject(estimatedBytes)
	}
	frameControl.SetBitrateBps(rateController.currentBps())

	var windowID uint32
	var displayID uint32
	var controller core.CastController
	if params.Virtual != nil {
		vb, ok := backend.(screenCastVirtualBackend)
		hasVD := ok
		if hasVD {
			if avail, ok := vb.(screenCastVirtualAvailabilityBackend); ok {
				hasVD = avail.HasVirtualDisplay()
			}
		}
		if hasVD {
			if !params.Virtual.Valid() {
				c.writeScreenCastStatus("当前主机不支持该虚拟桌面配置")
				return
			}
			vd, err := vb.NewVirtualDisplay(*params.Virtual)
			if err != nil {
				c.srv.logf("screen cast virtual display: %v", err)
				c.writeScreenCastStatus("无法创建虚拟桌面")
				return
			}
			defer vd.Close()
			displayID = vd.DisplayID()
			controller = vb.NewDisplayController(displayID)
			controller = requestControlPermission(backend, controller)
		} else {
			// Graceful fallback for hosts without a virtual display driver
			// (such as Windows without an installed IddCx VDD): capture the
			// primary physical display so existing clients work seamlessly.
			windowID = 0
			displayID = 0
			if control, ok := backend.(screenCastControlBackend); ok {
				controller = control.NewScreenController(0)
			}
			controller = requestControlPermission(backend, controller)
		}
	} else {
		windowID = params.WindowID
		if control, ok := backend.(screenCastControlBackend); ok {
			controller = control.NewScreenController(windowID)
		}
		controller = requestControlPermission(backend, controller)
	}
	viewports := make(chan model.Viewport, 1)
	inputQueue := newCastInputQueue()
	execDone := make(chan struct{})
	go func() {
		defer close(execDone)
		if controller != nil {
			defer controller.Close()
		}
		for {
			input, ok := inputQueue.Pop(ctx)
			if !ok {
				return
			}
			if controller != nil {
				if input.Action == "release" {
					controller.Close()
				} else if err := controller.Send(input); err != nil {
					c.srv.logf("screen cast input: %v", err)
				}
			}
			if input.Seq > 0 && input.Action != "move" {
				_ = c.writeScreenCastEvent(ctx, "screen_cast.ack", screenCastAck{Seq: input.Seq})
			}
		}
	}()

	if c.qconn != nil {
		dg := c.qconn.ConnectionState().SupportsDatagrams
		if dg.Local && dg.Remote {
			if dc, ok := c.codec.(datagramCoder); ok {
				go func() {
					for {
						raw, err := c.qconn.ReceiveDatagram(ctx)
						if err != nil {
							return
						}
						seq, plain, err := dc.OpenDatagramC2S(raw)
						if err != nil {
							continue
						}
						x, y, ok := unpackMotionDatagram(plain)
						if !ok {
							continue
						}
						inputQueue.PushMove(model.Input{Action: "move", Seq: seq, X: x, Y: y})
					}
				}()
			}
		}
	}

	if params.HideCursor {
		if cw, ok := backend.(screenCastCursorBackend); ok {
			go cw.WatchScreenCastCursor(ctx, func(shape model.CursorShape) {
				_ = c.writeScreenCastEvent(ctx, "screen_cast.cursor", shape)
			})
		}
	}

	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		defer inputQueue.Close()
		defer cancel()
		for {
			frame, err := readWireFrame(c.stream)
			if err != nil || len(frame) > 32<<10 {
				return
			}
			data, err := c.codec.Open(DirectionC2S, frame)
			if err != nil {
				return
			}
			var input model.Input
			if json.Unmarshal(data, &input) != nil || input.Action == "" {
				return
			}
			if input.Action == "ping" {
				if input.Seq > 0 {
					_ = c.writeScreenCastEvent(ctx, "screen_cast.ack", screenCastAck{Seq: input.Seq})
				}
				continue
			}
			if input.Action == "viewport" {
				if input.Viewport != nil && input.Viewport.Valid() {

					select {
					case <-viewports:
					default:
					}
					viewports <- *input.Viewport
				}
				if input.Seq > 0 {
					_ = c.writeScreenCastEvent(ctx, "screen_cast.ack", screenCastAck{Seq: input.Seq})
				}
				continue
			}
			if input.Action == "keyframe" {

				stats.keyframeRequests.Add(1)
				frameControl.RequestKeyFrame()
				continue
			}
			if input.Action == "cast_rtx" {
				if dc, ok := c.castDatagramCoder(); ok && len(input.RtxMissing) > 0 && len(input.RtxMissing) <= 4096 {
					c.resendCastDatagramChunks(dc, input.RtxSeq, input.RtxMissing)
				}
				continue
			}
			if input.Action == "cast_stats" {
				report := screenCastStatsReport{
					Frames: input.ReceivedFrames, SeqGaps: input.SeqGaps,
					Freezes: input.Freezes, KeyframeRequests: input.KeyframeRequests,
					WindowMS: input.WindowMS,
					AgeMinMS: input.AgeMinMS, AgeP95MS: input.AgeP95MS,
					HasAge: input.AgeMinMS > 0 || input.AgeP95MS > 0,
				}
				report.clamp()
				if report.SeqGaps >= 3 {
					// Lossy window: disable datagrams and cool down
					// before they can be re-earned (see castDatagramCoder).
					c.castDatagramOn.Store(false)
					c.castDatagramCleanStreak = 0
					c.castDatagramOffUntil.Store(time.Now().Add(30 * time.Second).UnixNano())
				} else if !c.castDatagramOn.Load() {
					if report.SeqGaps == 0 && report.Frames > 0 {
						c.castDatagramCleanStreak++
						if c.castDatagramCleanStreak >= 3 && time.Now().UnixNano() >= c.castDatagramOffUntil.Load() {
							c.castDatagramOn.Store(true)
						}
					} else {
						c.castDatagramCleanStreak = 0
					}
				}
				before := rateController.currentBps()
				if bps, changed := rateController.apply(report); changed {
					pacer.setBitrate(bps)
					frameControl.SetBitrateBps(bps)
					c.srv.logf("screen cast bitrate %d -> %d (frames=%d gaps=%d freezes=%d keyframes=%d)",
						before, bps, report.Frames, report.SeqGaps, report.Freezes, report.KeyframeRequests)
				}
				// Frame-rate adaptation (the frame half of dual
				// congestion control): under a standing queue, shed
				// frames pre-encode instead of only cutting bitrate.
				// Skipped frames never enter the encoder, so no
				// keyframe is needed for recovery.
				if report.HasAge {
					switch q := report.queueDelayMS(); {
					case q > 200:
						frameControl.SetFrameSkipMod(4)
					case q > 100:
						frameControl.SetFrameSkipMod(2)
					case q < 25:
						frameControl.SetFrameSkipMod(1)
					}
				}
				// Shrink the pacer burst while a queue stands, restore
				// it on a clean link.
				if report.HasAge {
					if report.queueDelayMS() > screenCastQueueHoldMS {
						pacer.setBurstDuration(screenCastBurstCongested)
					} else if report.queueDelayMS() < screenCastQueueGrowMS {
						pacer.setBurstDuration(screenCastBurstDuration)
					}
				}
				continue
			}
			if input.Action == "move" {
				inputQueue.PushMove(input)
				continue
			}
			inputQueue.PushReliable(input)
		}
	}()
	defer func() {
		_ = c.stream.SetReadDeadline(time.Now())
		<-inputDone
		<-execDone
	}()

	var seq uint64
	config := model.Config{WindowID: windowID, DisplayID: displayID, HideCursor: params.HideCursor, Control: frameControl}
	if c.relayed {
		config.FPS = 30
		config.MaxWidth = 1920
	} else {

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

func (c *conn) captureScreenCast(ctx context.Context, backend ScreenCastBackend, controller core.CastController,
	config model.Config, seq *uint64, pacer *framePacer, frameControl *model.FrameControl,
	stats *screenCastStats, done chan<- screenCaptureResult) {
	result := screenCaptureResult{}
	result.err = backend.CaptureScreen(ctx, config, func(ctx context.Context, frame model.Frame) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		*seq++
		canControl := controller != nil
		canType := canControl
		if keys, ok := controller.(interface{ KeyboardAvailable() bool }); ok && frame.Keyframe {
			canType = keys.KeyboardAvailable()
		}

		mediaType := frame.MediaType
		if mediaType == "" {
			mediaType = "video/h264"
		}
		header := screenCastFrameHeader{
			Seq: *seq, Width: frame.Width, Height: frame.Height, AtMS: time.Now().UnixMilli(),
			MediaType: mediaType, Keyframe: frame.Keyframe, Region: frame.Region, Aspect: frame.SourceAspect,
			CanControl: &canControl, CanType: &canType,
		}
		var err error
		if dc, useDatagram := c.castDatagramCoder(); useDatagram {
			// Datagram path paces per chunk inside (see
			// writeScreenCastDatagram); no whole-frame reserve here.
			err = c.writeScreenCastDatagram(ctx, dc, header, frame.Data, pacer)
			if errors.Is(err, model.ErrFrameDropped) {
				stats.dropped.Add(1)
				frameControl.RequestKeyFrame()
				return err
			}
		} else {
			wait, accepted := pacer.reserve(len(frame.Data)+256, frame.Keyframe)
			if !accepted {
				stats.dropped.Add(1)
				frameControl.RequestKeyFrame()
				return model.ErrFrameDropped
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
			var payload []byte
			payload, err = packScreenCastFrame(header, frame.Data)
			if err == nil {
				err = c.writeScreenCastContext(ctx, payload)
			}
		}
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

	if !result.writeFailed {
		msg := "投屏已停止"
		if result.err != nil {
			detail := result.err.Error()
			if len(detail) > 400 {
				detail = detail[:400]
			}
			msg += "：" + detail
		}
		c.writeScreenCastStatus(msg)
	}
	c.srv.logf("screen cast ended: %v", result.err)
}

func requestControlPermission(backend any, controller core.CastController) core.CastController {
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

		stream.CancelRead(streamCancelCode)
		c.closeDisarmed.Store(true)
	}
}

func (c *conn) writeScreenCast(payload []byte) error {
	return c.writeScreenCastContext(context.Background(), payload)
}

func (c *conn) writeScreenCastEvent(ctx context.Context, name string, data any) error {
	raw, err := json.Marshal(event{Event: name, Data: data})
	if err != nil {
		return err
	}
	return c.writeScreenCastContext(ctx, raw)
}

func (c *conn) writeScreenCastContext(ctx context.Context, payload []byte) error {
	c.castWriteMu.Lock()
	defer c.castWriteMu.Unlock()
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

// castDatagramCoder reports whether cast frames can go over QUIC
// datagrams on this connection: direct (non-relay) QUIC with datagram
// support negotiated on both sides and a datagram-capable codec.
func (c *conn) castDatagramCoder() (datagramCoder, bool) {
	if c.relayed || c.qconn == nil {
		return nil, false
	}
	// Adaptive gating: datagrams are enabled only after consecutive
	// clean receiver-stats windows. Under loss a lost chunk kills a
	// frame whose repair arrives after newer frames supersede it, so
	// the reliable stream is the safer default there.
	if !c.castDatagramOn.Load() {
		return nil, false
	}
	if until := c.castDatagramOffUntil.Load(); until > 0 && time.Now().UnixNano() < until {
		return nil, false
	}
	dg := c.qconn.ConnectionState().SupportsDatagrams
	if !dg.Local || !dg.Remote {
		return nil, false
	}
	dc, ok := c.codec.(datagramCoder)
	return dc, ok
}

// writeScreenCastDatagram sends one frame as header + chunk datagrams.
// Frames too large for the chunking limits fall back to the stream.
// paceDatagramChunk reserves pacer tokens for one datagram and sleeps
// until the pacing time arrives. Per-chunk pacing drips chunks at the
// pacer rate instead of dumping a whole frame into the QUIC datagram
// send queue (which would create a second queueing stage).
func paceDatagramChunk(ctx context.Context, pacer *framePacer, n int, keyframeBypass bool) error {
	wait, accepted := pacer.reserve(n+64, keyframeBypass)
	if !accepted {
		return model.ErrFrameDropped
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
	return nil
}

func (c *conn) writeScreenCastDatagram(ctx context.Context, dc datagramCoder, header screenCastFrameHeader, data []byte, pacer *framePacer) error {
	headerPayload, err := packScreenCastFrame(header, nil)
	if err != nil {
		return err
	}
	headerPlain, chunkPlains, err := packCastDatagramFrame(header.Seq, headerPayload, data)
	if err != nil {
		if errors.Is(err, errCastDatagramTooLarge) {
			// Fall back to the stream with whole-frame pacing.
			if perr := paceDatagramChunk(ctx, pacer, len(data)+256, header.Keyframe); perr != nil {
				return perr
			}
			payload, perr := packScreenCastFrame(header, data)
			if perr != nil {
				return perr
			}
			return c.writeScreenCastContext(ctx, payload)
		}
		return err
	}
	// Retain the last few frames for possible chunk retransmission (RTX).
	c.castRTXMu.Lock()
	c.castRTXFrames = append(c.castRTXFrames, &castPendingFrame{seq: header.Seq, headerPlain: headerPlain, chunks: chunkPlains})
	if len(c.castRTXFrames) > 4 {
		c.castRTXFrames = c.castRTXFrames[len(c.castRTXFrames)-4:]
	}
	c.castRTXMu.Unlock()
	stampCastDatagram(headerPlain, time.Now().UnixNano())
	sealed := dc.SealDatagramS2C(castDatagramNonce(header.Seq, castHeaderDatagramIdx), headerPlain)
	if sealed == nil {
		return errors.New("could not seal screen cast header datagram")
	}
	if err := paceDatagramChunk(ctx, pacer, len(sealed), header.Keyframe); err != nil {
		return err
	}
	// Header twice: if both copies are lost (2% loss => 0.04%) the
	// chunks are orphans and the frame will be requested as keyframe.
	for range 2 {
		if err := c.qconn.SendDatagram(sealed); err != nil {
			return err
		}
	}
	for i, plain := range chunkPlains {
		if err := paceDatagramChunk(ctx, pacer, len(plain), false); err != nil {
			return err
		}
		stampCastDatagram(plain, time.Now().UnixNano())
		sealed := dc.SealDatagramS2C(castDatagramNonce(header.Seq, uint16(i)), plain)
		if sealed == nil {
			return errors.New("could not seal screen cast chunk datagram")
		}
		if err := c.qconn.SendDatagram(sealed); err != nil {
			return err
		}
	}
	return nil
}

// resendCastDatagramChunks retransmits the requested missing chunks
// of the latest pending frame. Stale requests (superseded frame) are
// ignored. Returns the number of datagrams resent.
func (c *conn) resendCastDatagramChunks(dc datagramCoder, seq uint64, missing []int) int {
	c.castRTXMu.Lock()
	var pending *castPendingFrame
	for i := len(c.castRTXFrames) - 1; i >= 0; i-- {
		if uint32(c.castRTXFrames[i].seq) == uint32(seq) {
			pending = c.castRTXFrames[i]
			break
		}
	}
	c.castRTXMu.Unlock()
	if pending == nil || c.qconn == nil {
		return 0
	}
	sent := 0
	for _, idx := range missing {
		var plain []byte
		var nonceIdx uint16
		switch {
		case idx == castHeaderDatagramIdx:
			plain, nonceIdx = pending.headerPlain, castHeaderDatagramIdx
		case idx >= 0 && idx < len(pending.chunks):
			plain, nonceIdx = pending.chunks[idx], uint16(idx)
		default:
			continue
		}
		stampCastDatagram(plain, time.Now().UnixNano())
		sealed := dc.SealDatagramS2C(castDatagramNonce(seq, nonceIdx), plain)
		if sealed == nil {
			continue
		}
		if err := c.qconn.SendDatagram(sealed); err == nil {
			sent++
		}
	}
	return sent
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
