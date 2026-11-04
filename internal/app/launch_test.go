package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"jijm/internal/hc"
)

// fakeHC speaks the hc line protocol for the launch path: events and
// terminal.list answer a snapshot, terminal.run reports a missing template
// then accepts a direct command, and get/send answer readiness and the
// first message.
type fakeHC struct {
	calls chan string
}

func (f *fakeHC) Connect(context.Context) (io.ReadWriteCloser, error) {
	client, server := net.Pipe()
	go f.serve(server)
	return client, nil
}

func (f *fakeHC) serve(conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      uint64          `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return
		}
		f.calls <- req.Method
		switch req.Method {
		case "events.subscribe":
			f.respond(conn, req.ID, map[string]any{"seq": 1, "terminals": []any{}})
		case "terminal.list":
			f.respond(conn, req.ID, map[string]any{"seq": 1, "terminals": []any{}})
		case "terminal.run":
			var params struct {
				Argv []string `json:"argv"`
			}
			_ = json.Unmarshal(req.Params, &params)
			if len(params.Argv) > 0 && strings.HasPrefix(params.Argv[0], "jijm-") {
				f.respondError(conn, req.ID, "not_found")
				continue
			}
			f.respond(conn, req.ID, map[string]any{
				"address": "t5", "state": "live", "cwd": "/tmp",
				"created_ms": 1, "cols": 80, "rows": 24, "screen": "exact",
				"labels": map[string]string{"jijm.run": "0123456789abcdef"},
				"argv":   params.Argv,
			})
		case "terminal.get":
			f.respond(conn, req.ID, map[string]any{
				"address": "t5", "state": "live", "reported": true,
				"cwd": "/tmp", "created_ms": 1, "cols": 80, "rows": 24,
				"screen": "exact", "labels": map[string]string{},
				"status": map[string]any{"state": "idle"},
			})
		case "terminal.send":
			f.respond(conn, req.ID, map[string]any{"turn": 1, "status": "working", "started": true})
		default:
			f.respondError(conn, req.ID, "unexpected")
		}
	}
}

func (f *fakeHC) respond(conn net.Conn, id uint64, result any) {
	raw, _ := json.Marshal(result)
	line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": json.RawMessage(raw)})
	_, _ = conn.Write(append(line, '\n'))
}

func (f *fakeHC) respondError(conn net.Conn, id uint64, message string) {
	line, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32000, "message": message},
	})
	_, _ = conn.Write(append(line, '\n'))
}

func TestSendWithoutRunStartsAgentAndSendsFirstMessage(t *testing.T) {
	fake := &fakeHC{calls: make(chan string, 32)}
	client := hc.New(hc.Options{
		Path:             "fake-hc",
		Transport:        fake,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.Start(ctx)
	defer client.Close()

	a := New("")
	a.hc = client
	a.send("hello there")

	if len(a.chat) != 1 || !a.chat[0].User || a.chat[0].Text != "hello there" {
		t.Fatalf("chat %+v", a.chat)
	}

	// The template is tried, then the direct agent, then readiness, then
	// the first message.
	counts := map[string]int{}
	deadline := time.After(3 * time.Second)
	for counts["terminal.send"] == 0 {
		select {
		case call := <-fake.calls:
			counts[call]++
		case <-deadline:
			t.Fatalf("calls %v", counts)
		}
	}
	if counts["terminal.run"] != 2 || counts["terminal.get"] < 1 {
		t.Fatalf("calls %v", counts)
	}
}
