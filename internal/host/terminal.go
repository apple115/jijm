package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"jijm/internal/core"
	"jijm/internal/model"
	"sync"
	"time"
)

type Terminal = core.TerminalPort

type Conn = core.TerminalConn

type ExitInfo interface {
	Exit() (code int, hasCode bool, message string)
}

type FrameResizer interface {
	BindFrameSize(resize func(cols, rows int))
}

type TerminalAttachResult = model.TerminalAttachResult

type TerminalConnector = core.TerminalConnector

const (
	MaxTerminalCols = model.MaxTerminalCols
	MaxTerminalRows = model.MaxTerminalRows

	MaxTerminalRawBytes = model.MaxTerminalRawBytes

	DefaultTerminalCols = model.DefaultTerminalCols
	DefaultTerminalRows = model.DefaultTerminalRows
)

const remoteTermCallTimeout = 5 * time.Second

type FrameSource interface {
	SubscribeFrames(fn func(name string, data []byte)) (stop func())
}

var (
	ErrTerminalUnavailable = model.ErrTerminalUnavailable
)

func clampTerminalSize(cols, rows int) (int, int) {
	if cols <= 0 || rows <= 0 {
		return DefaultTerminalCols, DefaultTerminalRows
	}
	return min(cols, MaxTerminalCols), min(rows, MaxTerminalRows)
}

type terminalFrame struct {
	RunID    string `json:"run_id,omitempty"`
	Cols     int    `json:"cols,omitempty"`
	Rows     int    `json:"rows,omitempty"`
	Data     []byte `json:"data,omitempty"`
	Closed   bool   `json:"closed,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Error    string `json:"error,omitempty"`
}

type localTerminal struct {
	host *LocalHost
}

func (t localTerminal) Attach(ctx context.Context, target ProjectRef, cols, rows int) (Conn, error) {
	h := t.host
	if h == nil || h.terminal == nil {
		return nil, ErrNotReady
	}
	cols, rows = clampTerminalSize(cols, rows)
	address, err := h.terminal.TerminalAddress(ctx, target)
	if err != nil {
		return nil, err
	}
	if address == "" {
		return nil, ErrTerminalUnavailable
	}
	conn, err := h.terminal.AttachTerminal(ctx, target.Machine, address, cols, rows)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrTerminalUnavailable
	}
	return conn, nil
}

type remoteTerminal struct {
	host *RemoteHost
}

func (t remoteTerminal) Attach(ctx context.Context, target ProjectRef, cols, rows int) (Conn, error) {
	h := t.host
	if h == nil || h.link == nil {
		return nil, ErrNotReady
	}
	cols, rows = clampTerminalSize(cols, rows)
	family := "shell"
	runID := target.RunID
	if target.TerminalAddress != "" {
		family = "terminal"
		runID = ChatTerminalAddressPrefix + target.TerminalAddress
	} else if runID != "" {
		family = "terminal"
	}
	conn := newRemoteTermConn(h.link, family, runID)
	conn.subscribe()
	params := map[string]any{"cols": cols, "rows": rows}
	if runID != "" {
		params["run_id"] = runID
	}
	var result TerminalAttachResult
	if err := h.call(ctx, family+".attach", params, &result); err != nil {
		_ = conn.Close()
		return nil, terminalLinkError(err)
	}
	conn.setReady()

	conn.push(terminalFrame{Cols: result.Cols, Rows: result.Rows})
	return conn, nil
}

func terminalLinkError(err error) error {
	if err == nil {
		return nil
	}
	if coded, ok := err.(interface{ ErrorCode() string }); ok && coded.ErrorCode() == "unsupported" {
		return fmt.Errorf("%w: %v", ErrTerminalUnavailable, err)
	}
	return err
}

type remoteTermConn struct {
	link   Link
	family string
	runID  string

	sendMu sync.Mutex

	mu        sync.Mutex
	pending   []terminalFrame
	buf       []byte
	closed    bool
	broke     bool
	ready     bool
	exitErr   error
	frameSize func(cols, rows int)
	bound     chan struct{}
	wake      chan struct{}
	stop      func()
	done      chan struct{}
}

const remoteTermQueueMax = 256

func newRemoteTermConn(link Link, family, runID string) *remoteTermConn {
	return &remoteTermConn{
		link:   link,
		family: family,
		runID:  runID,
		bound:  make(chan struct{}),
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
}

func (c *remoteTermConn) subscribe() {
	src, ok := c.link.(FrameSource)
	if !ok {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	stop := src.SubscribeFrames(func(name string, data []byte) {
		if name != c.family+".frame" {
			return
		}
		var frame terminalFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			return
		}
		if frame.RunID != "" && frame.RunID != c.runID {
			return
		}
		c.push(frame)
	})
	c.stop = stop
	c.mu.Unlock()
}

func (c *remoteTermConn) setReady() {
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
}

func (c *remoteTermConn) BindFrameSize(resize func(cols, rows int)) {
	c.mu.Lock()
	if c.frameSize == nil {
		c.frameSize = resize
		close(c.bound)
	}
	c.mu.Unlock()
}

func (c *remoteTermConn) push(frame terminalFrame) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if frame.Closed {
		c.closed = true
		c.exitErr = terminalExitError(frame)
		stop := c.stop
		c.stop = nil
		c.mu.Unlock()
		if stop != nil {
			stop()
		}
		close(c.done)
		go func() { _ = c.call(c.family+".detach", c.detachParams()) }()
		return
	}
	if len(c.pending) >= remoteTermQueueMax {
		c.broke = true
		c.mu.Unlock()
		_ = c.Close()
		return
	}
	c.pending = append(c.pending, frame)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *remoteTermConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		if len(c.pending) > 0 {
			frame := c.pending[0]
			resize := c.frameSize
			if frame.Cols > 0 && frame.Rows > 0 && resize == nil {

				bound := c.bound
				c.mu.Unlock()
				select {
				case <-bound:
				case <-c.done:
				}
				continue
			}
			c.pending = c.pending[1:]
			c.mu.Unlock()
			if frame.Cols > 0 && frame.Rows > 0 {
				resize(frame.Cols, frame.Rows)
			}
			if len(frame.Data) == 0 {
				continue
			}
			c.mu.Lock()
			c.buf = frame.Data
			c.mu.Unlock()
			continue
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

func terminalExitError(frame terminalFrame) error {
	if frame.ExitCode != nil {
		return &terminalCloseError{reason: frame.Error, exitCode: frame.ExitCode}
	}
	if frame.Error != "" {
		return errors.New(frame.Error)
	}
	return nil
}

type terminalCloseError struct {
	reason   string
	exitCode *int
}

func (e *terminalCloseError) Error() string {
	if e.reason != "" {
		return e.reason
	}
	if e.exitCode != nil {
		return fmt.Sprintf("terminal exited with code %d", *e.exitCode)
	}
	return "terminal closed"
}

func (e *terminalCloseError) ExitCode() (int, bool) {
	if e.exitCode == nil {
		return 0, false
	}
	return *e.exitCode, true
}

func (c *remoteTermConn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exitErr
}

func (c *remoteTermConn) Exit() (int, bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exitErr == nil {
		return 0, false, ""
	}
	var closeErr *terminalCloseError
	if errors.As(c.exitErr, &closeErr) {
		if code, ok := closeErr.ExitCode(); ok {
			return code, true, closeErr.Error()
		}
		return 0, false, closeErr.Error()
	}
	return 0, false, c.exitErr.Error()
}

func (c *remoteTermConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	closed, ready := c.closed, c.ready
	c.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	data := append([]byte(nil), p...)
	if !ready {

		return len(p), nil
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	for len(data) > 0 {
		n := min(len(data), MaxTerminalRawBytes)
		if err := c.call(c.family+".raw", c.inputParams(data[:n])); err != nil {
			return 0, err
		}
		data = data[n:]
	}
	return len(p), nil
}

func (c *remoteTermConn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > MaxTerminalCols || rows > MaxTerminalRows {
		return nil
	}
	c.mu.Lock()
	closed, ready := c.closed, c.ready
	c.mu.Unlock()
	if closed || !ready {
		return nil
	}
	params := map[string]any{"cols": cols, "rows": rows}
	if c.runID != "" {
		params["run_id"] = c.runID
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.call(c.family+".resize", params)
}

func (c *remoteTermConn) inputParams(data []byte) map[string]any {
	params := map[string]any{"data": data}
	if c.runID != "" {
		params["run_id"] = c.runID
	}
	return params
}

func (c *remoteTermConn) call(method string, params any) error {
	ctx, cancel := context.WithTimeout(context.Background(), remoteTermCallTimeout)
	defer cancel()
	return c.link.Call(ctx, method, params, nil)
}

func (c *remoteTermConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.pending, c.buf = nil, nil
	stop := c.stop
	c.stop = nil
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	close(c.done)
	go func() { _ = c.call(c.family+".detach", c.detachParams()) }()
	return nil
}

func (c *remoteTermConn) detachParams() map[string]any {
	if c.runID == "" {
		return map[string]any{}
	}
	return map[string]any{"run_id": c.runID}
}

func (c *remoteTermConn) Done() <-chan struct{} { return c.done }
