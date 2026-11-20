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

// Phase is one connection's state.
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

// ConnStatus summarizes both connections for the sidebar.
type ConnStatus struct {
	RPC    Phase
	Events Phase
	Err    error
}

// Connected reports whether both connections are up.
func (s ConnStatus) Connected() bool {
	return s.RPC == Connected && s.Events == Connected
}

// Handlers receive connection events. They run on a connection goroutine
// and must not touch UI values; a caller hands plain data to
// Window.Update instead (docs/architecture.md 10.3).
type Handlers struct {
	// OnSnapshot receives the events.subscribe snapshot, and every new
	// one after a reconnect. Reconnected is set after the first.
	OnSnapshot func(Snapshot)
	// OnEvent receives one "event" notification.
	OnEvent func(Event)
	// OnMissed receives a "missed" notification: the state must be
	// rebuilt from its terminals.
	OnMissed func(Missed)
	// OnStatus receives every connection state change.
	OnStatus func(ConnStatus)
}

// Options configures a Client. Zero values pick the defaults.
type Options struct {
	// Path is the hc executable. Empty means FindPath.
	Path string
	// Transport replaces `hc connect`; tests use in-memory pipes.
	Transport Transport
	// Backoff is the reconnect delay sequence. A successful connection
	// resets it.
	Backoff []time.Duration
	// HeartbeatTimeout reconnects the events connection when nothing is
	// read for this long. Zero uses the 45s default, three times hc's
	// 15s heartbeat; a negative value disables the watchdog.
	HeartbeatTimeout time.Duration
	// AttachHandshakeTimeout bounds one attach stream's connect and
	// handshake, so a half-open hc cannot block the caller forever. The
	// stream's own context still governs its lifetime afterwards. Zero
	// uses the 15s default; a negative value disables the bound.
	AttachHandshakeTimeout time.Duration
	// Logf receives protocol diagnostics, such as a malformed line.
	Logf func(format string, args ...any)
}

// defaultBackoff is docs/architecture.md 9.4: 0.5s, 1s, 2s, 5s, 10s,
// then 30s.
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

// Client keeps one RPC connection and one events connection alive,
// reconnecting both with exponential backoff.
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

// New creates a client. Call SetHandlers, then Start.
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

// SetHandlers installs the callbacks. Set it before Start; the fields are
// read by the connection goroutines.
func (c *Client) SetHandlers(h Handlers) {
	c.handlers = h
}

// Start launches the two connection supervisors. It returns at once: the
// terminal list arrives through OnSnapshot, and a missing or stopped hc
// through OnStatus.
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

// Close stops both connections. The hc connect child processes exit with
// the context, or are killed here.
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

// List calls terminal.list on the RPC connection. It returns
// ErrNotConnected instead of waiting while hc is unavailable; the caller's
// 30s reconcile tries again.
func (c *Client) List(ctx context.Context) (ListResult, error) {
	return c.list(ctx, struct{}{})
}

// ListByLabels includes retained finished terminals. A workflow must be
// able to find a launch after the program has already exited.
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

// Get returns one terminal's facts, live or finished.
func (c *Client) Get(ctx context.Context, address string) (Terminal, error) {
	var out Terminal
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalGet, params, &out)
	return out, err
}

// Read returns a terminal's screen plus lines of history above it.
func (c *Client) Read(ctx context.Context, address string, lines int) (ReadResult, error) {
	var out ReadResult
	params := struct {
		Terminal string `json:"terminal"`
		Lines    int    `json:"lines,omitempty"`
	}{Terminal: address, Lines: lines}
	err := c.call(ctx, MethodTerminalRead, params, &out)
	return out, err
}

// Send pastes text and presses Enter. blocked is reported as hc's
// RPCError with kind "blocked"; the GUI never forces a blocked program
// (docs/architecture.md 5.3).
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

// Keys presses named keys, such as enter, esc, up, down or ctrl+c.
func (c *Client) Keys(ctx context.Context, address string, keys ...string) (KeysResult, error) {
	var out KeysResult
	params := struct {
		Terminal string   `json:"terminal"`
		Keys     []string `json:"keys"`
	}{Terminal: address, Keys: keys}
	err := c.call(ctx, MethodTerminalKeys, params, &out)
	return out, err
}

// Interrupt presses the program's stop key and reports what happened.
func (c *Client) Interrupt(ctx context.Context, address string) (InterruptResult, error) {
	var out InterruptResult
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalInterrupt, params, &out)
	return out, err
}

// Run starts a terminal, optionally through a template, and reports the
// address that later calls use (docs/architecture.md 4.4).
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

// Kill ends a terminal's program: hangup, then terminate, then kill. It
// returns the terminal as hc observed it at the end.
func (c *Client) Kill(ctx context.Context, address string) (Terminal, error) {
	var out Terminal
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalKill, params, &out)
	return out, err
}

// Rm removes a finished terminal. hc rejects a live one with an RPCError
// whose data kind is "live", so Kill comes first.
func (c *Client) Rm(ctx context.Context, address string) (RemoveResult, error) {
	var out RemoveResult
	params := struct {
		Terminal string `json:"terminal"`
	}{Terminal: address}
	err := c.call(ctx, MethodTerminalRm, params, &out)
	return out, err
}

// Machines returns the remotes this core has added, with their line now.
func (c *Client) Machines(ctx context.Context) ([]MachineView, error) {
	var out struct {
		Machines []MachineView `json:"machines"`
	}
	if err := c.call(ctx, MethodMachineList, struct{}{}, &out); err != nil {
		return nil, err
	}
	return out.Machines, nil
}

// call sends one request on the RPC connection. The connection may be
// replaced by a reconnect between calls; take it under the lock each time.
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

		// The snapshot is handed to OnSnapshot on the read loop, before
		// the events that follow it, so the UI never applies an event and
		// then overwrites it with an older snapshot.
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

// subscribe sends events.subscribe and hands its snapshot to onSnapshot
// from the read loop, in wire order.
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
		// The read loop's lastFrame is the liveness signal; no state
		// change is needed here.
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

// connError includes the end of hc's stderr, so "hc connect exited" in the
// sidebar says why when the core is not running.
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

// backoff returns the reconnect delays in order and then repeats the last
// one. Reset starts over after a successful connection.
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
