package host

import (
	"errors"
	"fmt"
	"io"
	"jijm/internal/model"
	"sync"
)

const (
	defaultFrameStreamPending = 1 << 20
	defaultFrameStreamFrame   = 192 << 10
)

type Frame struct {
	Cols, Rows int
	Data       []byte
	Closed     bool
	ExitCode   *int
	Error      string
}

type frameChunk struct {
	data       []byte
	cols, rows int
}

type FrameStream struct {
	conn Conn

	pendingLimit int
	frameLimit   int

	mu           sync.Mutex
	cond         *sync.Cond
	pending      []frameChunk
	pendingBytes int
	cols         int
	rows         int
	sentCols     int
	sentRows     int
	closed       bool
	detached     bool
	endSent      bool
	sentSize     bool
	gotResize    bool
	exitCode     *int
	errText      string
	wake         func()

	done      chan struct{}
	endOnce   sync.Once
	closeOnce sync.Once
}

func NewFrameStream(conn Conn, cols, rows int) *FrameStream {
	return newFrameStream(conn, cols, rows, defaultFrameStreamPending, defaultFrameStreamFrame)
}

func newFrameStream(conn Conn, cols, rows, pendingLimit, frameLimit int) *FrameStream {
	if pendingLimit <= 0 {
		pendingLimit = defaultFrameStreamPending
	}
	if frameLimit <= 0 {
		frameLimit = defaultFrameStreamFrame
	}
	s := &FrameStream{
		conn:         conn,
		pendingLimit: pendingLimit,
		frameLimit:   frameLimit,
		cols:         cols,
		rows:         rows,
		done:         make(chan struct{}),
	}
	s.cond = sync.NewCond(&s.mu)
	if notifier, ok := conn.(interface {
		SetResizeHook(func(cols, rows uint16))
	}); ok {
		notifier.SetResizeHook(func(cols, rows uint16) {
			s.noteSize(int(cols), int(rows))
		})
	}
	if resizer, ok := conn.(FrameResizer); ok {
		resizer.BindFrameSize(s.noteSize)
	}
	if sized, ok := conn.(interface{ Size() (uint16, uint16) }); ok {
		c, r := sized.Size()
		s.mu.Lock()
		if !s.gotResize && c > 0 && r > 0 {
			s.cols, s.rows = int(c), int(r)
		}
		s.mu.Unlock()
	}
	go s.readLoop()
	return s
}

func (s *FrameStream) Size() (cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

// SetWakeHook registers fn to be invoked off-lock whenever new bytes, a remote
// size notification, or stream completion becomes available to Frame().
func (s *FrameStream) SetWakeHook(fn func()) {
	s.mu.Lock()
	s.wake = fn
	shouldWake := fn != nil && !s.detached &&
		(s.pendingBytes > 0 || s.closed || (s.gotResize && (!s.sentSize || s.cols != s.sentCols || s.rows != s.sentRows)))
	s.mu.Unlock()
	if shouldWake {
		fn()
	}
}

func (s *FrameStream) Frame() (Frame, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.detached {
		return Frame{}, false
	}
	if len(s.pending) > 0 {
		chunk := &s.pending[0]
		n := min(len(chunk.data), s.frameLimit)
		data := make([]byte, n)
		copy(data, chunk.data[:n])
		chunk.data = chunk.data[n:]
		s.pendingBytes -= n
		cols, rows := chunk.cols, chunk.rows
		if len(chunk.data) == 0 {
			s.pending = s.pending[1:]
		}
		s.sentSize = true
		s.sentCols, s.sentRows = cols, rows
		s.cond.Broadcast()
		return Frame{Cols: cols, Rows: rows, Data: data}, true
	}
	if s.cols > 0 && s.rows > 0 && (!s.sentSize || s.cols != s.sentCols || s.rows != s.sentRows) {
		s.sentSize = true
		s.sentCols, s.sentRows = s.cols, s.rows
		return Frame{Cols: s.cols, Rows: s.rows}, true
	}
	if s.closed && !s.endSent {
		s.endSent = true
		s.sentSize = true
		s.sentCols, s.sentRows = s.cols, s.rows
		return Frame{Cols: s.cols, Rows: s.rows, Closed: true, ExitCode: cloneInt(s.exitCode), Error: s.errText}, true
	}
	return Frame{}, false
}

func (s *FrameStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	stopped := s.closed || s.detached
	s.mu.Unlock()
	if stopped {
		return 0, io.ErrClosedPipe
	}
	return s.conn.Write(p)
}

func (s *FrameStream) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > MaxTerminalCols || rows > MaxTerminalRows {
		return fmt.Errorf("host: terminal size %dx%d out of range", cols, rows)
	}
	s.mu.Lock()
	if s.closed || s.detached {
		s.mu.Unlock()
		return io.ErrClosedPipe
	}
	s.cols, s.rows = cols, rows
	s.mu.Unlock()
	return s.conn.Resize(cols, rows)
}

func (s *FrameStream) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.detached = true
		s.closed = true
		s.cond.Broadcast()
		s.mu.Unlock()
		s.endOnce.Do(func() { close(s.done) })
		_ = s.conn.Close()
	})
	return nil
}

func (s *FrameStream) Done() <-chan struct{} { return s.done }

func (s *FrameStream) readLoop() {
	buf := make([]byte, 32<<10)
	for {
		s.mu.Lock()
		for s.pendingBytes >= s.pendingLimit && !s.closed {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		room := s.pendingLimit - s.pendingBytes
		size := min(len(buf), room)
		s.mu.Unlock()

		n, err := s.conn.Read(buf[:size])

		s.mu.Lock()
		var wake func()
		if n > 0 && !s.closed {
			s.appendLocked(buf[:n], s.cols, s.rows)
			wake = s.wake
		}
		if err != nil {
			s.finishLocked(err)
			wake = s.wake
			s.mu.Unlock()
			if wake != nil {
				wake()
			}
			return
		}
		s.mu.Unlock()
		if wake != nil {
			wake()
		}
	}
}

func (s *FrameStream) appendLocked(data []byte, cols, rows int) {
	if len(data) == 0 {
		return
	}
	if n := len(s.pending); n > 0 {
		last := &s.pending[n-1]
		if last.cols == cols && last.rows == rows {
			last.data = append(last.data, data...)
			s.pendingBytes += len(data)
			return
		}
	}
	s.pending = append(s.pending, frameChunk{data: append([]byte(nil), data...), cols: cols, rows: rows})
	s.pendingBytes += len(data)
}

func (s *FrameStream) finishLocked(err error) {
	if s.closed {
		return
	}
	s.closed = true
	if err != nil && !errors.Is(err, io.EOF) {
		var closeErr *model.AttachCloseError
		if errors.As(err, &closeErr) {
			if closeErr.ExitCode != nil {
				code := int(*closeErr.ExitCode)
				s.exitCode = &code
			}
			if closeErr.Reason != "" {
				s.errText = closeErr.Reason
			}
		} else {
			s.errText = err.Error()
		}
	}
	s.cond.Broadcast()
	s.endOnce.Do(func() { close(s.done) })
}

func (s *FrameStream) noteSize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	s.mu.Lock()
	s.cols, s.rows = cols, rows
	s.gotResize = true
	wake := s.wake
	s.mu.Unlock()
	if wake != nil {
		wake()
	}
}

func cloneInt(v *int) *int {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}
