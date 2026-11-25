package hc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// attachParams is the terminal.attach request the framed server checks.
type attachParams struct {
	Terminal            string `json:"terminal"`
	Cols                uint16 `json:"cols"`
	Rows                uint16 `json:"rows"`
	History             uint   `json:"history"`
	Observe             bool   `json:"observe"`
	ResizeNotifications bool   `json:"resize_notifications"`
}

// serveAttachHandshake answers hello in line mode, then reads the framed
// attach request. It fails the test and returns false when the order or
// the parameters are wrong.
func serveAttachHandshake(t *testing.T, c *fakeConn) (attachParams, bool) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	req, err := c.read()
	_ = c.SetReadDeadline(time.Time{})
	if err != nil {
		t.Errorf("handshake: read hello: %v", err)
		return attachParams{}, false
	}
	if req.Method != "hello" {
		t.Errorf("first message = %q, want hello", req.Method)
		return attachParams{}, false
	}
	params, _ := req.Params.(map[string]any)
	if params["framed"] != true {
		t.Errorf("hello framed = %v, want true", params["framed"])
		return attachParams{}, false
	}
	if err := c.respond(helloJSONRPCID, map[string]any{
		"framed": true, "generation": 1, "version": "0.1.17",
		"core":    map[string]any{"id": "fake", "name": "fake"},
		"methods": []string{}, "features": []string{"framed", "attach"},
	}); err != nil {
		t.Errorf("handshake: reply hello: %v", err)
		return attachParams{}, false
	}

	channel, kind, payload, err := serverReadFrame(t, c)
	if err != nil {
		t.Errorf("handshake: read attach: %v", err)
		return attachParams{}, false
	}
	if channel != 0 || kind != frameData {
		t.Errorf("attach request frame = channel %d kind %d, want 0/0", channel, kind)
		return attachParams{}, false
	}
	var req2 wireRequest
	if err := json.Unmarshal(payload, &req2); err != nil {
		t.Errorf("handshake: decode attach: %v", err)
		return attachParams{}, false
	}
	if req2.Method != "terminal.attach" {
		t.Errorf("framed method = %q, want terminal.attach", req2.Method)
		return attachParams{}, false
	}
	raw, _ := json.Marshal(req2.Params)
	var p attachParams
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Errorf("handshake: decode attach params: %v", err)
		return attachParams{}, false
	}
	return p, true
}

// replyAttach sends the framed attach reply on channel 0.
func replyAttach(t *testing.T, c *fakeConn, result any) bool {
	t.Helper()
	payload, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      uint64 `json:"id"`
		Result  any    `json:"result"`
	}{"2.0", attachJSONRPCID, result})
	if err != nil {
		t.Errorf("encode attach reply: %v", err)
		return false
	}
	if err := writeFrame(c.Conn, 0, frameData, payload); err != nil {
		t.Errorf("write attach reply: %v", err)
		return false
	}
	return true
}

func replyAttachError(t *testing.T, c *fakeConn, message string) bool {
	t.Helper()
	payload, err := json.Marshal(struct {
		JSONRPC string    `json:"jsonrpc"`
		ID      uint64    `json:"id"`
		Error   *RPCError `json:"error"`
	}{"2.0", attachJSONRPCID, &RPCError{Code: -32000, Message: message}})
	if err != nil {
		t.Errorf("encode attach error: %v", err)
		return false
	}
	if err := writeFrame(c.Conn, 0, frameData, payload); err != nil {
		t.Errorf("write attach error: %v", err)
		return false
	}
	return true
}

func serverData(t *testing.T, c *fakeConn, channel uint32, s string) bool {
	t.Helper()
	if err := writeFrame(c.Conn, channel, frameData, []byte(s)); err != nil {
		t.Errorf("write DATA: %v", err)
		return false
	}
	return true
}

func serverReadFrame(t *testing.T, c *fakeConn) (uint32, byte, []byte, error) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	channel, kind, payload, err := readFrame(c.reader)
	_ = c.SetReadDeadline(time.Time{})
	return channel, kind, payload, err
}

// expectCredit reads one CREDIT frame and checks its amount.
func expectCredit(t *testing.T, c *fakeConn, want uint32) bool {
	t.Helper()
	channel, kind, payload, err := serverReadFrame(t, c)
	if err != nil {
		t.Errorf("read CREDIT: %v", err)
		return false
	}
	if channel != 1 || kind != frameCredit || len(payload) != 4 {
		t.Errorf("frame = channel %d kind %d len %d, want CREDIT on channel 1", channel, kind, len(payload))
		return false
	}
	if got := binary.LittleEndian.Uint32(payload); got != want {
		t.Errorf("CREDIT = %d, want %d", got, want)
		return false
	}
	return true
}

// drain reads the client's frames until it closes, so the server side never
// closes the stream early.
func drain(c *fakeConn) {
	_, _ = io.Copy(io.Discard, c.reader)
}

func TestAttachHandshakeAndData(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	transport := newFakeTransport(func(_ int, c *fakeConn) {
		p, ok := serveAttachHandshake(t, c)
		if !ok {
			return
		}
		if p.Terminal != "t7" || p.Cols != 80 || p.Rows != 24 || p.History != 10 || p.Observe {
			t.Errorf("attach params = %+v", p)
			return
		}
		if !replyAttach(t, c, map[string]any{
			"channel": 1, "resize_notifications": false,
			"terminal": map[string]any{"cols": 80, "rows": 24},
		}) {
			return
		}
		if !serverData(t, c, 1, "first") {
			return
		}
		if !expectCredit(t, c, 5) {
			return
		}
		if !serverData(t, c, 1, "second") {
			return
		}
		if !expectCredit(t, c, 6) {
			return
		}
		drain(c)
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24, History: 10})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer st.Close()
	if st.Channel() != 1 {
		t.Errorf("channel = %d, want 1", st.Channel())
	}
	if cols, rows := st.Size(); cols != 80 || rows != 24 {
		t.Errorf("size = %dx%d, want 80x24", cols, rows)
	}

	first := make([]byte, 5)
	if _, err := io.ReadFull(st, first); err != nil {
		t.Fatalf("read first paint: %v", err)
	}
	if string(first) != "first" {
		t.Fatalf("first paint = %q", first)
	}
	second := make([]byte, 6)
	if _, err := io.ReadFull(st, second); err != nil {
		t.Fatalf("read live bytes: %v", err)
	}
	if string(second) != "second" {
		t.Fatalf("live bytes = %q", second)
	}
}

func TestAttachCloseReason(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	transport := newFakeTransport(func(_ int, c *fakeConn) {
		if _, ok := serveAttachHandshake(t, c); !ok {
			return
		}
		if !replyAttach(t, c, map[string]any{"channel": 1, "terminal": map[string]any{"cols": 80, "rows": 24}}) {
			return
		}
		if !serverData(t, c, 1, "bye") {
			return
		}
		_ = writeFrame(c.Conn, 1, frameClose, []byte(`{"reason":"exited","exit_code":3,"signal":null}`))
		drain(c)
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}

	bye := make([]byte, 3)
	if _, err := io.ReadFull(st, bye); err != nil {
		t.Fatalf("read before CLOSE: %v", err)
	}
	if string(bye) != "bye" {
		t.Fatalf("read = %q", bye)
	}

	select {
	case <-st.Done():
	case <-ctx.Done():
		t.Fatal("timed out waiting for CLOSE")
	}
	var closeErr *AttachCloseError
	if !errors.As(st.Err(), &closeErr) {
		t.Fatalf("Err() = %v, want *AttachCloseError", st.Err())
	}
	if closeErr.Reason != "exited" || closeErr.ExitCode == nil || *closeErr.ExitCode != 3 {
		t.Errorf("close reason = %+v", closeErr)
	}
	if _, err := st.Read(make([]byte, 1)); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Errorf("Read after CLOSE = %v", err)
	}
}

func TestAttachResize(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	transport := newFakeTransport(func(_ int, c *fakeConn) {
		p, ok := serveAttachHandshake(t, c)
		if !ok {
			return
		}
		if p.Observe {
			t.Error("observe = true, want false")
			return
		}
		if !replyAttach(t, c, map[string]any{
			"channel": 1, "resize_notifications": true,
			"terminal": map[string]any{"cols": 80, "rows": 24},
		}) {
			return
		}

		channel, kind, payload, err := serverReadFrame(t, c)
		if err != nil {
			t.Errorf("read RESIZE: %v", err)
			return
		}
		if channel != 1 || kind != frameResize || len(payload) != 4 {
			t.Errorf("frame = channel %d kind %d len %d, want RESIZE", channel, kind, len(payload))
			return
		}
		if cols, rows := binary.LittleEndian.Uint16(payload[0:2]), binary.LittleEndian.Uint16(payload[2:4]); cols != 120 || rows != 40 {
			t.Errorf("RESIZE = %dx%d, want 120x40", cols, rows)
			return
		}

		var remote [4]byte
		binary.LittleEndian.PutUint16(remote[0:2], 132)
		binary.LittleEndian.PutUint16(remote[2:4], 43)
		if err := writeFrame(c.Conn, 1, frameResize, remote[:]); err != nil {
			t.Errorf("write RESIZE: %v", err)
			return
		}
		if !serverData(t, c, 1, "x") {
			return
		}
		_, _, _, _ = readFrame(c.reader) // the CREDIT for "x"
		drain(c)
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer st.Close()
	if !st.ResizeNotifications() {
		t.Error("ResizeNotifications = false, want true")
	}

	var hookSize atomic.Value
	st.SetResizeHook(func(cols, rows uint16) {
		hookSize.Store([2]uint16{cols, rows})
	})
	if err := st.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}

	buf := make([]byte, 1)
	if _, err := st.Read(buf); err != nil {
		t.Fatalf("read after RESIZE: %v", err)
	}
	// The hook runs on the reader goroutine before "x" reaches Read, so it
	// has run by now.
	if got := hookSize.Load(); got == nil || got.([2]uint16) != [2]uint16{132, 43} {
		t.Errorf("resize hook = %v, want [132 43]", got)
	}
	select {
	case size := <-st.ResizeChan():
		if size != [2]uint16{132, 43} {
			t.Errorf("ResizeChan = %v", size)
		}
	default:
		t.Error("ResizeChan has no size")
	}
	if cols, rows := st.Size(); cols != 132 || rows != 43 {
		t.Errorf("Size = %dx%d, want 132x43", cols, rows)
	}
}

func TestAttachObserveIsReadOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	transport := newFakeTransport(func(_ int, c *fakeConn) {
		p, ok := serveAttachHandshake(t, c)
		if !ok {
			return
		}
		if !p.Observe || !p.ResizeNotifications {
			t.Errorf("params = %+v, want observe and resize_notifications", p)
			return
		}
		if !replyAttach(t, c, map[string]any{"channel": 1, "resize_notifications": true, "terminal": map[string]any{"cols": 80, "rows": 24}}) {
			return
		}
		drain(c)
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24, Observe: true})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer st.Close()
	if _, err := st.Write([]byte("ls\n")); !errors.Is(err, ErrObserveOnly) {
		t.Errorf("Write = %v, want ErrObserveOnly", err)
	}
	if err := st.Resize(100, 30); !errors.Is(err, ErrObserveOnly) {
		t.Errorf("Resize = %v, want ErrObserveOnly", err)
	}
}

func TestAttachResizeNotificationsWithoutObserve(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	transport := newFakeTransport(func(_ int, c *fakeConn) {
		p, ok := serveAttachHandshake(t, c)
		if !ok {
			return
		}
		if p.Observe || !p.ResizeNotifications {
			t.Errorf("params = %+v, want resize_notifications without observe", p)
			return
		}
		if !replyAttach(t, c, map[string]any{"channel": 1, "resize_notifications": true, "terminal": map[string]any{"cols": 80, "rows": 24}}) {
			return
		}
		drain(c)
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24, ResizeNotifications: true})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer st.Close()
}

func TestAttachErrorReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	transport := newFakeTransport(func(_ int, c *fakeConn) {
		if _, ok := serveAttachHandshake(t, c); !ok {
			return
		}
		if !replyAttachError(t, c, "no terminal t9") {
			return
		}
		drain(c)
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	_, err := client.Attach(ctx, "t9", AttachOptions{Cols: 80, Rows: 24})
	if err == nil {
		t.Fatal("Attach succeeded, want error")
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || !strings.Contains(err.Error(), "no terminal t9") {
		t.Errorf("Attach error = %v, want the RPC error", err)
	}
}

// Like ExecTransport's CommandContext, this transport stays alive only while
// its Connect context does. A successful handshake must not cancel that context.
func TestAttachHandshakeKeepsTransportContextAlive(t *testing.T) {
	base := newFakeTransport(func(_ int, c *fakeConn) {
		if _, ok := serveAttachHandshake(t, c); !ok {
			return
		}
		if !replyAttach(t, c, map[string]any{"channel": 1}) {
			return
		}
		drain(c)
	})
	var transportCtx context.Context
	transport := &fakeTransport{dial: func(ctx context.Context) (io.ReadWriteCloser, error) {
		transportCtx = ctx
		conn, err := base.Connect(ctx)
		if err == nil {
			context.AfterFunc(ctx, func() { _ = conn.Close() })
		}
		return conn, err
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := New(Options{Transport: transport, AttachHandshakeTimeout: 50 * time.Millisecond})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := transportCtx.Err(); err != nil {
		t.Fatalf("successful Attach canceled its transport: %v", err)
	}
	select {
	case <-transportCtx.Done():
		t.Fatalf("handshake deadline ended the live transport: %v", transportCtx.Err())
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := st.Write([]byte("still connected")); err != nil {
		t.Fatalf("input after handshake: %v", err)
	}
	cancel()
	select {
	case <-st.Done():
	case <-time.After(time.Second):
		t.Fatal("stream lifetime cancellation did not end the stream")
	}
}

func TestAttachConnectTimeout(t *testing.T) {
	transport := &fakeTransport{dial: func(ctx context.Context) (io.ReadWriteCloser, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	client := New(Options{Transport: transport, AttachHandshakeTimeout: 20 * time.Millisecond})
	_, err := client.Attach(context.Background(), "t7", AttachOptions{Cols: 80, Rows: 24})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("connect timeout = %v, want deadline exceeded", err)
	}
}

// TestAttachHandshakeTimeoutAndRetry: a core that accepts the connection but
// never answers the handshake must not block Attach forever, and the same
// client must be able to attach once the core answers.
func TestAttachHandshakeTimeoutAndRetry(t *testing.T) {
	transport := newFakeTransport(func(n int, c *fakeConn) {
		if n == 1 {
			// Read the hello, then never answer it.
			drain(c)
			return
		}
		if _, ok := serveAttachHandshake(t, c); !ok {
			return
		}
		if !replyAttach(t, c, map[string]any{
			"channel": 1, "terminal": map[string]any{"cols": 80, "rows": 24},
		}) {
			return
		}
		drain(c)
	})

	client := New(Options{
		Path:                   "fake-hc",
		Transport:              transport,
		AttachHandshakeTimeout: 100 * time.Millisecond,
	})
	ctx := context.Background()

	start := time.Now()
	if _, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Attach with a half-open core = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Attach took %s, want the handshake bound", elapsed)
	}

	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach after the timeout: %v", err)
	}
	defer st.Close()
	if st.Channel() != 1 {
		t.Fatalf("channel = %d, want 1", st.Channel())
	}
}

func TestAttachCloseIsIdempotent(t *testing.T) {
	base := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	closed := make(chan struct{})
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		defer close(closed)
		if _, ok := serveAttachHandshake(t, c); !ok {
			return
		}
		if !replyAttach(t, c, map[string]any{"channel": 1, "terminal": map[string]any{"cols": 80, "rows": 24}}) {
			return
		}
		channel, kind, payload, err := serverReadFrame(t, c)
		if err != nil {
			t.Errorf("read CLOSE: %v", err)
			return
		}
		if channel != 1 || kind != frameClose || len(payload) != 0 {
			t.Errorf("frame = channel %d kind %d len %d, want empty CLOSE", channel, kind, len(payload))
		}
		if _, _, _, err := readFrame(c.reader); err == nil {
			t.Error("a second CLOSE frame arrived; Close is not idempotent")
		}
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	select {
	case <-st.Done():
	case <-ctx.Done():
		t.Fatal("Done did not close")
	}
	if err := st.Err(); err != nil {
		t.Errorf("Err after Close = %v, want nil", err)
	}
	if _, err := st.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("Read after Close = %v, want io.EOF", err)
	}
	if _, err := st.Write([]byte("x")); !errors.Is(err, ErrStreamClosed) {
		t.Errorf("Write after Close = %v, want ErrStreamClosed", err)
	}

	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("server did not see the stream end")
	}
	waitGoroutines(t, base+1)
}

func TestAttachContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	transport := newFakeTransport(func(_ int, c *fakeConn) {
		if _, ok := serveAttachHandshake(t, c); !ok {
			return
		}
		if !replyAttach(t, c, map[string]any{"channel": 1, "terminal": map[string]any{"cols": 80, "rows": 24}}) {
			return
		}
		drain(c)
	})

	client := New(Options{Path: "fake-hc", Transport: transport})
	st, err := client.Attach(ctx, "t7", AttachOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	cancel()

	select {
	case <-st.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done did not close after cancel")
	}
	if !errors.Is(st.Err(), context.Canceled) {
		t.Errorf("Err = %v, want context.Canceled", st.Err())
	}
	if _, err := st.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Errorf("Read = %v, want context.Canceled", err)
	}
	st.Close()
}

func waitGoroutines(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := runtime.NumGoroutine()
		if got <= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines = %d, want at most %d", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRealHCAttach exercises a real core: it starts a temporary terminal,
// attaches, reads its first paint, writes a line, and removes it. It is
// skipped unless JIJM_REAL_HC=1.
func TestRealHCAttach(t *testing.T) {
	if os.Getenv("JIJM_REAL_HC") == "" {
		t.Skip("set JIJM_REAL_HC=1 to attach a real hc terminal")
	}
	path := FindPath()
	if path == "" {
		t.Skip("hc is not installed")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	name := fmt.Sprintf("jijm-attach-%d", os.Getpid())
	out, err := exec.CommandContext(ctx, path, "run", "--bg", "--json", "--name", name,
		"sh", "-c", "echo jijm-attach-ready; exec cat").Output()
	if err != nil {
		t.Fatalf("hc run: %v", err)
	}
	var run struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal(out, &run); err != nil || run.Address == "" {
		t.Fatalf("hc run output %q: %v", out, err)
	}
	defer func() {
		_ = exec.Command(path, "kill", run.Address).Run()
		time.Sleep(300 * time.Millisecond)
		_ = exec.Command(path, "rm", run.Address).Run()
	}()

	client := New(Options{Path: path})
	st, err := client.Attach(ctx, run.Address, AttachOptions{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("Attach %s: %v", run.Address, err)
	}
	defer st.Close()
	if cols, rows := st.Size(); cols != 100 || rows != 30 {
		t.Logf("attach size = %dx%d (requested 100x30)", cols, rows)
	}

	first, err := readUntil(ctx, st, "jijm-attach-ready")
	if err != nil {
		t.Fatalf("read first paint (%q): %v", first, err)
	}
	if _, err := st.Write([]byte("echo jijm-attach-write\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	echoed, err := readUntil(ctx, st, "jijm-attach-write")
	if err != nil {
		t.Fatalf("read echo (%q): %v", echoed, err)
	}
	t.Logf("attached %s: %d bytes before write, %d after", run.Address, len(first), len(echoed))
}

// readUntil reads until want appears or the stream ends.
func readUntil(ctx context.Context, st *AttachStream, want string) (string, error) {
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := st.Read(buf)
			b.Write(buf[:n])
			if strings.Contains(b.String(), want) {
				done <- result{b.String(), nil}
				return
			}
			if err != nil {
				done <- result{b.String(), err}
				return
			}
		}
	}()
	select {
	case r := <-done:
		return r.text, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
