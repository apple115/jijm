package wslbridge

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

const (
	frameHeaderSize = 9
	maxFramePayload = 4 << 20 // 4 MiB
	streamBufDepth  = 64
)

const (
	FrameControlReq   byte = 0x01
	FrameControlResp  byte = 0x02
	FrameStreamOpen   byte = 0x03
	FrameStreamData   byte = 0x04
	FrameStreamStderr byte = 0x05
	FrameStreamSignal byte = 0x06
	FrameStreamClose  byte = 0x07
)

var (
	ErrMuxClosed   = errors.New("wslbridge: mux closed")
	ErrUnsupported = errors.New("wslbridge: unsupported method")
)

type controlReq struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type controlResp struct {
	ID     uint64          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type streamClosePayload struct {
	Code  int    `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

type streamSignalPayload struct {
	Sig string `json:"sig"`
}

// ControlHandler handles a control JSON-RPC call on stream 0.
type ControlHandler func(ctx context.Context, params json.RawMessage) (any, error)

// StreamHandler handles an incoming stream opened by the remote peer.
type StreamHandler func(ctx context.Context, stream *Stream, meta json.RawMessage)

// Mux multiplexes control JSON-RPC requests and independent bidirectional
// byte/event streams over a single ReadWriteCloser (such as wsl.exe stdio).
type Mux struct {
	rw      io.ReadWriteCloser
	isHost  bool
	writeMu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	nextReqID    atomic.Uint64
	nextStreamID atomic.Uint32

	pendingMu sync.Mutex
	pending   map[uint64]chan controlResp

	streamsMu sync.Mutex
	streams   map[uint32]*Stream

	handlersMu      sync.RWMutex
	controlHandlers map[string]ControlHandler
	streamHandlers  map[string]StreamHandler

	closeOnce sync.Once
	closeErr  error
}

// NewMux constructs and starts a multiplexer. Set isHost=true on the Windows
// host side (odd stream IDs) and isHost=false inside the WSL executor (even
// stream IDs for reverse MCP streams).
func NewMux(rw io.ReadWriteCloser, isHost bool) *Mux {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Mux{
		rw:              rw,
		isHost:          isHost,
		ctx:             ctx,
		cancel:          cancel,
		done:            make(chan struct{}),
		pending:         make(map[uint64]chan controlResp),
		streams:         make(map[uint32]*Stream),
		controlHandlers: make(map[string]ControlHandler),
		streamHandlers:  make(map[string]StreamHandler),
	}
	if isHost {
		m.nextStreamID.Store(1)
	} else {
		m.nextStreamID.Store(2)
	}
	go m.readLoop()
	return m
}

func (m *Mux) Done() <-chan struct{} { return m.done }

func (m *Mux) HandleControl(method string, fn ControlHandler) {
	m.handlersMu.Lock()
	m.controlHandlers[method] = fn
	m.handlersMu.Unlock()
}

func (m *Mux) HandleStream(kind string, fn StreamHandler) {
	m.handlersMu.Lock()
	m.streamHandlers[kind] = fn
	m.handlersMu.Unlock()
}

func (m *Mux) Close() error {
	m.closeOnce.Do(func() {
		m.cancel()
		m.closeErr = m.rw.Close()
		m.failAll(ErrMuxClosed)
	})
	return m.closeErr
}

func (m *Mux) failAll(err error) {
	m.pendingMu.Lock()
	for id, ch := range m.pending {
		select {
		case ch <- controlResp{ID: id, OK: false, Error: err.Error()}:
		default:
		}
		delete(m.pending, id)
	}
	m.pendingMu.Unlock()

	m.streamsMu.Lock()
	snapshot := make([]*Stream, 0, len(m.streams))
	for id, st := range m.streams {
		snapshot = append(snapshot, st)
		delete(m.streams, id)
	}
	m.streamsMu.Unlock()
	for _, st := range snapshot {
		st.remoteClose(-1, err.Error())
	}
}

func (m *Mux) writeFrame(streamID uint32, frameType byte, payload []byte) error {
	if len(payload) > maxFramePayload {
		return fmt.Errorf("wslbridge: frame payload %d exceeds limit %d", len(payload), maxFramePayload)
	}
	var hdr [frameHeaderSize]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(payload)))
	binary.BigEndian.PutUint32(hdr[4:8], streamID)
	hdr[8] = frameType

	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if _, err := m.rw.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := m.rw.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (m *Mux) readLoop() {
	defer func() {
		m.cancel()
		m.failAll(ErrMuxClosed)
		close(m.done)
	}()
	br := bufio.NewReaderSize(m.rw, 64<<10)
	var hdr [frameHeaderSize]byte
	for {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(hdr[0:4])
		streamID := binary.BigEndian.Uint32(hdr[4:8])
		frameType := hdr[8]
		if n > maxFramePayload {
			return
		}
		var payload []byte
		if n > 0 {
			payload = make([]byte, n)
			if _, err := io.ReadFull(br, payload); err != nil {
				return
			}
		}
		m.dispatch(streamID, frameType, payload)
	}
}

func (m *Mux) dispatch(streamID uint32, frameType byte, payload []byte) {
	switch frameType {
	case FrameControlReq:
		var req controlReq
		if err := json.Unmarshal(payload, &req); err != nil {
			return
		}
		go m.serveControl(req)
	case FrameControlResp:
		var resp controlResp
		if err := json.Unmarshal(payload, &resp); err != nil {
			return
		}
		m.pendingMu.Lock()
		ch := m.pending[resp.ID]
		delete(m.pending, resp.ID)
		m.pendingMu.Unlock()
		if ch != nil {
			ch <- resp
		}
	case FrameStreamOpen:
		var header struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(payload, &header); err != nil {
			_ = m.writeFrame(streamID, FrameStreamClose, mustJSON(streamClosePayload{Code: 1, Error: "invalid stream open"}))
			return
		}
		m.handlersMu.RLock()
		handler := m.streamHandlers[header.Kind]
		m.handlersMu.RUnlock()
		if handler == nil {
			_ = m.writeFrame(streamID, FrameStreamClose, mustJSON(streamClosePayload{Code: 1, Error: "unsupported stream kind: " + header.Kind}))
			return
		}
		st := m.registerStream(streamID)
		go func() {
			defer m.removeStream(streamID)
			handler(st.ctx, st, payload)
		}()
	case FrameStreamData:
		if st := m.getStream(streamID); st != nil {
			st.pushData(payload)
		}
	case FrameStreamStderr:
		if st := m.getStream(streamID); st != nil {
			st.pushStderr(payload)
		}
	case FrameStreamSignal:
		if st := m.getStream(streamID); st != nil {
			var sig streamSignalPayload
			if json.Unmarshal(payload, &sig) == nil {
				st.pushSignal(sig.Sig)
			}
		}
	case FrameStreamClose:
		var cp streamClosePayload
		_ = json.Unmarshal(payload, &cp)
		if st := m.getStream(streamID); st != nil {
			st.remoteClose(cp.Code, cp.Error)
			m.removeStream(streamID)
		}
	}
}

func (m *Mux) serveControl(req controlReq) {
	m.handlersMu.RLock()
	fn := m.controlHandlers[req.Method]
	m.handlersMu.RUnlock()
	if fn == nil {
		_ = m.writeFrame(0, FrameControlResp, mustJSON(controlResp{
			ID:    req.ID,
			OK:    false,
			Error: fmt.Sprintf("%v: %s", ErrUnsupported, req.Method),
		}))
		return
	}
	res, err := fn(m.ctx, req.Params)
	if err != nil {
		_ = m.writeFrame(0, FrameControlResp, mustJSON(controlResp{
			ID:    req.ID,
			OK:    false,
			Error: err.Error(),
		}))
		return
	}
	raw, err := json.Marshal(res)
	if err != nil {
		_ = m.writeFrame(0, FrameControlResp, mustJSON(controlResp{
			ID:    req.ID,
			OK:    false,
			Error: err.Error(),
		}))
		return
	}
	_ = m.writeFrame(0, FrameControlResp, mustJSON(controlResp{
		ID:     req.ID,
		OK:     true,
		Result: raw,
	}))
}

// Call invokes a control RPC on stream 0 and decodes the result into out.
func (m *Mux) Call(ctx context.Context, method string, params, out any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	id := m.nextReqID.Add(1)
	ch := make(chan controlResp, 1)
	m.pendingMu.Lock()
	select {
	case <-m.done:
		m.pendingMu.Unlock()
		return ErrMuxClosed
	default:
	}
	m.pending[id] = ch
	m.pendingMu.Unlock()

	if err := m.writeFrame(0, FrameControlReq, mustJSON(controlReq{
		ID:     id,
		Method: method,
		Params: rawParams,
	})); err != nil {
		m.pendingMu.Lock()
		delete(m.pending, id)
		m.pendingMu.Unlock()
		return err
	}

	select {
	case resp := <-ch:
		if !resp.OK {
			return errors.New(resp.Error)
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-ctx.Done():
		m.pendingMu.Lock()
		delete(m.pending, id)
		m.pendingMu.Unlock()
		return ctx.Err()
	case <-m.done:
		return ErrMuxClosed
	}
}

func (m *Mux) allocStreamID() uint32 {
	return m.nextStreamID.Add(2) - 2
}

func (m *Mux) registerStream(id uint32) *Stream {
	ctx, cancel := context.WithCancel(m.ctx)
	st := &Stream{
		id:        id,
		mux:       m,
		ctx:       ctx,
		cancel:    cancel,
		dataCh:    make(chan []byte, streamBufDepth),
		stderrCh:  make(chan []byte, streamBufDepth),
		sigCh:     make(chan string, 8),
		closedCh:  make(chan struct{}),
		exitReady: make(chan struct{}),
	}
	m.streamsMu.Lock()
	m.streams[id] = st
	m.streamsMu.Unlock()
	return st
}

func (m *Mux) getStream(id uint32) *Stream {
	m.streamsMu.Lock()
	st := m.streams[id]
	m.streamsMu.Unlock()
	return st
}

func (m *Mux) removeStream(id uint32) {
	m.streamsMu.Lock()
	delete(m.streams, id)
	m.streamsMu.Unlock()
}

// OpenStream opens a new multiplexed stream with the given JSON descriptor.
func (m *Mux) OpenStream(openMeta any) (*Stream, error) {
	payload, err := json.Marshal(openMeta)
	if err != nil {
		return nil, err
	}
	id := m.allocStreamID()
	st := m.registerStream(id)
	if err := m.writeFrame(id, FrameStreamOpen, payload); err != nil {
		m.removeStream(id)
		st.cancel()
		return nil, err
	}
	return st, nil
}

// Stream is a multiplexed bidirectional channel over a Mux.
type Stream struct {
	id     uint32
	mux    *Mux
	ctx    context.Context
	cancel context.CancelFunc

	dataCh   chan []byte
	stderrCh chan []byte
	sigCh    chan string

	readBuf []byte

	closeOnce sync.Once
	closedCh  chan struct{}

	exitOnce  sync.Once
	exitReady chan struct{}
	exitCode  int
	exitErr   string
}

func (s *Stream) ID() uint32                  { return s.id }
func (s *Stream) Context() context.Context    { return s.ctx }
func (s *Stream) Signals() <-chan string      { return s.sigCh }
func (s *Stream) StderrChunks() <-chan []byte { return s.stderrCh }

func (s *Stream) pushData(b []byte) {
	select {
	case s.dataCh <- b:
	case <-s.closedCh:
	case <-s.ctx.Done():
	}
}

func (s *Stream) pushStderr(b []byte) {
	select {
	case s.stderrCh <- b:
	case <-s.closedCh:
	case <-s.ctx.Done():
	}
}

func (s *Stream) pushSignal(sig string) {
	select {
	case s.sigCh <- sig:
	default:
	}
}

func (s *Stream) remoteClose(code int, errMsg string) {
	s.exitOnce.Do(func() {
		s.exitCode = code
		s.exitErr = errMsg
		close(s.exitReady)
	})
	s.closeOnce.Do(func() {
		close(s.closedCh)
		s.cancel()
	})
}

// Read implements io.Reader over incoming FrameStreamData payloads.
func (s *Stream) Read(p []byte) (int, error) {
	if len(s.readBuf) > 0 {
		n := copy(p, s.readBuf)
		s.readBuf = s.readBuf[n:]
		return n, nil
	}
	select {
	case chunk := <-s.dataCh:
		n := copy(p, chunk)
		if n < len(chunk) {
			s.readBuf = chunk[n:]
		}
		return n, nil
	case <-s.closedCh:
		// Drain any buffered data before returning EOF.
		select {
		case chunk := <-s.dataCh:
			n := copy(p, chunk)
			if n < len(chunk) {
				s.readBuf = chunk[n:]
			}
			return n, nil
		default:
			return 0, io.EOF
		}
	}
}

// Write implements io.Writer, chunking large writes within maxFramePayload.
func (s *Stream) Write(p []byte) (int, error) {
	const chunkLimit = 256 << 10
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > chunkLimit {
			n = chunkLimit
		}
		if err := s.mux.writeFrame(s.id, FrameStreamData, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (s *Stream) WriteStderr(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	return s.mux.writeFrame(s.id, FrameStreamStderr, p)
}

func (s *Stream) SendSignal(sig string) error {
	return s.mux.writeFrame(s.id, FrameStreamSignal, mustJSON(streamSignalPayload{Sig: sig}))
}

// CloseWithExit sends a FrameStreamClose frame carrying exit status and closes
// the local stream.
func (s *Stream) CloseWithExit(code int, errMsg string) error {
	var err error
	s.closeOnce.Do(func() {
		err = s.mux.writeFrame(s.id, FrameStreamClose, mustJSON(streamClosePayload{Code: code, Error: errMsg}))
		close(s.closedCh)
		s.cancel()
	})
	s.mux.removeStream(s.id)
	return err
}

func (s *Stream) Close() error {
	return s.CloseWithExit(0, "")
}

// WaitExit blocks until the remote peer sends FrameStreamClose or ctx expires.
func (s *Stream) WaitExit(ctx context.Context) (int, string, error) {
	select {
	case <-s.exitReady:
		return s.exitCode, s.exitErr, nil
	case <-ctx.Done():
		return -1, "", ctx.Err()
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
