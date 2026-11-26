package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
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

type screenCastSourceBackend interface {
	ScreenCastWindows(context.Context) ([]screencast.Window, error)
}

type screenCastControlBackend interface {
	CanControlScreen() bool
	NewScreenController(uint32) screencast.Controller
}

type screenCastHello struct {
	WindowID uint32 `json:"window_id"`
}

type screenCastCapability struct {
	Available  bool `json:"available"`
	CanControl bool `json:"can_control"`
}

type screenCastFrameHeader struct {
	Seq       uint64 `json:"seq"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	AtMS      int64  `json:"at_ms"`
	MediaType string `json:"media_type"`
	Keyframe  bool   `json:"keyframe"`
}

const screenCastWriteTimeout = 350 * time.Millisecond

var tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")

func (c *conn) allowsScreenCast() bool {
	if c.relayed {
		return false
	}
	ip, err := netip.ParseAddr(c.remoteAddr)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || tailnetIPv4.Contains(ip)
}

func (c *conn) serveScreenCast(params screenCastHello) {
	backend, ok := c.srv.backend.(ScreenCastBackend)
	if !c.allowsScreenCast() || !ok || !backend.ScreenCastAvailable() {
		c.writeScreenCastStatus("投屏需要直连具备录屏权限的 Mac")
		return
	}
	if !c.acquireScreenCast() {
		c.writeScreenCastStatus("这台 Mac 正在投屏")
		return
	}
	defer c.srv.casting.CompareAndSwap(c, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var controller screencast.Controller
	if control, ok := backend.(screenCastControlBackend); ok {
		controller = control.NewScreenController(params.WindowID)
	}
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
	var writeFailed bool
	err := backend.CaptureScreen(ctx, screencast.Config{WindowID: params.WindowID}, func(ctx context.Context, frame screencast.Frame) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		seq++
		payload, err := packScreenCastFrame(screenCastFrameHeader{
			Seq: seq, Width: frame.Width, Height: frame.Height, AtMS: time.Now().UnixMilli(),
			MediaType: "video/h264", Keyframe: frame.Keyframe,
		}, frame.Data)
		if err != nil {
			return err
		}
		err = c.writeScreenCast(payload)
		writeFailed = err != nil
		return err
	})
	if err != nil && ctx.Err() == nil {
		// A failed write may have left part of an AEAD frame on the stream.
		// Reset the stream so the next handshake starts from an IDR.
		if !writeFailed {
			c.writeScreenCastStatus("Mac 投屏已停止")
		}
		c.srv.logf("screen cast ended: %v", err)
	}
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
	frame := c.codec.Seal(DirectionS2C, payload)
	if frame == nil {
		return errors.New("could not seal screen cast frame")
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
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		windows, err := backend.ScreenCastWindows(ctx)
		if err != nil {
			c.respondError(id, "screen_cast", "无法获取 Mac 窗口")
			return
		}
		c.respond(id, windows)
	}()
}
