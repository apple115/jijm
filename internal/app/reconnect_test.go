package app

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/hc"
)

// hcReconnectTransport is a minimal hc core for reconnect tests. It answers
// terminal.run, terminal.kill, terminal.rm and events.subscribe, and records
// each call in order so a test can see which client made it.
type hcReconnectTransport struct {
	mu     sync.Mutex
	events []string
}

func (t *hcReconnectTransport) record(event string) {
	t.mu.Lock()
	t.events = append(t.events, event)
	t.mu.Unlock()
}

func (t *hcReconnectTransport) snapshot() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.events...)
}

func (t *hcReconnectTransport) Connect(context.Context) (io.ReadWriteCloser, error) {
	client, server := net.Pipe()
	go t.serve(server)
	return &recordingConn{Conn: client, transport: t}, nil
}

// recordingConn notes when the client side of a connection closes.
type recordingConn struct {
	net.Conn
	transport *hcReconnectTransport
	once      sync.Once
}

func (c *recordingConn) Close() error {
	c.once.Do(func() { c.transport.record("close") })
	return c.Conn.Close()
}

func (t *hcReconnectTransport) serve(conn net.Conn) {
	defer conn.Close()
	dec := json.NewDecoder(conn)
	for {
		var req struct {
			ID     *uint64         `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := dec.Decode(&req); err != nil {
			return
		}
		var params struct {
			Terminal string `json:"terminal"`
		}
		_ = json.Unmarshal(req.Params, &params)
		var result any
		switch req.Method {
		case hc.MethodTerminalRun:
			t.record("run")
			result = map[string]any{"address": "t1", "state": "live"}
		case hc.MethodTerminalKill:
			t.record("kill " + params.Terminal)
			result = map[string]any{"address": params.Terminal, "state": "finished"}
		case hc.MethodTerminalRm:
			t.record("rm " + params.Terminal)
			result = map[string]any{"removed": params.Terminal}
		case hc.MethodEventsSubscribe:
			result = map[string]any{"seq": 1, "terminals": []any{}}
		default:
			if req.ID == nil {
				continue
			}
			result = map[string]any{}
		}
		if req.ID == nil {
			continue
		}
		line, err := json.Marshal(struct {
			JSONRPC string `json:"jsonrpc"`
			ID      uint64 `json:"id"`
			Result  any    `json:"result"`
		}{"2.0", *req.ID, result})
		if err != nil {
			return
		}
		if _, err := conn.Write(append(line, '\n')); err != nil {
			return
		}
	}
}

// waitHCConnected waits until the client's RPC connection answers, so a
// test's first RPC does not race the supervisor.
func waitHCConnected(t *testing.T, c *hc.Client) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := c.List(context.Background()); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the test hc client did not connect")
		}
		time.Sleep(time.Millisecond)
	}
}

// drainReconnect runs the reconnect's UI callbacks until it installs the
// new client.
func drainReconnect(t *testing.T, a *App, posted <-chan func()) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for a.hcReconnecting {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the reconnect never installed the new client")
		}
	}
}

// TestReconnectEndsShellThroughOldClient: changing the hc path must end the
// live shell replaced by that path change while the old client is still
// open; the new server never created its address, so its Kill/Rm would leak
// the shell.
func TestReconnectEndsShellThroughOldClient(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	// The live shell uses a.hc, as it does in production.
	a.shell.rpc = nil

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	transport := &hcReconnectTransport{}
	old := hc.New(hc.Options{Transport: transport})
	old.Start(ctx)
	a.hc = old
	t.Cleanup(old.Close)

	// The shell starts through a.hc, so wait until its RPC connection is up;
	// otherwise Run can lose to superviseRPC and fail with ErrNotConnected.
	waitHCConnected(t, old)

	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address
	if address != "t1" {
		t.Fatalf("shell address %q, want t1", address)
	}

	// A canceled run context keeps startHCClient from dialing the real hc.
	stopped, stop := context.WithCancel(context.Background())
	stop()
	a.runCtx = stopped
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }

	a.reconnectHC()
	drainReconnect(t, a, posted)

	events := transport.snapshot()
	kill := slices.Index(events, "kill "+address)
	rm := slices.Index(events, "rm "+address)
	closed := slices.Index(events, "close")
	if kill < 0 || rm < 0 {
		t.Fatalf("the old shell was not ended through the old client: %v", events)
	}
	if closed >= 0 && (kill > closed || rm > closed) {
		t.Fatalf("the old client closed before cleanup: %v", events)
	}
	if a.hc == old {
		t.Fatal("reconnect kept the old client")
	}
	if a.shell.address != "" || a.shell.phase != shellIdle {
		t.Fatalf("reconnect left shell address=%q phase=%d", a.shell.address, a.shell.phase)
	}
}

// TestReconnectDoesNotBlockTheUIThreadWhileAShellStarts: a path change is
// a UI callback, and a Run in flight can hold it for its whole deadline.
// reconnectHC must return at once, keep the guard on while the old terminal
// is being ended, refuse to start a new shell meanwhile, and clear the
// guard once the new client is installed.
func TestReconnectDoesNotBlockTheUIThreadWhileAShellStarts(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"

	// A canceled run context keeps startHCClient from dialing the real hc.
	stopped, stop := context.WithCancel(context.Background())
	stop()
	a.runCtx = stopped
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }

	release := h.blockRuns()
	a.selectInspectorTab(inspectorShell)
	h.waitRunEntered()

	started := time.Now()
	a.reconnectHC()
	if elapsed := time.Since(started); elapsed > 250*time.Millisecond {
		t.Fatalf("reconnectHC blocked the UI thread for %v with a start in flight", elapsed)
	}
	if !a.hcReconnecting {
		t.Fatal("the guard was not active while the old start was running")
	}
	if a.shell.phase != shellIdle || a.shell.address != "" {
		t.Fatalf("reconnect left shell address=%q phase=%d", a.shell.address, a.shell.phase)
	}

	// Neither the tab nor a restart may attach a shell to the dying
	// client while the switch is in flight.
	a.ensureShell()
	a.startShell()
	a.restartShell()
	if a.shell.phase != shellIdle {
		t.Fatalf("a shell started during the switch: phase=%d", a.shell.phase)
	}

	// The start answers only now; its cancelled goroutine ends its own
	// terminal and the reconnect then installs the new client.
	release()
	drainReconnect(t, a, posted)
	if a.hc == nil {
		t.Fatal("reconnect did not install a client")
	}
	if a.shell.address != "" || a.shell.phase != shellIdle {
		t.Fatalf("a shell attached to the dying client: address=%q phase=%d",
			a.shell.address, a.shell.phase)
	}

	// The guard is gone: a shell starts again.
	a.startShell()
	if a.shell.phase != shellStarting {
		t.Fatalf("the guard still blocks a shell: phase=%d", a.shell.phase)
	}
}

// TestReconnectSwapsClientsWithoutLateOrEarlyRPCs: the old shell's Kill and
// Rm go through the old client before it closes, none reach it afterwards,
// none reach the new client before it exists, and the shell starts on the
// new client once the guard clears.
func TestReconnectSwapsClientsWithoutLateOrEarlyRPCs(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	// The live shell uses a.hc, as it does in production.
	a.shell.rpc = nil

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	oldTransport := &hcReconnectTransport{}
	old := hc.New(hc.Options{Transport: oldTransport})
	old.Start(ctx)
	a.hc = old
	t.Cleanup(old.Close)
	waitHCConnected(t, old)

	// The client the reconnect installs speaks the same test protocol, so
	// its RPCs are visible too.
	newTransport := &hcReconnectTransport{}
	newClient := hc.New(hc.Options{Transport: newTransport})
	a.newHC = func(string) *hc.Client { return newClient }
	a.runCtx = ctx
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }

	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address

	a.reconnectHC()
	if !a.hcReconnecting {
		t.Fatal("the guard is not active during the switch")
	}
	if a.hc != old {
		t.Fatal("the new client exists before the old one closed")
	}
	// Nothing may reach the new client while there is no new client.
	if events := newTransport.snapshot(); len(events) != 0 {
		t.Fatalf("the new client got %v before it existed", events)
	}
	drainReconnect(t, a, posted)

	events := oldTransport.snapshot()
	closed := slices.Index(events, "close")
	if closed < 0 {
		t.Fatalf("the old client was not closed: %v", events)
	}
	for _, want := range []string{"kill " + address, "rm " + address} {
		at := slices.Index(events, want)
		if at < 0 || at > closed {
			t.Fatalf("%s was not sent through the old client before close: %v", want, events)
		}
	}
	for _, event := range events[closed+1:] {
		if event == "run" || strings.HasPrefix(event, "kill ") || strings.HasPrefix(event, "rm ") {
			t.Fatalf("the old client got %q after close: %v", event, events)
		}
	}
	if a.hc != newClient {
		t.Fatal("reconnect did not install the new client")
	}
	if a.hcReconnecting {
		t.Fatal("the guard was not cleared")
	}

	// The shell starts on the new client now.
	waitHCConnected(t, newClient)
	a.ensureShell()
	h.waitFor("shell live on the new client", func() bool { return a.shell.phase == shellLive })
	if !slices.Contains(newTransport.snapshot(), "run") {
		t.Fatalf("the shell did not run on the new client: %v", newTransport.snapshot())
	}
}
