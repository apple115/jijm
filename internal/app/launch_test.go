package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/hc"
)

// fakeHC speaks the hc line protocol for the launch path: terminal.run
// reports a missing template then accepts a direct command, and get/send
// answer readiness and the first message.
type fakeHC struct {
	calls chan string
	// argvs carries each terminal.run argv when a test sets it.
	argvs chan []string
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
			if f.argvs != nil {
				f.argvs <- params.Argv
			}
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

// fakeOrch records what the chat sends to the orchestrator.
type fakeOrch struct {
	turns      chan string
	images     chan []claude.Image
	interrupts int
}

func (f *fakeOrch) Turn(_ context.Context, text string, images ...claude.Image) error {
	if f.turns != nil {
		f.turns <- text
	}
	if f.images != nil {
		f.images <- images
	}
	return nil
}

func (f *fakeOrch) Interrupt(context.Context) error {
	f.interrupts++
	return nil
}

func (f *fakeOrch) Close() error                  { return nil }
func (f *fakeOrch) Events() <-chan claude.Message { return nil }

func TestSendQueuesForOrchestrator(t *testing.T) {
	a := New("")
	orch := &fakeOrch{turns: make(chan string, 1)}
	a.orch = orch

	a.send("hello there")

	if len(a.chat) != 1 || a.chat[0].Kind != ChatUser || a.chat[0].Text != "hello there" {
		t.Fatalf("chat %+v", a.chat)
	}
	if !a.orchWorking {
		t.Fatal("a queued turn should show the working spinner")
	}
	select {
	case got := <-orch.turns:
		if got != "hello there" {
			t.Fatalf("turn %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the orchestrator never received the turn")
	}
}

func TestLaunchTriesTemplateThenDirectAgent(t *testing.T) {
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

	// launch is called on the UI thread, which only runs once the
	// connection is up; wait for the same precondition here.
	readyBy := time.Now().Add(2 * time.Second)
	for {
		callCtx, callCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_, err := client.List(callCtx)
		callCancel()
		if err == nil {
			break
		}
		if time.Now().After(readyBy) {
			t.Fatalf("hc never connected: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	a := New("")
	a.hc = client
	a.launch(launchSpec{
		kind: "claude", name: "worker", cwd: "/tmp", task: "do it",
		runID: "0123456789abcdef",
	})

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

// startFakeHC starts an hc client over transport and waits until it answers.
func startFakeHC(t *testing.T, transport hc.Transport) *hc.Client {
	t.Helper()
	client := hc.New(hc.Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		client.Close()
	})
	client.Start(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for {
		callCtx, callCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_, err := client.List(callCtx)
		callCancel()
		if err == nil {
			return client
		}
		if time.Now().After(deadline) {
			t.Fatalf("hc never connected: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLaunchDirectCodexKeepsNoDaemon(t *testing.T) {
	fake := &fakeHC{calls: make(chan string, 32), argvs: make(chan []string, 8)}
	client := startFakeHC(t, fake)
	a := New("")
	a.hc = client
	a.launch(launchSpec{
		kind: "codex", name: "worker", cwd: "/tmp", task: "do it",
		runID: "0123456789abcdef",
	})

	var runs [][]string
	deadline := time.After(3 * time.Second)
	for sent := false; !sent; {
		select {
		case call := <-fake.calls:
			if call == "terminal.run" {
				select {
				case argv := <-fake.argvs:
					runs = append(runs, argv)
				case <-time.After(2 * time.Second):
					t.Fatal("terminal.run did not report its argv")
				}
			}
			if call == "terminal.send" {
				sent = true
			}
		case <-deadline:
			t.Fatalf("the launch never sent the task: %q", runs)
		}
	}
	if len(runs) != 2 {
		t.Fatalf("terminal.run calls %q, want template then direct", runs)
	}
	if !slices.Equal(runs[1], []string{"codex", "--no-daemon"}) {
		t.Fatalf("direct argv %q, want [codex --no-daemon]", runs[1])
	}
}

func TestNewWorkerKindDefaultsToPi(t *testing.T) {
	if got := New("").newWorker.Kind; got != "pi" {
		t.Fatalf("new worker kind = %q, want pi", got)
	}
}

func TestStartWorkerEmptyKindLaunchesPi(t *testing.T) {
	fake := &fakeHC{calls: make(chan string, 32), argvs: make(chan []string, 8)}
	client := startFakeHC(t, fake)
	a := New("")
	a.hc = client
	a.newWorker = newWorkerForm{Name: "worker", Task: "do it", Cwd: "/tmp", Kind: ""}
	a.startWorker()

	var runs [][]string
	deadline := time.After(3 * time.Second)
	for sent := false; !sent; {
		select {
		case call := <-fake.calls:
			if call == "terminal.run" {
				select {
				case argv := <-fake.argvs:
					runs = append(runs, argv)
				case <-time.After(2 * time.Second):
					t.Fatal("terminal.run did not report its argv")
				}
			}
			if call == "terminal.send" {
				sent = true
			}
		case <-deadline:
			t.Fatalf("the launch never sent the task: %q", runs)
		}
	}
	if len(runs) != 2 {
		t.Fatalf("terminal.run calls %q, want template then direct", runs)
	}
	if !slices.Equal(runs[1], []string{"pi"}) {
		t.Fatalf("direct argv %q, want [pi]", runs[1])
	}
}

func TestSendWhileSendingShowsOneToast(t *testing.T) {
	a := New("")
	c := newChatState("chat 1", "")
	c.sending = true
	orch := &fakeOrch{turns: make(chan string, 2)}
	c.orch = orch
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	// Enter reaches send even though the glyph is disabled; say why once.
	a.send("one")
	a.send("two")
	if len(a.notices) != 1 || !a.notices[0].isErr {
		t.Fatalf("notices %+v", a.notices)
	}
	if len(c.items) != 0 {
		t.Fatalf("a blocked message was appended: %+v", c.items)
	}

	// The turn ending lets a message through again, which re-arms the
	// notice for the next blocked attempt.
	c.sending = false
	a.send("three")
	select {
	case got := <-orch.turns:
		if got != "three" {
			t.Fatalf("turn %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the unblocked message never reached the orchestrator")
	}
	c.sending = true
	a.send("four")
	if len(a.notices) != 2 {
		t.Fatalf("notices after a new turn %+v", a.notices)
	}
}
