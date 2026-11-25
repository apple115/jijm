package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// The framed mode of the hc protocol (herdr-core schema/README.md, protocol
// generation 1). A connection starts as newline-delimited JSON-RPC; hello
// with framed: true switches it after the reply. From then on every message
// is a frame:
//
//	[channel u32 LE][kind u8][len u32 LE][payload]
//
// Channel 0 carries JSON-RPC both ways. terminal.attach returns a channel
// where DATA is terminal output, and RESIZE, FOCUS, FACTS, CREDIT and CLOSE
// control the stream.
const (
	frameData   byte = 0 // channel 0: JSON-RPC; other channels: stream bytes
	frameCredit byte = 1 // u32 LE bytes the receiver consumed
	frameClose  byte = 2 // the channel is over; from the core, a JSON reason
	frameResize byte = 3 // u16 LE cols, u16 LE rows
	frameFocus  byte = 4 // 1 gained focus, 0 lost it
	frameFacts  byte = 5 // JSON Display facts

	frameHeader     = 9
	maxFramePayload = 16 << 20
	attachJSONRPCID = 1
	helloJSONRPCID  = 0
)

// AttachOptions sizes the stream's screen and chooses what the viewer may
// do. Cols and Rows are required: they are the viewer's size in cells, and
// must be 1..65535.
type AttachOptions struct {
	Cols, Rows uint16
	History    uint
	// Observe watches without typing or resizing: Write and Resize return
	// ErrObserveOnly, and the stream asks the core for RESIZE
	// notifications so the viewer can follow another viewer's size.
	Observe             bool
	ResizeNotifications bool
}

var (
	// ErrObserveOnly is returned by Write and Resize on an observe stream.
	ErrObserveOnly = errors.New("hc: attach stream is observe-only")
	// ErrStreamClosed is returned by Write and Resize after Close or the
	// core's CLOSE.
	ErrStreamClosed = errors.New("hc: attach stream closed")
)

// AttachCloseError is the reason the core gave when it closed an attach
// stream, such as a program that exited.
type AttachCloseError struct {
	Reason   string
	ExitCode *int32
	Signal   *int32
}

func (e *AttachCloseError) Error() string {
	var b strings.Builder
	b.WriteString("hc: attach closed")
	if e.Reason != "" {
		b.WriteString(": ")
		b.WriteString(e.Reason)
	}
	if e.ExitCode != nil {
		fmt.Fprintf(&b, " (exit code %d)", *e.ExitCode)
	}
	if e.Signal != nil {
		fmt.Fprintf(&b, " (signal %d)", *e.Signal)
	}
	return b.String()
}

// AttachStream is one terminal.attach stream: terminal output in Read,
// keys in Write, and its size in Resize. It is safe for concurrent use.
//
// A viewer feeds the bytes Read returns to a terminal emulator, and sends
// what its emulator produces with Write. Credit is returned as bytes are
// read, so the core never sends more than the initial 256 KiB ahead of what
// the caller consumed.
type AttachStream struct {
	rwc      io.ReadWriteCloser
	cancel   context.CancelFunc
	observe  bool
	channel  uint32
	resizeNt bool // the core confirmed RESIZE before replacement paints

	writeMu sync.Mutex

	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	err    error
	ended  bool
	doneCh chan struct{}

	endOnce   sync.Once
	closeOnce sync.Once

	sizeMu sync.Mutex
	size   [2]uint16
	resize chan [2]uint16
	hook   func(cols, rows uint16)
}

// Attach opens a framed connection of its own (the RPC and events
// connections stay in line mode) and attaches address on it. The context
// governs the stream's lifetime: canceling it closes the stream. Connect
// and the handshake have a separate bounded deadline, so a half-open hc
// reports an error instead of blocking the caller forever.
func (c *Client) Attach(ctx context.Context, address string, opts AttachOptions) (*AttachStream, error) {
	if opts.Cols == 0 || opts.Rows == 0 {
		return nil, errors.New("hc: attach needs cols and rows")
	}
	if c == nil || c.transport == nil {
		return nil, ErrHCPath
	}

	// ExecTransport keeps its process tied to Connect's context. Give it the
	// stream lifetime, and cancel that only if the separate handshake deadline
	// expires. Canceling a successful handshake must not kill hc connect.
	handshakeCtx := ctx
	cancel := func() {}
	if timeout := c.opts.AttachHandshakeTimeout; timeout > 0 {
		handshakeCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	streamCtx, streamCancel := context.WithCancel(ctx)
	stopConnectTimeout := context.AfterFunc(handshakeCtx, streamCancel)
	defer stopConnectTimeout()

	rwc, err := c.transport.Connect(streamCtx)
	if err != nil {
		streamCancel()
		if handshakeCtx.Err() != nil {
			err = handshakeCtx.Err()
		}
		return nil, fmt.Errorf("hc: attach connect: %w", err)
	}

	s := &AttachStream{
		rwc:     rwc,
		cancel:  streamCancel,
		observe: opts.Observe,
		buf:     make([]byte, 0, 64<<10),
		doneCh:  make(chan struct{}),
		size:    [2]uint16{opts.Cols, opts.Rows},
		resize:  make(chan [2]uint16, 1),
	}
	s.cond = sync.NewCond(&s.mu)

	br := bufio.NewReaderSize(rwc, 64<<10)
	// The handshake reads block on the transport, which has no deadline of
	// its own; run it beside the deadline and close the connection to
	// unblock it.
	handshakeDone := make(chan error, 1)
	go func() { handshakeDone <- s.handshake(br, address, opts) }()
	select {
	case err = <-handshakeDone:
	case <-handshakeCtx.Done():
		err = handshakeCtx.Err()
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else {
			err = fmt.Errorf("hc: attach handshake: %w", err)
		}
		_ = rwc.Close()
		<-handshakeDone
	}
	stopConnectTimeout()
	if handshakeErr := handshakeCtx.Err(); handshakeErr != nil {
		err = handshakeErr
	}
	if err != nil {
		s.end(err)
		return nil, err
	}
	go s.watch(ctx)
	go s.readLoop(br)
	return s, nil
}

// handshake asks for framed mode, then sends terminal.attach on channel 0
// and reads its reply, before any stream frame arrives.
func (s *AttachStream) handshake(br *bufio.Reader, address string, opts AttachOptions) error {
	hello, err := json.Marshal(wireRequest{
		JSONRPC: "2.0",
		ID:      helloJSONRPCID,
		Method:  "hello",
		Params: struct {
			Framed bool `json:"framed"`
		}{true},
	})
	if err != nil {
		return fmt.Errorf("hc: attach encode hello: %w", err)
	}
	if err := s.writeRaw(append(hello, '\n')); err != nil {
		return fmt.Errorf("hc: attach hello: %w", err)
	}

	line, err := br.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("hc: attach read hello: %w", err)
	}
	var helloResp wireResponse
	if err := json.Unmarshal(bytes.TrimSpace(line), &helloResp); err != nil {
		return fmt.Errorf("hc: attach decode hello: %w", err)
	}
	if helloResp.Error != nil {
		return helloResp.Error
	}
	var helloResult struct {
		Framed bool `json:"framed"`
	}
	if err := json.Unmarshal(helloResp.Result, &helloResult); err != nil {
		return fmt.Errorf("hc: attach decode hello: %w", err)
	}
	if !helloResult.Framed {
		return errors.New("hc: attach: core did not switch to framed mode")
	}

	params := struct {
		Terminal            string `json:"terminal"`
		Cols                uint16 `json:"cols"`
		Rows                uint16 `json:"rows"`
		History             uint   `json:"history,omitempty"`
		Observe             bool   `json:"observe,omitempty"`
		ResizeNotifications bool   `json:"resize_notifications,omitempty"`
	}{
		Terminal:            address,
		Cols:                opts.Cols,
		Rows:                opts.Rows,
		History:             opts.History,
		Observe:             opts.Observe,
		ResizeNotifications: opts.Observe || opts.ResizeNotifications,
	}
	req, err := json.Marshal(wireRequest{
		JSONRPC: "2.0",
		ID:      attachJSONRPCID,
		Method:  "terminal.attach",
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("hc: attach encode: %w", err)
	}
	if err := s.writeFrame(0, frameData, req); err != nil {
		return fmt.Errorf("hc: attach request: %w", err)
	}

	channel, kind, payload, err := readFrame(br)
	if err != nil {
		return fmt.Errorf("hc: attach reply: %w", err)
	}
	if channel != 0 || kind != frameData {
		return fmt.Errorf("hc: attach reply: unexpected frame channel %d kind %d", channel, kind)
	}
	var resp wireResponse
	if err := json.Unmarshal(payload, &resp); err != nil {
		return fmt.Errorf("hc: attach decode reply: %w", err)
	}
	if resp.Error != nil {
		return resp.Error
	}
	var result struct {
		Channel             uint32 `json:"channel"`
		ResizeNotifications bool   `json:"resize_notifications"`
		Terminal            struct {
			Cols uint16 `json:"cols"`
			Rows uint16 `json:"rows"`
		} `json:"terminal"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return fmt.Errorf("hc: attach decode reply: %w", err)
	}
	if result.Channel == 0 {
		return errors.New("hc: attach reply: no stream channel")
	}
	s.channel = result.Channel
	s.resizeNt = result.ResizeNotifications
	if result.Terminal.Cols > 0 && result.Terminal.Rows > 0 {
		s.sizeMu.Lock()
		s.size = [2]uint16{result.Terminal.Cols, result.Terminal.Rows}
		s.sizeMu.Unlock()
	}
	return nil
}

// Channel is the stream's channel on the framed connection.
func (s *AttachStream) Channel() uint32 { return s.channel }

// ResizeNotifications reports whether the core confirmed that it sends
// RESIZE before replacement paints. An observer that gets false must track
// the size through the events connection instead.
func (s *AttachStream) ResizeNotifications() bool { return s.resizeNt }

// Size returns the latest grid size, from the attach reply or the last
// RESIZE frame.
func (s *AttachStream) Size() (cols, rows uint16) {
	s.sizeMu.Lock()
	defer s.sizeMu.Unlock()
	return s.size[0], s.size[1]
}

// ResizeChan receives the latest remote size whenever it changes. It holds
// one value, so intermediate sizes coalesce. A UI that must apply a resize
// before consuming the DATA that follows should use SetResizeHook instead:
// the hook runs on the reader goroutine, before those bytes reach Read.
func (s *AttachStream) ResizeChan() <-chan [2]uint16 { return s.resize }

// SetResizeHook installs fn, called on the reader goroutine for every
// RESIZE frame and before the DATA that follows it is handed to Read.
// Keep fn quick: it runs before further frames are read.
func (s *AttachStream) SetResizeHook(fn func(cols, rows uint16)) {
	s.sizeMu.Lock()
	s.hook = fn
	s.sizeMu.Unlock()
}

// Done closes when the stream ends: the core's CLOSE, a connection error,
// Close, or the context's cancellation.
func (s *AttachStream) Done() <-chan struct{} { return s.doneCh }

// Err is the reason the stream ended: an *AttachCloseError for the core's
// reason, a connection error, context.Canceled, or nil after a clean Close.
func (s *AttachStream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Read returns terminal output. It sends CREDIT for exactly the bytes it
// returns, so a caller that stops reading stalls the stream at the initial
// credit instead of buffering without bound. After the stream ends, the
// buffered bytes come first and then Err, or io.EOF after a clean Close.
func (s *AttachStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	for len(s.buf) == 0 && !s.ended {
		s.cond.Wait()
	}
	if len(s.buf) == 0 {
		err := s.err
		s.mu.Unlock()
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	if len(s.buf) == 0 {
		s.buf = s.buf[:0]
	}
	ended := s.ended // a closed stream needs no credit
	s.mu.Unlock()

	if !ended {
		_ = s.sendCredit(uint32(n)) // a failure ends the stream; Read reports it next
	}
	return n, nil
}

// Write sends p to the program as typed input (DATA on the stream channel).
func (s *AttachStream) Write(p []byte) (int, error) {
	if s.observe {
		return 0, ErrObserveOnly
	}
	if s.isEnded() {
		return 0, ErrStreamClosed
	}
	if err := s.writeFrame(s.channel, frameData, p); err != nil {
		s.end(fmt.Errorf("hc: attach write: %w", err))
		return 0, err
	}
	return len(p), nil
}

// Resize tells the core the viewer's size in cells. An observe stream
// never resizes, like hc attach --observe.
func (s *AttachStream) Resize(cols, rows int) error {
	if s.observe {
		return ErrObserveOnly
	}
	if cols <= 0 || rows <= 0 || cols > 0xffff || rows > 0xffff {
		return fmt.Errorf("hc: attach resize to %dx%d: out of range", cols, rows)
	}
	if s.isEnded() {
		return ErrStreamClosed
	}
	var payload [4]byte
	binary.LittleEndian.PutUint16(payload[0:2], uint16(cols))
	binary.LittleEndian.PutUint16(payload[2:4], uint16(rows))
	if err := s.writeFrame(s.channel, frameResize, payload[:]); err != nil {
		s.end(fmt.Errorf("hc: attach resize: %w", err))
		return err
	}
	return nil
}

// Close detaches: it sends CLOSE, closes the connection, and ends the
// stream with no error. It is idempotent.
func (s *AttachStream) Close() error {
	s.closeOnce.Do(func() {
		_ = s.writeFrame(s.channel, frameClose, nil)
	})
	s.end(nil)
	return nil
}

func (s *AttachStream) isEnded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

// end records the first reason and wakes Read; later ends do nothing.
func (s *AttachStream) end(err error) {
	s.endOnce.Do(func() {
		s.mu.Lock()
		s.ended = true
		s.err = err
		s.cond.Broadcast()
		s.mu.Unlock()

		close(s.doneCh)
		if s.cancel != nil {
			s.cancel()
		}
		_ = s.rwc.Close()
	})
}

// watch ends the stream when its context is canceled.
func (s *AttachStream) watch(ctx context.Context) {
	select {
	case <-ctx.Done():
		s.end(ctx.Err())
	case <-s.doneCh:
	}
}

func (s *AttachStream) sendCredit(n uint32) error {
	var payload [4]byte
	binary.LittleEndian.PutUint32(payload[:], n)
	if err := s.writeFrame(s.channel, frameCredit, payload[:]); err != nil {
		s.end(fmt.Errorf("hc: attach credit: %w", err))
		return err
	}
	return nil
}

func (s *AttachStream) writeFrame(channel uint32, kind byte, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return writeFrame(s.rwc, channel, kind, payload)
}

// writeRaw writes handshake bytes before the connection is framed.
func (s *AttachStream) writeRaw(p []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return writeAll(s.rwc, p)
}

// readLoop reads frames until the connection ends. DATA goes to Read; the
// control frames of the stream update size or end it. JSON-RPC on channel 0
// after the attach reply is not stream data and is ignored.
func (s *AttachStream) readLoop(br *bufio.Reader) {
	for {
		channel, kind, payload, err := readFrame(br)
		if err != nil {
			s.end(connError(s.rwc, err))
			return
		}
		if channel != s.channel {
			continue
		}
		switch kind {
		case frameData:
			s.push(payload)
		case frameResize:
			if len(payload) != 4 {
				continue
			}
			s.noteResize(binary.LittleEndian.Uint16(payload[0:2]), binary.LittleEndian.Uint16(payload[2:4]))
		case frameClose:
			s.end(closeReasonError(payload))
			return
		}
	}
}

func (s *AttachStream) push(p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	if !s.ended {
		s.buf = append(s.buf, p...)
		s.cond.Signal()
	}
	s.mu.Unlock()
}

func (s *AttachStream) noteResize(cols, rows uint16) {
	s.sizeMu.Lock()
	s.size = [2]uint16{cols, rows}
	hook := s.hook
	s.sizeMu.Unlock()

	if hook != nil {
		hook(cols, rows)
	}
	select {
	case s.resize <- [2]uint16{cols, rows}:
	default: // the caller only needs the latest size
	}
}

// closeReasonError turns the core's CLOSE payload into an error. A payload
// that is not JSON is reported as text; an empty CLOSE is a clean end.
func closeReasonError(payload []byte) error {
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 {
		return nil
	}
	var reason struct {
		Reason   string `json:"reason"`
		ExitCode *int32 `json:"exit_code"`
		Signal   *int32 `json:"signal"`
	}
	if err := json.Unmarshal(payload, &reason); err != nil || reason.Reason == "" {
		return fmt.Errorf("hc: attach closed: %s", string(payload))
	}
	return &AttachCloseError{Reason: reason.Reason, ExitCode: reason.ExitCode, Signal: reason.Signal}
}

// readFrame reads one framed message.
func readFrame(r io.Reader) (channel uint32, kind byte, payload []byte, err error) {
	var header [frameHeader]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, 0, nil, err
	}
	channel = binary.LittleEndian.Uint32(header[0:4])
	kind = header[4]
	n := binary.LittleEndian.Uint32(header[5:9])
	if n > maxFramePayload {
		return 0, 0, nil, fmt.Errorf("hc: frame payload %d exceeds %d", n, maxFramePayload)
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, 0, nil, err
	}
	return channel, kind, payload, nil
}

// writeFrame writes one framed message.
func writeFrame(w io.Writer, channel uint32, kind byte, payload []byte) error {
	if len(payload) > maxFramePayload {
		return fmt.Errorf("hc: frame payload %d exceeds %d", len(payload), maxFramePayload)
	}
	buf := make([]byte, frameHeader+len(payload))
	binary.LittleEndian.PutUint32(buf[0:4], channel)
	buf[4] = kind
	binary.LittleEndian.PutUint32(buf[5:9], uint32(len(payload)))
	copy(buf[frameHeader:], payload)
	return writeAll(w, buf)
}

func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
