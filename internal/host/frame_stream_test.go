package host

import (
	"bytes"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/hc"
)

var _ Conn = (*hc.AttachStream)(nil)

type frameTestConn struct {
	mu      sync.Mutex
	chunks  [][]byte
	read    int
	err     error
	closed  bool
	written bytes.Buffer
	resizes [][2]int
	size    [2]uint16
	hook    func(cols, rows uint16)
	hookNow [2]uint16
	wake    chan struct{}
	done    chan struct{}

	closeOnce sync.Once
}

func newFrameTestConn(cols, rows int) *frameTestConn {
	return &frameTestConn{
		size: [2]uint16{uint16(cols), uint16(rows)},
		wake: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
}

func (c *frameTestConn) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *frameTestConn) push(text string) {
	c.mu.Lock()
	c.chunks = append(c.chunks, []byte(text))
	c.mu.Unlock()
	c.signal()
}

func (c *frameTestConn) end(err error) {
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
	c.signal()
}

func (c *frameTestConn) fireResize(cols, rows uint16) {
	c.mu.Lock()
	hook := c.hook
	c.mu.Unlock()
	if hook != nil {
		hook(cols, rows)
	}
}

func (c *frameTestConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.chunks) > 0 {
			chunk := c.chunks[0]
			n := copy(p, chunk)
			c.read += n
			if n == len(chunk) {
				c.chunks = c.chunks[1:]
			} else {
				c.chunks[0] = chunk[n:]
			}
			c.mu.Unlock()
			return n, nil
		}
		if c.err != nil {
			err := c.err
			c.err = nil
			c.mu.Unlock()
			return 0, err
		}
		if c.closed {
			c.mu.Unlock()
			return 0, io.EOF
		}
		c.mu.Unlock()
		select {
		case <-c.wake:
		case <-c.done:
		}
	}
}

func (c *frameTestConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, io.ErrClosedPipe
	}
	return c.written.Write(p)
}

func (c *frameTestConn) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resizes = append(c.resizes, [2]int{cols, rows})
	return nil
}

func (c *frameTestConn) Size() (uint16, uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size[0], c.size[1]
}

func (c *frameTestConn) SetResizeHook(fn func(cols, rows uint16)) {
	c.mu.Lock()
	c.hook = fn
	now := c.hookNow
	c.mu.Unlock()
	if now[0] > 0 && now[1] > 0 {
		fn(now[0], now[1])
	}
}

func (c *frameTestConn) Done() <-chan struct{} { return c.done }

func (c *frameTestConn) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
		c.signal()
	})
	return nil
}

func (c *frameTestConn) readBytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.read
}

func (c *frameTestConn) lastResize() ([2]int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.resizes) == 0 {
		return [2]int{}, false
	}
	return c.resizes[len(c.resizes)-1], true
}

func frameEventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFrameStreamBoundsPendingAndDrainsInOrder(t *testing.T) {
	const text = "abcdefghijklmnopqrst"
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 8, 4)
	defer s.Close()

	conn.push(text)
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.pendingBytes == 8 && conn.readBytes() == 8
	})
	time.Sleep(10 * time.Millisecond)
	if got := conn.readBytes(); got != 8 {
		t.Fatalf("reader consumed %d bytes past the pending bound", got)
	}

	var got []byte
	for len(got) < len(text) {
		frame, ok := s.Frame()
		if !ok {
			time.Sleep(time.Millisecond)
			continue
		}
		got = append(got, frame.Data...)
	}
	if string(got) != text {
		t.Fatalf("drained bytes = %q, want %q", got, text)
	}
}

func TestFrameStreamResizeBeforeFollowingData(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)
	defer s.Close()

	if err := s.Resize(100, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if got, ok := conn.lastResize(); !ok || got != [2]int{100, 40} {
		t.Fatalf("conn resize = %v (ok=%v), want 100x40", got, ok)
	}
	conn.fireResize(120, 30)
	conn.push("hi")
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pending) == 1
	})
	frame, ok := s.Frame()
	if !ok {
		t.Fatal("no frame")
	}
	if frame.Cols != 120 || frame.Rows != 30 {
		t.Fatalf("frame size = %dx%d, want 120x30", frame.Cols, frame.Rows)
	}
	if string(frame.Data) != "hi" {
		t.Fatalf("frame data = %q, want hi", frame.Data)
	}
}

func TestFrameStreamEOFAfterPendingBytes(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)
	defer s.Close()

	conn.push("hello")
	conn.end(io.EOF)
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.closed && s.pendingBytes == 5
	})

	frame, ok := s.Frame()
	if !ok || string(frame.Data) != "hello" || frame.Closed {
		t.Fatalf("data frame = %+v (ok=%v)", frame, ok)
	}
	frame, ok = s.Frame()
	if !ok || !frame.Closed || frame.ExitCode != nil || frame.Error != "" {
		t.Fatalf("close frame = %+v (ok=%v)", frame, ok)
	}
	if _, ok := s.Frame(); ok {
		t.Fatal("a closed stream produced a second close frame")
	}
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("Done did not close after EOF")
	}
}

func TestFrameStreamCloseCarriesExitFacts(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)
	defer s.Close()

	code := int32(7)
	conn.push("bye")
	conn.end(&hc.AttachCloseError{Reason: "程序已退出", ExitCode: &code})
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.closed && s.pendingBytes == 3
	})

	frame, ok := s.Frame()
	if !ok || string(frame.Data) != "bye" {
		t.Fatalf("data frame = %+v (ok=%v)", frame, ok)
	}
	frame, ok = s.Frame()
	if !ok || !frame.Closed || frame.ExitCode == nil || *frame.ExitCode != 7 || frame.Error != "程序已退出" {
		t.Fatalf("close frame = %+v (ok=%v)", frame, ok)
	}
	if _, ok := s.Frame(); ok {
		t.Fatal("a closed stream produced a second close frame")
	}
}

func TestFrameStreamInputAndDetach(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)

	if _, err := s.Write([]byte("ls\r")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := s.Resize(90, 30); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if got := conn.written.String(); got != "ls\r" {
		t.Fatalf("written = %q, want ls\\r", got)
	}
	if got, ok := conn.lastResize(); !ok || got != [2]int{90, 30} {
		t.Fatalf("resize = %v (ok=%v), want 90x30", got, ok)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, ok := s.Frame(); ok {
		t.Fatal("a detached stream produced a frame")
	}
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("Done did not close after Close")
	}
}

func TestFrameStreamKeepsSizeAtEachWrite(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)
	defer s.Close()

	conn.push("aa")
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.pendingBytes == 2
	})
	conn.fireResize(100, 40)
	conn.push("bb")
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.pendingBytes == 4
	})
	conn.fireResize(120, 30)
	conn.push("cc")
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.pendingBytes == 6
	})

	for _, want := range []struct {
		cols, rows int
		data       string
	}{
		{80, 24, "aa"},
		{100, 40, "bb"},
		{120, 30, "cc"},
	} {
		frame, ok := s.Frame()
		if !ok {
			t.Fatalf("no frame for %q", want.data)
		}
		if frame.Cols != want.cols || frame.Rows != want.rows || string(frame.Data) != want.data {
			t.Fatalf("frame = %dx%d %q, want %dx%d %q", frame.Cols, frame.Rows, frame.Data, want.cols, want.rows, want.data)
		}
	}
}

func TestFrameStreamHookBeforeSizeWins(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	conn.hookNow = [2]uint16{100, 40}
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)
	defer s.Close()

	frame, ok := s.Frame()
	if !ok {
		t.Fatal("no initial frame")
	}
	if frame.Cols != 100 || frame.Rows != 40 || len(frame.Data) != 0 {
		t.Fatalf("initial frame = %dx%d %q, want size-only 100x40", frame.Cols, frame.Rows, frame.Data)
	}
}

func TestFrameStreamLatestResizeAfterDataBecomesSizeFrame(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)
	defer s.Close()

	conn.push("aa")
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pending) == 1
	})
	frame, ok := s.Frame()
	if !ok || frame.Cols != 80 || frame.Rows != 24 || string(frame.Data) != "aa" {
		t.Fatalf("data frame = %+v (ok=%v)", frame, ok)
	}
	conn.fireResize(120, 30)
	frame, ok = s.Frame()
	if !ok || frame.Cols != 120 || frame.Rows != 30 || len(frame.Data) != 0 {
		t.Fatalf("size frame = %+v (ok=%v)", frame, ok)
	}
}

func TestFrameStreamWakeHookFiresOnDataResizeAndClose(t *testing.T) {
	conn := newFrameTestConn(80, 24)
	s := newFrameStream(conn, 80, 24, 1<<10, 1<<10)
	defer s.Close()

	// Buffer bytes before registering SetWakeHook to verify immediate catch-up wake.
	conn.push("pre")
	frameEventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.pendingBytes == 3
	})

	var wakes atomic.Int32
	woke := make(chan struct{}, 8)
	s.SetWakeHook(func() {
		// Call Frame inside wake to verify s.mu is never held when wake runs.
		_, _ = s.Frame()
		wakes.Add(1)
		select {
		case woke <- struct{}{}:
		default:
		}
	})

	awaitWake := func(label string) {
		t.Helper()
		select {
		case <-woke:
		case <-time.After(time.Second):
			t.Fatalf("wake did not fire for %s", label)
		}
	}

	awaitWake("buffered data on SetWakeHook")
	before := wakes.Load()

	conn.push("hello")
	awaitWake("incoming data")
	if wakes.Load() <= before {
		t.Fatalf("wake count did not increment on data")
	}

	before = wakes.Load()
	conn.fireResize(132, 42)
	awaitWake("remote resize")
	if wakes.Load() <= before {
		t.Fatalf("wake count did not increment on resize")
	}

	before = wakes.Load()
	conn.end(io.EOF)
	awaitWake("stream EOF")
	if wakes.Load() <= before {
		t.Fatalf("wake count did not increment on EOF")
	}
}
