package app

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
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
	connectDeadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := old.List(context.Background()); err == nil {
			break
		}
		if time.Now().After(connectDeadline) {
			t.Fatal("the test hc client did not connect")
		}
		time.Sleep(time.Millisecond)
	}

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

	a.reconnectHC()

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
