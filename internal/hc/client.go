package hc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

type Phase int

const (
	Disconnected Phase = iota
	Connecting
	Connected
)

func (p Phase) String() string {
	switch p {
	case Connecting:
		return "connecting"
	case Connected:
		return "connected"
	default:
		return "disconnected"
	}
}

type ConnStatus struct {
	RPC    Phase
	Events Phase
	Err    error
}

func (s ConnStatus) Connected() bool {
	return s.RPC == Connected && s.Events == Connected
}

type Handlers struct {
	OnSnapshot func(Snapshot)

	OnEvent func(Event)

	OnMissed func(Missed)

	OnStatus func(ConnStatus)
}

type Options struct {
	Path string

	Transport Transport

	Backoff []time.Duration

	HeartbeatTimeout time.Duration

	AttachHandshakeTimeout time.Duration

	Logf func(format string, args ...any)
}

var defaultBackoff = []time.Duration{
	500 * time.Millisecond,
	time.Second,
	2 * time.Second,
	5 * time.Second,
	10 * time.Second,
	30 * time.Second,
}

const (
	defaultHeartbeatTimeout = 45 * time.Second
	defaultAttachHandshake  = 15 * time.Second
	subscribeTimeout        = 10 * time.Second
)

type Client struct {
	opts      Options
	transport Transport
	handlers  Handlers

	mu      sync.Mutex
	rpc     *rpcConn
	events  *rpcConn
	rpcPh   Phase
	evPh    Phase
	lastErr error
	started bool
	cancel  context.CancelFunc
}

func New(opts Options) *Client {
	if opts.Path == "" {
		opts.Path = FindPath()
	}
	if opts.HeartbeatTimeout == 0 {
		opts.HeartbeatTimeout = defaultHeartbeatTimeout
	}
	if opts.AttachHandshakeTimeout == 0 {
		opts.AttachHandshakeTimeout = defaultAttachHandshake
	}
	if len(opts.Backoff) == 0 {
		opts.Backoff = defaultBackoff
	}
	tr := opts.Transport
	if tr == nil && opts.Path != "" {
		tr = ExecTransport{Path: opts.Path}
	}
	return &Client{opts: opts, transport: tr}
}

func (c *Client) SetHandlers(h Handlers) {
	c.handlers = h
}

func (c *Client) Start(parent context.Context) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	ctx, cancel := context.WithCancel(parent)
	c.cancel = cancel
	c.mu.Unlock()

	if c.transport == nil {
		c.fail(ErrHCPath)
		return
	}
	go c.superviseRPC(ctx)
	go c.superviseEvents(ctx)
}

func (c *Client) Close() {
	c.mu.Lock()
	cancel := c.cancel
	rpc, events := c.rpc, c.events
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if rpc != nil {
		rpc.closeWith(errors.New("hc: client closed"))
	}
	if events != nil {
		events.closeWith(errors.New("hc: client closed"))
	}
}

func (c *Client) List(ctx context.Context) (ListResult, error) {
	return c.list(ctx, struct{}{})
}

func (c *Client) ListByLabels(ctx context.Context, labels map[string]string) (ListResult, error) {
	return c.list(ctx, struct {
		All    bool              `json:"all"`
		Labels map[string]string `json:"labels"`
	}{true, labels})
}

func (c *Client) list(ctx context.Context, params any) (ListResult, error) {
	var raw json.RawMessage
	if err := c.call(ctx, MethodTerminalList, params, &raw); err != nil {
		return ListResult{}, err
	}
	terminals, seq, err := decodeTerminals(raw)
	return ListResult{Seq: seq, Terminals: terminals}, err
}

func (c *Client) Get(ctx context.Context, address string) (Terminal, error) {
	var out Terminal
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalGet, params, &out)
	return out, err
}

func (c *Client) Read(ctx context.Context, address string, lines int) (ReadResult, error) {
	var out ReadResult
	params := struct {
		Terminal string `json:"terminal"`
		Lines    int    `json:"lines,omitempty"`
	}{Terminal: address, Lines: lines}
	err := c.call(ctx, MethodTerminalRead, params, &out)
	return out, err
}

func (c *Client) Send(ctx context.Context, address, text string, force bool) (SendResult, error) {
	var out SendResult
	params := struct {
		Terminal string `json:"terminal"`
		Text     string `json:"text"`
		Force    bool   `json:"force,omitempty"`
	}{Terminal: address, Text: text, Force: force}
	err := c.call(ctx, MethodTerminalSend, params, &out)
	return out, err
}

func (c *Client) Keys(ctx context.Context, address string, keys ...string) (KeysResult, error) {
	var out KeysResult
	params := struct {
		Terminal string   `json:"terminal"`
		Keys     []string `json:"keys"`
	}{Terminal: address, Keys: keys}
	err := c.call(ctx, MethodTerminalKeys, params, &out)
	return out, err
}

func (c *Client) Interrupt(ctx context.Context, address string) (InterruptResult, error) {
	var out InterruptResult
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalInterrupt, params, &out)
	return out, err
}

func (c *Client) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	var out RunResult
	params := struct {
		Env           map[string]string `json:"env,omitempty"`
		Argv          []string          `json:"argv,omitempty"`
		Name          string            `json:"name,omitempty"`
		Cwd           string            `json:"cwd,omitempty"`
		On            string            `json:"on,omitempty"`
		Labels        map[string]string `json:"labels,omitempty"`
		NoParent      bool              `json:"no_parent,omitempty"`
		OutliveParent bool              `json:"outlive_parent,omitempty"`
		Wait          bool              `json:"wait,omitempty"`
	}{
		Env:           spec.Env,
		Argv:          spec.Argv,
		Name:          spec.Name,
		Cwd:           spec.Cwd,
		On:            spec.On,
		Labels:        spec.Labels,
		NoParent:      spec.NoParent,
		OutliveParent: spec.OutliveParent,
		Wait:          spec.Wait,
	}
	err := c.call(ctx, MethodTerminalRun, params, &out)
	return out, err
}

func (c *Client) Kill(ctx context.Context, address string) (Terminal, error) {
	var out Terminal
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalKill, params, &out)
	return out, err
}

func (c *Client) Rm(ctx context.Context, address string) (RemoveResult, error) {
	var out RemoveResult
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalRm, params, &out)
	return out, err
}

func (c *Client) Machines(ctx context.Context) ([]MachineView, error) {
	var out struct {
		Machines []MachineView `json:"machines"`
	}
	if err := c.call(ctx, MethodMachineList, struct{}{}, &out); err != nil {
		return nil, err
	}
	return out.Machines, nil
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	c.mu.Lock()
	conn := c.rpc
	c.mu.Unlock()
	if conn == nil {
		return ErrNotConnected
	}
	return conn.Call(ctx, method, params, out)
}

func (c *Client) superviseRPC(ctx context.Context) {
	backoff := newBackoff(c.opts.Backoff)
	for {
		if ctx.Err() != nil {
			return
		}
		c.setRPCPhase(Connecting, nil)
		rwc, err := c.transport.Connect(ctx)
		if err != nil {
			c.setRPCPhase(Disconnected, err)
			if !sleep(ctx, backoff.Next()) {
				return
			}
			continue
		}
		conn := newRPCConn(rwc, nil, c.opts.Logf)
		c.mu.Lock()
		c.rpc = conn
		c.mu.Unlock()
		c.setRPCPhase(Connected, nil)
		backoff.Reset()

		<-conn.Done()
		err = connError(rwc, conn.Err())
		c.mu.Lock()
		if c.rpc == conn {
			c.rpc = nil
		}
		c.mu.Unlock()
		conn.closeWith(err)
		c.setRPCPhase(Disconnected, err)
		if !sleep(ctx, backoff.Next()) {
			return
		}
	}
}

func (c *Client) superviseEvents(ctx context.Context) {
	backoff := newBackoff(c.opts.Backoff)
	reconnected := false
	for {
		if ctx.Err() != nil {
			return
		}
		c.setEventsPhase(Connecting, nil)
		rwc, err := c.transport.Connect(ctx)
		if err != nil {
			c.setEventsPhase(Disconnected, err)
			if !sleep(ctx, backoff.Next()) {
				return
			}
			continue
		}
		conn := newRPCConn(rwc, c.dispatchNotification, c.opts.Logf)

		wasReconnected := reconnected
		err = c.subscribe(conn, ctx, func(snapshot Snapshot) {
			snapshot.Reconnected = wasReconnected
			if handler := c.handlers.OnSnapshot; handler != nil {
				handler(snapshot)
			}
		})
		if err != nil {
			closeErr := connError(rwc, err)
			conn.closeWith(closeErr)
			c.setEventsPhase(Disconnected, closeErr)
			if !sleep(ctx, backoff.Next()) {
				return
			}
			continue
		}

		c.mu.Lock()
		c.events = conn
		c.mu.Unlock()
		c.setEventsPhase(Connected, nil)
		backoff.Reset()
		reconnected = true
		if c.opts.HeartbeatTimeout > 0 {
			go c.watchHeartbeat(ctx, conn, c.opts.HeartbeatTimeout)
		}

		<-conn.Done()
		err = connError(rwc, conn.Err())
		c.mu.Lock()
		if c.events == conn {
			c.events = nil
		}
		c.mu.Unlock()
		conn.closeWith(err)
		c.setEventsPhase(Disconnected, err)
		if !sleep(ctx, backoff.Next()) {
			return
		}
	}
}

func (c *Client) subscribe(conn *rpcConn, ctx context.Context, onSnapshot func(Snapshot)) error {
	callCtx, cancel := context.WithTimeout(ctx, subscribeTimeout)
	defer cancel()

	var capture struct {
		mu  sync.Mutex
		err error
	}
	err := conn.CallWithResponse(callCtx, MethodEventsSubscribe, struct{}{}, func(resp *wireResponse) {
		if resp.Error != nil {
			return
		}
		snapshot, decodeErr := decodeSnapshot(resp.Result)
		if decodeErr != nil {
			capture.mu.Lock()
			capture.err = decodeErr
			capture.mu.Unlock()
			return
		}
		onSnapshot(snapshot)
	})
	if err != nil {
		return err
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	return capture.err
}

func (c *Client) dispatchNotification(method string, params json.RawMessage) {
	switch method {
	case "event":
		var p eventParams
		if err := json.Unmarshal(params, &p); err != nil {
			c.logf("hc: bad event notification: %v", err)
			return
		}
		if handler := c.handlers.OnEvent; handler != nil {
			handler(Event{Seq: p.Seq, Type: p.Type, Terminal: p.Terminal, Data: p.Data})
		}
	case "missed":
		terminals, seq, err := decodeTerminals(params)
		if err != nil {
			c.logf("hc: bad missed notification: %v", err)
			return
		}
		if handler := c.handlers.OnMissed; handler != nil {
			handler(Missed{Seq: seq, Terminals: terminals})
		}
	case "heartbeat":

	default:
		c.logf("hc: ignoring notification %q", method)
	}
}

func (c *Client) watchHeartbeat(ctx context.Context, conn *rpcConn, timeout time.Duration) {
	interval := timeout / 3
	if interval < 20*time.Millisecond {
		interval = 20 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-conn.Done():
			return
		case <-ticker.C:
			if time.Since(conn.LastFrame()) > timeout {
				conn.closeWith(fmt.Errorf("hc: no message for %s", timeout))
				return
			}
		}
	}
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	c.rpcPh = Disconnected
	c.evPh = Disconnected
	c.lastErr = err
	status := c.statusLocked()
	c.mu.Unlock()
	c.emitStatus(status)
}

func (c *Client) setRPCPhase(phase Phase, err error) {
	c.mu.Lock()
	c.rpcPh = phase
	c.updateErrLocked(err)
	status := c.statusLocked()
	c.mu.Unlock()
	c.emitStatus(status)
}

func (c *Client) setEventsPhase(phase Phase, err error) {
	c.mu.Lock()
	c.evPh = phase
	c.updateErrLocked(err)
	status := c.statusLocked()
	c.mu.Unlock()
	c.emitStatus(status)
}

func (c *Client) updateErrLocked(err error) {
	if err != nil {
		c.lastErr = err
	}
	if c.rpcPh == Connected && c.evPh == Connected {
		c.lastErr = nil
	}
}

func (c *Client) statusLocked() ConnStatus {
	return ConnStatus{RPC: c.rpcPh, Events: c.evPh, Err: c.lastErr}
}

func (c *Client) emitStatus(status ConnStatus) {
	if handler := c.handlers.OnStatus; handler != nil {
		handler(status)
	}
}

func (c *Client) logf(format string, args ...any) {
	if c.opts.Logf != nil {
		c.opts.Logf(format, args...)
	}
}

func connError(rwc io.ReadWriteCloser, err error) error {
	if err == nil {
		err = errors.New("hc: connection closed")
	}
	if tailer, ok := rwc.(stderrTailer); ok {
		if tail := strings.TrimSpace(tailer.StderrTail()); tail != "" {
			if i := strings.LastIndexByte(tail, '\n'); i >= 0 {
				tail = tail[i+1:]
			}
			return fmt.Errorf("%w: %s", err, tail)
		}
	}
	return err
}

type backoff struct {
	steps []time.Duration
	i     int
}

func newBackoff(steps []time.Duration) *backoff {
	if len(steps) == 0 {
		steps = defaultBackoff
	}
	return &backoff{steps: steps}
}

func (b *backoff) Next() time.Duration {
	d := b.steps[min(b.i, len(b.steps)-1)]
	if b.i < len(b.steps)-1 {
		b.i++
	}
	return d
}

func (b *backoff) Reset() { b.i = 0 }

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
