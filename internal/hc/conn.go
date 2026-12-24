package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

const maxMessage = 16 << 20

type rpcConn struct {
	rwc      io.ReadWriteCloser
	onNotify func(method string, params json.RawMessage)

	writeMu sync.Mutex
	nextID  atomic.Uint64

	pendingMu sync.Mutex
	pending   map[uint64]*pendingCall

	done      chan struct{}
	closeOnce sync.Once
	errMu     sync.Mutex
	err       error

	lastFrame atomic.Int64

	logf func(format string, args ...any)
}

func newRPCConn(rwc io.ReadWriteCloser, onNotify func(string, json.RawMessage), logf func(string, ...any)) *rpcConn {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	c := &rpcConn{
		rwc:      rwc,
		onNotify: onNotify,
		pending:  make(map[uint64]*pendingCall),
		done:     make(chan struct{}),
		logf:     logf,
	}
	go c.readLoop()
	return c
}

func (c *rpcConn) Done() <-chan struct{} { return c.done }

func (c *rpcConn) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}

func (c *rpcConn) LastFrame() time.Time {
	return time.Unix(0, c.lastFrame.Load())
}

func (c *rpcConn) readLoop() {
	scanner := bufio.NewScanner(c.rwc)
	scanner.Buffer(make([]byte, 64*1024), maxMessage)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg wireResponse
		if err := json.Unmarshal(line, &msg); err != nil {

			c.logf("hc: skipping malformed message: %v", err)
			continue
		}
		c.lastFrame.Store(time.Now().UnixNano())
		if msg.Method != "" {
			if c.onNotify != nil {
				c.onNotify(msg.Method, msg.Params)
			}
			continue
		}
		if msg.ID == nil {
			continue
		}
		c.pendingMu.Lock()
		call := c.pending[*msg.ID]
		delete(c.pending, *msg.ID)
		c.pendingMu.Unlock()
		if call != nil {

			// line is read. events.subscribe uses this to hand its

			if call.onResponse != nil {
				call.onResponse(&msg)
			}
			call.ch <- &msg
		}
	}
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	c.close(err)
}

type pendingCall struct {
	ch         chan *wireResponse
	onResponse func(*wireResponse)
}

func (c *rpcConn) Call(ctx context.Context, method string, params, out any) error {
	return c.call(ctx, method, params, out, nil)
}

func (c *rpcConn) CallWithResponse(ctx context.Context, method string, params any, onResponse func(*wireResponse)) error {
	return c.call(ctx, method, params, nil, onResponse)
}

func (c *rpcConn) call(ctx context.Context, method string, params, out any, onResponse func(*wireResponse)) error {
	select {
	case <-c.done:
		return c.Err()
	default:
	}

	id := c.nextID.Add(1)
	ch := make(chan *wireResponse, 1)
	c.pendingMu.Lock()
	c.pending[id] = &pendingCall{ch: ch, onResponse: onResponse}
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	line, err := json.Marshal(wireRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("hc: encode %s: %w", method, err)
	}
	line = append(line, '\n')

	c.writeMu.Lock()
	_, err = c.rwc.Write(line)
	c.writeMu.Unlock()
	if err != nil {
		c.close(fmt.Errorf("hc: write %s: %w", method, err))
		return err
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.Err()
	case resp := <-ch:
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("hc: decode %s result: %w", method, err)
			}
		}
		return nil
	}
}

func (c *rpcConn) close(err error) {
	c.closeOnce.Do(func() {
		if err == nil {
			err = errors.New("hc: connection closed")
		}
		c.errMu.Lock()
		c.err = err
		c.errMu.Unlock()
		close(c.done)
		_ = c.rwc.Close()
	})
}

func (c *rpcConn) closeWith(reason error) {
	c.close(reason)
}
