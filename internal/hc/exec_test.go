package hc

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// startExecClient starts a test client and hands each machine.exec request
// to exec. It returns the decoded params of every call on a channel.
func startExecClient(t *testing.T, exec func(req wireRequest, c *fakeConn)) (*Client, context.Context, <-chan map[string]any) {
	t.Helper()
	params := make(chan map[string]any, 4)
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
			case MethodMachineExec:
				if p, ok := req.Params.(map[string]any); ok {
					params <- p
				}
				exec(req, c)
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

func execReply(stdout, stderr []byte, code, signal *int32) map[string]any {
	return map[string]any{
		"stdout":    base64.StdEncoding.EncodeToString(stdout),
		"stderr":    base64.StdEncoding.EncodeToString(stderr),
		"code":      code,
		"signal":    signal,
		"timed_out": false,
		"truncated": false,
		"ms":        uint64(7),
	}
}

func stringList(t *testing.T, v any) []string {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("value %v is not an array", v)
	}
	out := make([]string, len(raw))
	for i, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("item %v is not a string", item)
		}
		out[i] = s
	}
	return out
}

func wantAbsent(t *testing.T, params map[string]any, key string) {
	t.Helper()
	if v, ok := params[key]; ok {
		t.Errorf("%s = %v, want omitted", key, v)
	}
}

func TestExecArgvEncodesAndDecodes(t *testing.T) {
	stdout := []byte("out\x00\xff\n")
	stderr := []byte("warn\n")
	code := int32(3)
	client, ctx, params := startExecClient(t, func(req wireRequest, c *fakeConn) {
		_ = c.respond(req.ID, execReply(stdout, stderr, &code, nil))
	})

	res, err := client.Exec(ctx, ExecSpec{
		On:      "box",
		Cwd:     "/work",
		Argv:    []string{"git", "status"},
		Env:     map[string]string{"LANG": "C"},
		Input:   []byte("hello\n"),
		Timeout: 2500 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != string(stdout) || res.Stderr != string(stderr) {
		t.Errorf("stdout = %q stderr = %q", res.Stdout, res.Stderr)
	}
	if res.Code == nil || *res.Code != 3 || res.Signal != nil {
		t.Errorf("code = %v signal = %v", res.Code, res.Signal)
	}
	if res.TimedOut || res.Truncated || res.MS != 7 {
		t.Errorf("result = %+v", res)
	}

	got := <-params
	if argv := stringList(t, got["argv"]); !slices.Equal(argv, []string{"git", "status"}) {
		t.Errorf("argv = %q", argv)
	}
	if got["on"] != "box" || got["cwd"] != "/work" {
		t.Errorf("on = %v cwd = %v", got["on"], got["cwd"])
	}
	env, ok := got["env"].(map[string]any)
	if !ok || env["LANG"] != "C" {
		t.Errorf("env = %v", got["env"])
	}
	if input, _ := got["input"].(string); input != base64.StdEncoding.EncodeToString([]byte("hello\n")) {
		t.Errorf("input = %q", input)
	}
	if got["timeout"] != 2.5 {
		t.Errorf("timeout = %v, want 2.5", got["timeout"])
	}
	wantAbsent(t, got, "line")
}

func TestExecLineOmitsUnsetParams(t *testing.T) {
	signal := int32(9)
	client, ctx, params := startExecClient(t, func(req wireRequest, c *fakeConn) {
		_ = c.respond(req.ID, execReply(nil, nil, nil, &signal))
	})

	res, err := client.Exec(ctx, ExecSpec{Line: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Code != nil {
		t.Errorf("code = %v, want nil for a signalled program", *res.Code)
	}
	if res.Signal == nil || *res.Signal != 9 {
		t.Errorf("signal = %v", res.Signal)
	}
	if res.Stdout != "" || res.Stderr != "" {
		t.Errorf("stdout = %q stderr = %q", res.Stdout, res.Stderr)
	}

	got := <-params
	if got["line"] != "echo hi" {
		t.Errorf("line = %v", got["line"])
	}
	for _, key := range []string{"argv", "on", "cwd", "env", "input", "timeout"} {
		wantAbsent(t, got, key)
	}
}

func TestExecBase64DecodeErrors(t *testing.T) {
	cases := []struct {
		name    string
		result  map[string]any
		wantSub string
	}{
		{
			name:    "stdout",
			result:  execReply(nil, nil, nil, nil),
			wantSub: "stdout",
		},
		{
			name: "stderr",
			result: map[string]any{
				"stdout": base64.StdEncoding.EncodeToString([]byte("ok")),
				"stderr": "!!!not base64!!!",
				"code":   0, "signal": nil, "timed_out": false,
				"truncated": false, "ms": 1,
			},
			wantSub: "stderr",
		},
	}
	cases[0].result["stdout"] = "!!!not base64!!!"
	cases[0].result["stderr"] = base64.StdEncoding.EncodeToString([]byte("ok"))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, ctx, _ := startExecClient(t, func(req wireRequest, c *fakeConn) {
				_ = c.respond(req.ID, tc.result)
			})
			_, err := client.Exec(ctx, ExecSpec{Argv: []string{"true"}})
			if err == nil {
				t.Fatal("expected a decode error")
			}
			if !strings.Contains(err.Error(), tc.wantSub) ||
				!strings.Contains(err.Error(), "machine.exec") {
				t.Errorf("error = %q, want it to name %s", err, tc.wantSub)
			}
		})
	}
}

func TestExecRPCError(t *testing.T) {
	client, ctx, _ := startExecClient(t, func(req wireRequest, c *fakeConn) {
		_ = c.respondError(req.ID, -32000, "machine_unknown")
	})
	_, err := client.Exec(ctx, ExecSpec{Argv: []string{"true"}, On: "missing"})
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("err = %v, want *RPCError", err)
	}
	if rpcErr.Code != -32000 || !strings.Contains(rpcErr.Error(), "machine_unknown") {
		t.Errorf("rpc error = %+v", rpcErr)
	}
}

func TestExecPassesTimeoutAndSignalResult(t *testing.T) {
	signal := int32(15)
	client, ctx, params := startExecClient(t, func(req wireRequest, c *fakeConn) {
		_ = c.respond(req.ID, map[string]any{
			"stdout":    base64.StdEncoding.EncodeToString([]byte("partial")),
			"stderr":    "",
			"code":      nil,
			"signal":    &signal,
			"timed_out": true,
			"truncated": true,
			"ms":        uint64(60000),
		})
	})

	res, err := client.Exec(ctx, ExecSpec{Line: "sleep 60", Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || !res.Truncated || res.MS != 60000 {
		t.Errorf("result = %+v", res)
	}
	if res.Code != nil || res.Signal == nil || *res.Signal != 15 {
		t.Errorf("code = %v signal = %v", res.Code, res.Signal)
	}
	got := <-params
	if got["timeout"] != float64(60) {
		t.Errorf("timeout = %v, want 60", got["timeout"])
	}
}

func TestExecBeforeConnect(t *testing.T) {
	client := New(Options{Path: "fake-hc", Transport: &fakeTransport{}})
	_, err := client.Exec(context.Background(), ExecSpec{Argv: []string{"true"}})
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("err = %v, want ErrNotConnected", err)
	}
}
