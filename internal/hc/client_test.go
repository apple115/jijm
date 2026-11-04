package hc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeTransport returns in-memory connections; each dial starts a server
// goroutine that speaks the same line protocol as hc.
type fakeTransport struct {
	dial func(ctx context.Context) (io.ReadWriteCloser, error)
}

func (f *fakeTransport) Connect(ctx context.Context) (io.ReadWriteCloser, error) {
	return f.dial(ctx)
}

type fakeConn struct {
	net.Conn
	reader *bufio.Reader
	write  sync.Mutex
}

func newFakeTransport(handler func(n int, c *fakeConn)) *fakeTransport {
	var calls atomic.Int32
	return &fakeTransport{dial: func(context.Context) (io.ReadWriteCloser, error) {
		client, server := net.Pipe()
		n := int(calls.Add(1))
		go func() {
			defer server.Close()
			handler(n, &fakeConn{Conn: server, reader: bufio.NewReader(server)})
		}()
		return client, nil
	}}
}

func (c *fakeConn) read() (wireRequest, error) {
	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		return wireRequest{}, err
	}
	var req wireRequest
	err = json.Unmarshal(line, &req)
	return req, err
}

func (c *fakeConn) send(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	_, err = c.Conn.Write(append(line, '\n'))
	return err
}

func (c *fakeConn) respond(id uint64, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return c.send(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      uint64          `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{"2.0", id, raw})
}

func (c *fakeConn) respondError(id uint64, code int, message string) error {
	return c.send(struct {
		JSONRPC string   `json:"jsonrpc"`
		ID      uint64   `json:"id"`
		Error   RPCError `json:"error"`
	}{"2.0", id, RPCError{Code: code, Message: message}})
}

func (c *fakeConn) notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.send(struct {
		JSONRPC string          `json:"jsonrpc"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}{"2.0", method, raw})
}

func testTerminal(address string) Terminal {
	return Terminal{
		Address: address,
		State:   "live",
		Labels: map[string]string{
			"jijm.run":  "0123456789abcdef",
			"jijm.kind": "claude",
		},
		Status:   &Status{State: "working"},
		Reported: true,
	}
}

func waitValue[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func waitStatus(t *testing.T, ch <-chan ConnStatus, want func(ConnStatus) bool) ConnStatus {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case st := <-ch:
			if want(st) {
				return st
			}
		case <-deadline:
			t.Fatal("timed out waiting for connection status")
		}
	}
}

func TestClientListSubscribeAndEvents(t *testing.T) {
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodTerminalList:
				_ = c.respond(req.ID, map[string]any{
					"seq":       1,
					"terminals": []Terminal{testTerminal("t7")},
				})
			case MethodEventsSubscribe:
				_ = c.respond(req.ID, map[string]any{
					"seq":       1,
					"terminals": []Terminal{testTerminal("t7")},
				})
				_ = c.notify("heartbeat", map[string]any{"seq": 2})
				_ = c.notify("event", map[string]any{
					"seq":      3,
					"type":     "status",
					"terminal": "t7",
					"data": map[string]any{
						"status":   map[string]any{"state": "done"},
						"reported": true,
					},
				})
				_ = c.notify("missed", map[string]any{
					"seq":       4,
					"terminals": []Terminal{testTerminal("t7")},
				})
			}
		}
	})

	snapshots := make(chan Snapshot, 4)
	events := make(chan Event, 4)
	missed := make(chan Missed, 4)
	statuses := make(chan ConnStatus, 64)

	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	client.SetHandlers(Handlers{
		OnSnapshot: func(s Snapshot) { snapshots <- s },
		OnEvent:    func(ev Event) { events <- ev },
		OnMissed:   func(m Missed) { missed <- m },
		OnStatus:   func(st ConnStatus) { statuses <- st },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	snap := waitValue(t, snapshots, "snapshot")
	if snap.Seq != 1 || len(snap.Terminals) != 1 || snap.Terminals[0].Address != "t7" {
		t.Fatalf("snapshot %+v", snap)
	}
	if snap.Reconnected {
		t.Fatal("first snapshot marked reconnected")
	}
	waitStatus(t, statuses, func(st ConnStatus) bool { return st.Connected() })

	var list ListResult
	deadline := time.Now().Add(2 * time.Second)
	for {
		var err error
		list, err = client.List(ctx)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal.list: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(list.Terminals) != 1 || list.Terminals[0].Address != "t7" {
		t.Fatalf("list %+v", list)
	}

	ev := waitValue(t, events, "event")
	if ev.Seq != 3 || ev.Type != "status" || ev.Terminal != "t7" {
		t.Fatalf("event %+v", ev)
	}
	state := StateFrom(1, snap.Terminals).Apply(ev)
	if state.Terminals["t7"].Status.State != "done" {
		t.Fatalf("event not applied: %+v", state.Terminals["t7"])
	}

	m := waitValue(t, missed, "missed")
	if m.Seq != 4 || len(m.Terminals) != 1 {
		t.Fatalf("missed %+v", m)
	}
}

func TestSnapshotComesBeforeFollowingEvent(t *testing.T) {
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodTerminalList:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodEventsSubscribe:
				_ = c.respond(req.ID, map[string]any{
					"seq":       1,
					"terminals": []Terminal{testTerminal("t7")},
				})
				_ = c.notify("event", map[string]any{
					"seq":      2,
					"type":     "status",
					"terminal": "t7",
					"data":     map[string]any{"status": map[string]any{"state": "done"}},
				})
			}
		}
	})

	order := make(chan string, 2)
	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
	})
	client.SetHandlers(Handlers{
		OnSnapshot: func(Snapshot) { order <- "snapshot" },
		OnEvent:    func(Event) { order <- "event" },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	if got := waitValue(t, order, "first handler"); got != "snapshot" {
		t.Fatalf("first handler was %q, want snapshot", got)
	}
	if got := waitValue(t, order, "second handler"); got != "event" {
		t.Fatalf("second handler was %q, want event", got)
	}
}

func TestClientReconnectsEvents(t *testing.T) {
	var subscribes atomic.Int32
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodTerminalList:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodEventsSubscribe:
				n := subscribes.Add(1)
				_ = c.respond(req.ID, map[string]any{
					"seq":       1,
					"terminals": []Terminal{testTerminal(fmt.Sprintf("t%d", n))},
				})
				if n == 1 {
					// Drop the first events connection after its
					// snapshot, as a core restart does.
					return
				}
			}
		}
	})

	snapshots := make(chan Snapshot, 4)
	statuses := make(chan ConnStatus, 64)
	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	client.SetHandlers(Handlers{
		OnSnapshot: func(s Snapshot) { snapshots <- s },
		OnStatus:   func(st ConnStatus) { statuses <- st },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	first := waitValue(t, snapshots, "first snapshot")
	if first.Reconnected {
		t.Fatal("first snapshot marked reconnected")
	}
	second := waitValue(t, snapshots, "second snapshot")
	if !second.Reconnected {
		t.Fatal("second snapshot not marked reconnected")
	}
	if got := second.Terminals[0].Address; got != "t2" {
		t.Fatalf("second snapshot terminal %q", got)
	}
	waitStatus(t, statuses, func(st ConnStatus) bool { return st.RPC == Connected && st.Events == Connected })
}

func TestClientHeartbeatWatchdogReconnects(t *testing.T) {
	var subscribes atomic.Int32
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodTerminalList:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodEventsSubscribe:
				subscribes.Add(1)
				_ = c.respond(req.ID, map[string]any{
					"seq":       1,
					"terminals": []Terminal{testTerminal("t7")},
				})
				// Stay silent: no heartbeat.
			}
		}
	})

	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: 120 * time.Millisecond,
		Logf:             t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	deadline := time.Now().Add(3 * time.Second)
	for subscribes.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("events connection did not reconnect after a silent heartbeat")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClientListRPCError(t *testing.T) {
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodTerminalList:
				_ = c.respondError(req.ID, -32601, "method not found")
			case MethodEventsSubscribe:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			}
		}
	})

	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err := client.List(ctx)
		if errors.Is(err, ErrNotConnected) {
			if time.Now().After(deadline) {
				t.Fatal("rpc never connected")
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("want RPCError, got %v", err)
		}
		if !strings.Contains(rpcErr.Error(), "method not found") {
			t.Fatalf("error %q", rpcErr.Error())
		}
		return
	}
}

func TestClientKillAndRm(t *testing.T) {
	params := make(chan map[string]any, 2)
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodTerminalList, MethodEventsSubscribe:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodTerminalKill:
				p, _ := req.Params.(map[string]any)
				params <- p
				if p["terminal"] == "gone" {
					_ = c.respondError(req.ID, -32000, "not_found")
					continue
				}
				term := testTerminal("t7")
				term.State = "finished"
				_ = c.respond(req.ID, term)
			case MethodTerminalRm:
				p, _ := req.Params.(map[string]any)
				params <- p
				_ = c.respond(req.ID, map[string]any{"removed": "t7"})
			}
		}
	})

	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	deadline := time.Now().Add(2 * time.Second)
	for {
		term, err := client.Kill(ctx, "t7")
		if errors.Is(err, ErrNotConnected) {
			if time.Now().After(deadline) {
				t.Fatal("rpc never connected")
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if err != nil || term.Address != "t7" || term.State != "finished" {
			t.Fatalf("kill = %+v, %v", term, err)
		}
		break
	}
	rm, err := client.Rm(ctx, "t7")
	if err != nil || rm.Removed != "t7" {
		t.Fatalf("rm = %+v, %v", rm, err)
	}
	for i, want := range []string{"t7", "t7"} {
		select {
		case p := <-params:
			if p["terminal"] != want {
				t.Fatalf("params %d = %+v, want terminal %q", i, p, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("call %d sent no params", i)
		}
	}
	if _, err := client.Kill(ctx, "gone"); err == nil {
		t.Fatal("missing terminal reported no error")
	} else {
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != -32000 {
			t.Fatalf("want RPCError not_found, got %v", err)
		}
	}
}

func TestListBeforeConnect(t *testing.T) {
	client := New(Options{Path: "fake-hc", Transport: &fakeTransport{}})
	if _, err := client.List(context.Background()); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("want ErrNotConnected, got %v", err)
	}
}

func TestBackoffSequence(t *testing.T) {
	b := newBackoff(nil)
	want := []time.Duration{
		500 * time.Millisecond,
		time.Second,
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	for i, d := range want {
		if got := b.Next(); got != d {
			t.Fatalf("step %d: got %s, want %s", i, got, d)
		}
	}
	b.Reset()
	if got := b.Next(); got != 500*time.Millisecond {
		t.Fatalf("after reset: %s", got)
	}
}

func TestConnectFailureReportsError(t *testing.T) {
	failing := &fakeTransport{dial: func(context.Context) (io.ReadWriteCloser, error) {
		return nil, errors.New("hc server is not running")
	}}
	statuses := make(chan ConnStatus, 4)
	client := New(Options{
		Path:      "fake-hc",
		Transport: failing,
		Backoff:   []time.Duration{time.Hour},
	})
	client.SetHandlers(Handlers{OnStatus: func(st ConnStatus) { statuses <- st }})
	client.Start(context.Background())
	defer client.Close()

	st := waitStatus(t, statuses, func(st ConnStatus) bool { return st.Err != nil })
	if st.RPC == Connected || st.Events == Connected {
		t.Fatalf("unexpected connected status %+v", st)
	}
	if !strings.Contains(st.Err.Error(), "not running") {
		t.Fatalf("error %v", st.Err)
	}
}

func TestControlMethodsEncodeAndDecode(t *testing.T) {
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodEventsSubscribe:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodTerminalList:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodTerminalRead:
				params := req.Params.(map[string]any)
				if params["terminal"] != "t7" || params["lines"] != float64(42) {
					_ = c.respondError(req.ID, -32602, "bad read params")
					continue
				}
				_ = c.respond(req.ID, map[string]any{
					"text": "hello", "complete": false, "how": "screen", "why": "working",
				})
			case MethodTerminalSend:
				params := req.Params.(map[string]any)
				if params["terminal"] != "t7" || params["text"] != "hi" {
					_ = c.respondError(req.ID, -32602, "bad send params")
					continue
				}
				_ = c.respond(req.ID, map[string]any{"turn": 3, "status": "working", "started": true})
			case MethodTerminalKeys:
				params := req.Params.(map[string]any)
				keys, _ := params["keys"].([]any)
				if params["terminal"] != "t7" || len(keys) != 2 || keys[0] != "enter" || keys[1] != "esc" {
					_ = c.respondError(req.ID, -32602, "bad keys params")
					continue
				}
				_ = c.respond(req.ID, map[string]any{"turn": 3, "status": "idle"})
			case MethodTerminalInterrupt:
				_ = c.respond(req.ID, map[string]any{"key": "esc", "outcome": "stopped"})
			case MethodTerminalRun:
				params := req.Params.(map[string]any)
				labels, _ := params["labels"].(map[string]any)
				argv, _ := params["argv"].([]any)
				if params["name"] != "w1" || params["no_parent"] != true ||
					labels["jijm.run"] != "0123456789abcdef" ||
					len(argv) != 2 || argv[0] != "jijm-claude" || argv[1] != "task" {
					_ = c.respondError(req.ID, -32602, "bad run params")
					continue
				}
				_ = c.respond(req.ID, map[string]any{
					"address": "t9", "state": "live", "cwd": "/x", "created_ms": 1,
					"cols": 80, "rows": 24, "screen": "exact", "labels": labels,
					"argv": argv, "first_message": map[string]any{"sent": true},
				})
			case MethodMachineList:
				_ = c.respond(req.ID, map[string]any{"machines": []map[string]any{{
					"name": "box", "target": "box.ts", "id": "id", "host": "box.local",
					"version": "0.1.17", "state": "connected",
				}}})
			default:
				_ = c.respondError(req.ID, -32601, "method not found")
			}
		}
	})

	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	ready := func() bool {
		_, err := client.List(ctx)
		return err == nil
	}
	deadline := time.Now().Add(2 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("client never became ready")
		}
		time.Sleep(5 * time.Millisecond)
	}

	read, err := client.Read(ctx, "t7", 42)
	if err != nil {
		t.Fatal(err)
	}
	if read.Text != "hello" || read.Complete || read.How != "screen" ||
		read.Why == nil || *read.Why != "working" {
		t.Fatalf("read %+v", read)
	}

	sent, err := client.Send(ctx, "t7", "hi", false)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Turn != 3 || sent.Status == nil || *sent.Status != "working" ||
		sent.Started == nil || !*sent.Started {
		t.Fatalf("send %+v", sent)
	}

	keys, err := client.Keys(ctx, "t7", "enter", "esc")
	if err != nil {
		t.Fatal(err)
	}
	if keys.Turn != 3 || keys.Status == nil || *keys.Status != "idle" {
		t.Fatalf("keys %+v", keys)
	}

	stopped, err := client.Interrupt(ctx, "t7")
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Key != "esc" || stopped.Outcome != "stopped" {
		t.Fatalf("interrupt %+v", stopped)
	}

	run, err := client.Run(ctx, RunSpec{
		Argv:     []string{"jijm-claude", "task"},
		Name:     "w1",
		Labels:   map[string]string{"jijm.run": "0123456789abcdef"},
		NoParent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Address != "t9" || run.FirstMessage == nil || !run.FirstMessage.Sent {
		t.Fatalf("run %+v", run)
	}

	machines, err := client.Machines(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(machines) != 1 || machines[0].Name != "box" || machines[0].State != "connected" {
		t.Fatalf("machines %+v", machines)
	}
}
