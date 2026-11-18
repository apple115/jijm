package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// startRelayForServer connects a real host Relay to the fake Worker and serves
// every virtual device stream through srv.
func startRelayForServer(t *testing.T, srv *Server) *httptest.Server {
	t.Helper()
	do, relaySrv := newFakeRelayDO(t)
	hostRelay := NewRelay(relayTestConfig(relaySrv), t.Logf)
	if err := hostRelay.Start(func(stream streamConn, remoteAddr string, closeFn func()) {
		go srv.ServeStream(stream, remoteAddr, closeFn)
	}); err != nil {
		t.Fatalf("start host relay: %v", err)
	}
	t.Cleanup(hostRelay.Stop)
	do.waitHostConnects(t, 1, 5*time.Second)
	waitFor(t, 5*time.Second, hostRelay.Connected)
	return relaySrv
}

// rawEchoRelayServe echoes every received chunk unchanged, so a client can
// prove the relay carries a byte stream in both directions.
func rawEchoRelayServe(stream streamConn, _ string, closeFn func()) {
	defer closeFn()
	buf := make([]byte, 16<<10)
	for {
		n, err := stream.Read(buf)
		if n > 0 {
			if _, writeErr := stream.Write(buf[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// startRelayEchoHost starts a relay host that echoes its virtual streams and
// returns the Worker URL plus the fake DO (for device accounting).
func startRelayEchoHost(t *testing.T) (*httptest.Server, *fakeRelayDO) {
	t.Helper()
	do, relaySrv := newFakeRelayDO(t)
	hostRelay := NewRelay(relayTestConfig(relaySrv), t.Logf)
	if err := hostRelay.Start(rawEchoRelayServe); err != nil {
		t.Fatalf("start host relay: %v", err)
	}
	t.Cleanup(hostRelay.Stop)
	do.waitHostConnects(t, 1, 5*time.Second)
	waitFor(t, 5*time.Second, hostRelay.Connected)
	return relaySrv, do
}

func dialRelayStreamForTest(t *testing.T, cfg RelayClientConfig) StreamConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := cfg.StreamDialer()(ctx, "ignored", "ignored")
	if err != nil {
		t.Fatalf("dial relay stream: %v", err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	return stream
}

// TestRelayClientReachesServerThroughRelay is the end-to-end proof: a real
// Server behind a real Relay is reached by a Client whose only working
// candidate is the relay device socket. The direct candidate fails first.
func TestRelayClientReachesServerThroughRelay(t *testing.T) {
	device, err := NewDevice("remote host")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		Devices: []Device{device},
	}, newFakeBackend(), func(fn func()) { fn() })
	relaySrv := startRelayForServer(t, srv)

	relayCfg := RelayClientConfig{
		URL:            relaySrv.URL,
		Room:           relayTestRoom,
		PingInterval:   50 * time.Millisecond,
		ConnectTimeout: 5 * time.Second,
	}
	var directTried []string
	cfg := ClientConfig{
		Addrs:            []string{"192.0.2.1:47800"},
		CertFingerprint:  strings.Repeat("0", 64),
		DeviceID:         device.ID,
		DeviceName:       "desktop jijm",
		PSK:              device.PSK,
		ConnectTimeout:   2 * time.Second,
		HandshakeTimeout: 5 * time.Second,
		RequestTimeout:   5 * time.Second,
		Dialer: func(_ context.Context, addr, _ string) (StreamConn, error) {
			directTried = append(directTried, addr)
			return nil, errors.New("direct host is offline")
		},
	}
	cfg = ClientConfigWithRelay(cfg, relayCfg)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := Dial(ctx, cfg)
	if err != nil {
		t.Fatalf("Dial through relay: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if len(directTried) != 1 || directTried[0] != "192.0.2.1:47800" {
		t.Fatalf("direct candidates tried = %v, want the one direct address before the relay", directTried)
	}

	var status ShellStatusResult
	if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("shell.status through relay: %v", err)
	}
	if status.State != "connected" || !status.Running {
		t.Fatalf("shell.status = %+v, want the fake backend's connected shell", status)
	}

	waitForEvent(t, client, "hello", 5*time.Second, func(data json.RawMessage) {
		var hello struct {
			ServerVersion string `json:"server_version"`
			DeviceName    string `json:"device_name"`
		}
		if err := json.Unmarshal(data, &hello); err != nil {
			t.Fatalf("decode hello: %v", err)
		}
		if hello.ServerVersion != ServerVersion || hello.DeviceName != "desktop jijm" {
			t.Fatalf("hello = %+v", hello)
		}
	})
}

// TestRelayClientDialerRejectsBadConfig proves the dialer validates before it
// opens a socket, like the phone's canonical relay and room rules.
func TestRelayClientDialerRejectsBadConfig(t *testing.T) {
	cases := map[string]RelayClientConfig{
		"no url":           {Room: relayTestRoom},
		"ftp scheme":       {URL: "ftp://relay.example", Room: relayTestRoom},
		"file scheme":      {URL: "file:///tmp/relay", Room: relayTestRoom},
		"plain ws remote":  {URL: "ws://relay.example", Room: relayTestRoom},
		"url with query":   {URL: "https://relay.example?x=1", Room: relayTestRoom},
		"no host":          {URL: "https://", Room: relayTestRoom},
		"short room":       {URL: "https://relay.example", Room: "abcd"},
		"uppercase room":   {URL: "https://relay.example", Room: strings.ToUpper(relayTestRoom)},
		"non-hex room":     {URL: "https://relay.example", Room: strings.Repeat("zz", 16)},
		"room with spaces": {URL: "https://relay.example", Room: " " + relayTestRoom},
		"uppercase link":   {URL: "https://relay.example", Room: relayTestRoom, Link: "Desktop01"},
		"link too long":    {URL: "https://relay.example", Room: relayTestRoom, Link: strings.Repeat("a", 65)},
		"link with space":  {URL: "https://relay.example", Room: relayTestRoom, Link: "desk top"},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			stream, err := cfg.StreamDialer()(ctx, "ignored", "ignored")
			if err == nil {
				_ = stream.Close()
				t.Fatalf("dialer accepted %+v", cfg)
			}
		})
	}
}

// TestRelayClientDeviceURL pins the URL shape the phone builds: wss everywhere,
// ws only for the loopback fixture, and any Worker base path preserved.
func TestRelayClientDeviceURL(t *testing.T) {
	cases := []struct {
		name  string
		relay string
		want  string
	}{
		{"https", "https://relay.example", "wss://relay.example/v1/device?room=" + relayTestRoom},
		{"wss", "wss://relay.example", "wss://relay.example/v1/device?room=" + relayTestRoom},
		{"https base path", "https://relay.example/jijm", "wss://relay.example/jijm/v1/device?room=" + relayTestRoom},
		{"trailing slash", "wss://relay.example/jijm/", "wss://relay.example/jijm/v1/device?room=" + relayTestRoom},
		{"loopback http", "http://127.0.0.1:8787", "ws://127.0.0.1:8787/v1/device?room=" + relayTestRoom},
		{"link group", "wss://relay.example", "wss://relay.example/v1/device?link=desktop01&room=" + relayTestRoom},
		{"loopback ws root", "ws://localhost:8787/", "ws://localhost:8787/v1/device?room=" + relayTestRoom},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := RelayClientConfig{URL: tc.relay, Room: relayTestRoom}
			if strings.Contains(tc.want, "link=") {
				cfg.Link = "desktop01"
			}
			got, err := relayClientDeviceURL(cfg)
			if err != nil {
				t.Fatalf("device URL: %v", err)
			}
			if got != tc.want {
				t.Fatalf("device URL = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRelayClientCloseUnblocksReadAndStopsPump closes a live device stream and
// requires both the blocked reader and the read pump to finish promptly.
func TestRelayClientCloseUnblocksReadAndStopsPump(t *testing.T) {
	relaySrv, do := startRelayEchoHost(t)
	stream := dialRelayStreamForTest(t, RelayClientConfig{URL: relaySrv.URL, Room: relayTestRoom})
	select {
	case <-do.opened:
	case <-time.After(5 * time.Second):
		t.Fatal("relay never paired the device with the host")
	}
	s, ok := stream.(*relayClientStream)
	if !ok {
		t.Fatalf("relay stream type = %T, want *relayClientStream", stream)
	}

	readErr := make(chan error, 1)
	go func() {
		_, err := stream.Read(make([]byte, 32))
		readErr <- err
	}()

	if err := stream.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-readErr:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Read after Close = %v, want EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read stayed blocked after Close")
	}
	select {
	case <-s.readDone:
	case <-time.After(2 * time.Second):
		t.Fatal("read pump still running after Close")
	}
	waitFor(t, 5*time.Second, func() bool {
		do.mu.Lock()
		defer do.mu.Unlock()
		return len(do.devices) == 0
	})
}

// TestRelayClientCarriesFramesLargerThan64KiB writes a payload spanning many
// WebSocket messages and reads the same bytes back through the relay.
func TestRelayClientCarriesFramesLargerThan64KiB(t *testing.T) {
	relaySrv, _ := startRelayEchoHost(t)
	stream := dialRelayStreamForTest(t, RelayClientConfig{URL: relaySrv.URL, Room: relayTestRoom})

	payload := make([]byte, 3*relayMaxBinaryMessage+12345)
	for i := range payload {
		payload[i] = byte(i*7 + i/251)
	}
	_ = stream.SetWriteDeadline(time.Now().Add(10 * time.Second))
	n, err := stream.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(payload))
	}
	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(stream, got); err != nil {
		t.Fatalf("read echoed payload: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echoed payload differs: got %d bytes, want %d", len(got), len(payload))
	}
}

// TestRelayClientPingKeepsIdleStreamOpen keeps the ping interval tiny and lets
// several pings elapse with no application traffic. A broken keepalive would
// time out and close the stream before the echo below.
func TestRelayClientPingKeepsIdleStreamOpen(t *testing.T) {
	oldTimeout := relayClientPingTimeout
	relayClientPingTimeout = 50 * time.Millisecond
	t.Cleanup(func() { relayClientPingTimeout = oldTimeout })

	relaySrv, _ := startRelayEchoHost(t)
	stream := dialRelayStreamForTest(t, RelayClientConfig{
		URL:          relaySrv.URL,
		Room:         relayTestRoom,
		PingInterval: 20 * time.Millisecond,
	})
	time.Sleep(300 * time.Millisecond)

	_ = stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := stream.Write([]byte("alive")); err != nil {
		t.Fatalf("idle stream write after pings: %v", err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 5)
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatalf("idle stream read after pings: %v", err)
	}
	if string(buf) != "alive" {
		t.Fatalf("echo after pings = %q, want %q", buf, "alive")
	}
}
