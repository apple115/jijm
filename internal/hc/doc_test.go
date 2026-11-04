package hc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// startDocClient starts a test client whose doc.get/doc.set calls go to
// handler. It returns the decoded params of every doc request.
func startDocClient(t *testing.T, handler func(req wireRequest, c *fakeConn)) (*Client, context.Context, <-chan map[string]any) {
	t.Helper()
	params := make(chan map[string]any, 8)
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
			case MethodDocGet, MethodDocSet:
				if p, ok := req.Params.(map[string]any); ok {
					params <- p
				}
				handler(req, c)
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
	t.Cleanup(func() {
		cancel()
		client.Close()
	})
	client.Start(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := client.List(ctx); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("client never became ready")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return client, ctx, params
}

func TestDocGetDecodesValueAndVersion(t *testing.T) {
	client, ctx, params := startDocClient(t, func(req wireRequest, c *fakeConn) {
		_ = c.respond(req.ID, map[string]any{
			"value":   map[string]any{"projects": []any{}},
			"version": uint64(7),
		})
	})

	raw, version, err := client.DocGet(ctx, "jijm.projects")
	if err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Errorf("version = %d", version)
	}
	if string(raw) != `{"projects":[]}` {
		t.Errorf("value = %s", raw)
	}
	if got := <-params; got["name"] != "jijm.projects" {
		t.Errorf("params = %v", got)
	}
}

func TestDocGetMissingValueIsEmpty(t *testing.T) {
	client, ctx, _ := startDocClient(t, func(req wireRequest, c *fakeConn) {
		_ = c.respond(req.ID, map[string]any{"value": nil, "version": 0})
	})

	raw, version, err := client.DocGet(ctx, "jijm.projects")
	if err != nil {
		t.Fatal(err)
	}
	if version != 0 || len(raw) != 0 {
		t.Errorf("value = %q version = %d", raw, version)
	}
}

func TestDocSetSendsValueAndVersion(t *testing.T) {
	client, ctx, params := startDocClient(t, func(req wireRequest, c *fakeConn) {
		_ = c.respond(req.ID, map[string]any{"version": uint64(8)})
	})

	value := map[string]any{"projects": []any{map[string]any{"id": "abcdef01"}}}
	version, err := client.DocSet(ctx, "jijm.projects", value, 7)
	if err != nil {
		t.Fatal(err)
	}
	if version != 8 {
		t.Errorf("version = %d", version)
	}

	got := <-params
	if got["name"] != "jijm.projects" {
		t.Errorf("name = %v", got["name"])
	}
	if got["version"] != float64(7) {
		t.Errorf("version = %v", got["version"])
	}
	body, ok := got["value"].(map[string]any)
	if !ok {
		t.Fatalf("value = %v", got["value"])
	}
	if _, ok := body["projects"]; !ok {
		t.Errorf("value = %v", body)
	}
}

func TestDocRPCErrorIsReturned(t *testing.T) {
	for _, method := range []string{"get", "set"} {
		t.Run(method, func(t *testing.T) {
			client, ctx, _ := startDocClient(t, func(req wireRequest, c *fakeConn) {
				_ = c.respondError(req.ID, -32000, "version_conflict")
			})

			var err error
			if method == "get" {
				_, _, err = client.DocGet(ctx, "jijm.projects")
			} else {
				_, err = client.DocSet(ctx, "jijm.projects", map[string]any{}, 1)
			}
			var rpcErr *RPCError
			if !errors.As(err, &rpcErr) {
				t.Fatalf("err = %v, want *RPCError", err)
			}
			if !strings.Contains(rpcErr.Error(), "version_conflict") {
				t.Errorf("error = %q", rpcErr)
			}
		})
	}
}

func TestDocBeforeConnect(t *testing.T) {
	client := New(Options{Path: "fake-hc", Transport: &fakeTransport{}})
	if _, _, err := client.DocGet(context.Background(), "jijm.projects"); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("get err = %v", err)
	}
	if _, err := client.DocSet(context.Background(), "jijm.projects", nil, 0); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("set err = %v", err)
	}
}
