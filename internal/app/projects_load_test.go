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
)

// failingDocTransport speaks enough of the hc line protocol to connect and
// fails every doc.get, which is what a project list load needs.
type failingDocTransport struct{}

func (failingDocTransport) Connect(context.Context) (io.ReadWriteCloser, error) {
	client, server := net.Pipe()
	go serveFailingDocs(server)
	return client, nil
}

func serveFailingDocs(conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var req struct {
			ID     uint64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return
		}
		switch req.Method {
		case "events.subscribe", "terminal.list":
			writeDocResult(conn, req.ID, map[string]any{"seq": 1, "terminals": []any{}})
		case "doc.get":
			writeDocError(conn, req.ID, "boom")
		default:
			writeDocError(conn, req.ID, "unexpected")
		}
	}
}

func writeDocResult(conn net.Conn, id uint64, result any) {
	raw, _ := json.Marshal(result)
	line, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "result": json.RawMessage(raw),
	})
	_, _ = conn.Write(append(line, '\n'))
}

func writeDocError(conn net.Conn, id uint64, message string) {
	line, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32000, "message": message},
	})
	_, _ = conn.Write(append(line, '\n'))
}

func TestProjectListFailureToastsOnceAndStaysRetryable(t *testing.T) {
	client := startFakeHC(t, failingDocTransport{})
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	a.hc = client

	wait := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("loadProjects never returned")
		}
	}

	a.loadProjects()
	wait()
	if len(a.notices) != 1 || !a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, "Failed to read project list") {
		t.Fatalf("notices %+v", a.notices)
	}
	if a.projectsLoaded {
		t.Fatal("a failed load must stay retryable")
	}

	// The 30s reconcile calls loadProjects again; the same failure streak
	// must not repeat the toast.
	a.loadProjects()
	wait()
	if len(a.notices) != 1 {
		t.Fatalf("the failure toast repeated: %+v", a.notices)
	}
	if a.projectsLoaded {
		t.Fatal("a failed load must stay retryable")
	}
}
