package hc

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

// startFileClient starts a client on a fake transport and waits for the
// RPC connection, which is all the file methods use.
func startFileClient(t *testing.T, transport *fakeTransport) (context.Context, *Client) {
	t.Helper()
	client := New(Options{
		Path:             "fake-hc",
		Transport:        transport,
		Backoff:          []time.Duration{time.Millisecond},
		HeartbeatTimeout: -1,
		Logf:             t.Logf,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client.Start(ctx)
	t.Cleanup(client.Close)

	deadline := time.Now().Add(2 * time.Second)
	for {
		client.mu.Lock()
		phase := client.rpcPh
		client.mu.Unlock()
		if phase == Connected {
			return ctx, client
		}
		if time.Now().After(deadline) {
			t.Fatal("client never connected")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFileReadAndWrite(t *testing.T) {
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodEventsSubscribe:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodFileRead:
				params, _ := req.Params.(map[string]any)
				switch params["path"] {
				case "/tmp/local.md":
					// A local read must not send on at all.
					if _, ok := params["on"]; ok {
						_ = c.respondError(req.ID, -32602, "local read sent on")
						continue
					}
					_ = c.respond(req.ID, FileReadResult{Text: "local", First: 1, Last: 1, Lines: 1})
				case "~/remote.md":
					if params["on"] != "box" {
						_ = c.respondError(req.ID, -32602, "remote read lost on")
						continue
					}
					_ = c.respond(req.ID, FileReadResult{Text: "remote"})
				default:
					_ = c.respondError(req.ID, -32000, "not_found")
				}
			case MethodFileWrite:
				params, _ := req.Params.(map[string]any)
				wantData := base64.StdEncoding.EncodeToString([]byte("hello\n"))
				switch params["path"] {
				case "/tmp/local.md":
					if _, ok := params["on"]; ok {
						_ = c.respondError(req.ID, -32602, "local write sent on")
						continue
					}
					if params["data"] != wantData {
						_ = c.respondError(req.ID, -32602, "bad local data")
						continue
					}
				case "~/remote.md":
					if params["on"] != "box" || params["data"] != wantData {
						_ = c.respondError(req.ID, -32602, "bad remote write")
						continue
					}
				default:
					_ = c.respondError(req.ID, -32602, "bad write path")
					continue
				}
				_ = c.respond(req.ID, FileResult{Path: params["path"].(string), Bytes: 6})
			default:
				_ = c.respondError(req.ID, -32601, "method not found")
			}
		}
	})

	ctx, client := startFileClient(t, transport)

	text, err := client.FileRead(ctx, "", "/tmp/local.md")
	if err != nil {
		t.Fatal(err)
	}
	if text != "local" {
		t.Fatalf("local read %q", text)
	}

	text, err = client.FileRead(ctx, "box", "~/remote.md")
	if err != nil {
		t.Fatal(err)
	}
	if text != "remote" {
		t.Fatalf("remote read %q", text)
	}

	if err := client.FileWrite(ctx, "", "/tmp/local.md", "hello\n"); err != nil {
		t.Fatal(err)
	}
	if err := client.FileWrite(ctx, "box", "~/remote.md", "hello\n"); err != nil {
		t.Fatal(err)
	}
}

func TestFileReadNotFoundKeepsRPCError(t *testing.T) {
	transport := newFakeTransport(func(_ int, c *fakeConn) {
		for {
			req, err := c.read()
			if err != nil {
				return
			}
			switch req.Method {
			case MethodEventsSubscribe:
				_ = c.respond(req.ID, map[string]any{"seq": 1, "terminals": []Terminal{}})
			case MethodFileRead:
				_ = c.respondError(req.ID, -32000, "not_found")
			default:
				_ = c.respondError(req.ID, -32601, "method not found")
			}
		}
	})

	ctx, client := startFileClient(t, transport)

	_, err := client.FileRead(ctx, "box", "~/.config/herdr-core/templates/jijm-claude.md")
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("error %v is not an RPCError", err)
	}
	if !strings.Contains(rpcErr.Message, "not_found") {
		t.Fatalf("rpc error %+v", rpcErr)
	}
}
