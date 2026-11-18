package remote

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestValidRelayLink pins the format the DO accepts. It is routing metadata,
// not a secret: the only rules are URL- and log-safe characters and a bound.
func TestValidRelayLink(t *testing.T) {
	for _, ok := range []string{"a", "desktop01", "0123456789abcdef", strings.Repeat("a", 64)} {
		if !ValidRelayLink(ok) {
			t.Fatalf("ValidRelayLink(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "Desk", "desk-top", "desk_top", "a b", strings.Repeat("a", 65)} {
		if ValidRelayLink(bad) {
			t.Fatalf("ValidRelayLink(%q) = true", bad)
		}
	}
}

// TestRelayTransportGroupsEveryClient pins the transport contract: every
// OpenClient reaches the dialer with the relay candidate appended, a relay
// dialer installed and the same link group, so the sockets a host opens share
// one device slot. Close stops new clients.
func TestRelayTransportGroupsEveryClient(t *testing.T) {
	relay := RelayClientConfig{URL: "wss://relay.example", Room: relayTestRoom, Link: "desktop01"}
	var seen []ClientConfig
	transport := NewRelayTransport(relay, func(_ context.Context, cfg ClientConfig) (*Client, error) {
		seen = append(seen, cfg)
		return nil, errNoTestClient
	})
	defer func() { _ = transport.Close() }()

	base := ClientConfig{
		Addrs:           []string{"192.0.2.10:47800"},
		CertFingerprint: strings.Repeat("ab", 32),
		DeviceID:        "dev1",
		DeviceName:      "desktop",
		PSK:             make([]byte, PSKSize),
	}

	for i := 0; i < 3; i++ {
		if _, err := transport.OpenClient(context.Background(), base); !errors.Is(err, errNoTestClient) {
			t.Fatalf("OpenClient %d: %v", i, err)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("dialer saw %d configs, want 3", len(seen))
	}
	for i, cfg := range seen {
		want := []string{"192.0.2.10:47800", RelayCandidateAddr}
		if !slices.Equal(cfg.Addrs, want) {
			t.Fatalf("config %d addrs = %v, want %v", i, cfg.Addrs, want)
		}
		if cfg.Dialer == nil {
			t.Fatalf("config %d has no relay dialer", i)
		}
		if cfg.DeviceID != "dev1" {
			t.Fatalf("config %d identity = %q, want the caller's", i, cfg.DeviceID)
		}
	}

	// A config that already names the relay is not given a second candidate.
	prebuilt := base
	prebuilt.Addrs = []string{"192.0.2.10:47800", RelayCandidateAddr}
	if _, err := transport.OpenClient(context.Background(), prebuilt); !errors.Is(err, errNoTestClient) {
		t.Fatalf("OpenClient with a relay candidate: %v", err)
	}
	if got := seen[len(seen)-1].Addrs; len(got) != 2 || got[1] != RelayCandidateAddr {
		t.Fatalf("addrs = %v, want one relay candidate", got)
	}

	if err := transport.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := transport.OpenClient(context.Background(), base); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("OpenClient after Close = %v, want ErrClientClosed", err)
	}
}

// TestDirectTransportRejectsAnEmptyConfig pins the direct path's contract: it
// adds no relay candidate and dials exactly the addresses it is given, so a
// paired host on the LAN keeps using the record's own addresses.
func TestDirectTransportRejectsAnEmptyConfig(t *testing.T) {
	transport := NewDirectTransport()
	// The direct transport dials for real, so this pins the config shape by
	// observing what Dial rejects: an address-less config.
	base := ClientConfig{CertFingerprint: strings.Repeat("ab", 32), DeviceID: "dev1",
		PSK: make([]byte, PSKSize), Addrs: nil}
	if _, err := transport.OpenClient(context.Background(), base); err == nil {
		t.Fatal("a config with no address was accepted")
	}
	if err := transport.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// errNoTestClient stands in for a dial that never yields a client.
var errNoTestClient = errors.New("test: no client")

// TestRelayConfigLinkIsStablePerRecord is the app-level expectation this
// package supports: one record's relay config carries one link id, so two
// connections of one host join one slot. The app derives it; here the relay
// only has to keep it in the URL.
func TestRelayConfigLinkIsStablePerRecord(t *testing.T) {
	cfg := RelayClientConfig{URL: "wss://relay.example", Room: relayTestRoom, Link: "0123456789abcdef"}
	url, err := relayClientDeviceURL(cfg)
	if err != nil {
		t.Fatalf("device URL: %v", err)
	}
	if !strings.Contains(url, "link=0123456789abcdef") {
		t.Fatalf("device URL = %q, want the link group", url)
	}
	// An ungrouped config keeps today's URL, so an older relay and an older
	// client see exactly the request they always saw.
	plain, err := relayClientDeviceURL(RelayClientConfig{URL: cfg.URL, Room: cfg.Room})
	if err != nil {
		t.Fatalf("device URL: %v", err)
	}
	if strings.Contains(plain, "link=") {
		t.Fatalf("ungrouped device URL = %q, want no link", plain)
	}
}

// TestRelayTransportOpenClientHonoursContext keeps the dial bounded by the
// caller's context: the chat link's own ladder must be able to give up.
func TestRelayTransportOpenClientHonoursContext(t *testing.T) {
	transport := NewRelayTransport(RelayClientConfig{
		URL: "wss://relay.example", Room: relayTestRoom, Link: "desktop01",
	}, func(ctx context.Context, _ ClientConfig) (*Client, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	defer func() { _ = transport.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := transport.OpenClient(ctx, ClientConfig{
		Addrs: []string{"192.0.2.10:47800"}, CertFingerprint: strings.Repeat("ab", 32),
		DeviceID: "dev1", PSK: make([]byte, PSKSize),
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("OpenClient = %v, want the context error", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("OpenClient took %v", elapsed)
	}
}

// TestRelayTransportCarriesTwoGroupedClients is the end-to-end contract the
// app relies on: one relay transport opens two logical connections under one
// link group, both complete their own handshake, and each keeps working — an
// event on one and a call on the other — while routing stays per socket.
func TestRelayTransportCarriesTwoGroupedClients(t *testing.T) {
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

	transport := NewRelayTransport(RelayClientConfig{
		URL:            relaySrv.URL,
		Room:           relayTestRoom,
		Link:           "desktop01",
		PingInterval:   50 * time.Millisecond,
		ConnectTimeout: 5 * time.Second,
	}, nil)
	t.Cleanup(func() { _ = transport.Close() })

	base := ClientConfig{
		// The direct candidate is offline, so both connections arrive through
		// the relay, which is where the sharing matters.
		Addrs:            []string{"192.0.2.1:47800"},
		CertFingerprint:  strings.Repeat("0", 64),
		DeviceID:         device.ID,
		DeviceName:       "desktop jijm",
		PSK:              device.PSK,
		ConnectTimeout:   2 * time.Second,
		HandshakeTimeout: 5 * time.Second,
		Dialer: func(_ context.Context, _, _ string) (StreamConn, error) {
			return nil, errors.New("direct host is offline")
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// The sync connection keeps the client default budget.
	syncCfg := base
	syncCfg.RequestTimeout = defaultClientRequestTimeout
	sync, err := transport.OpenClient(ctx, syncCfg)
	if err != nil {
		t.Fatalf("open sync client: %v", err)
	}
	t.Cleanup(func() { _ = sync.Close() })

	// The live chat connection keeps its own 120s budget on the same transport.
	chatCfg := base
	chatCfg.RequestTimeout = 120 * time.Second
	chat, err := transport.OpenClient(ctx, chatCfg)
	if err != nil {
		t.Fatalf("open chat client: %v", err)
	}
	t.Cleanup(func() { _ = chat.Close() })

	// Both connections completed the handshake against the same host, and the
	// events are per connection: each Client sees its own hello.
	waitForEvent(t, sync, "hello", 5*time.Second, func(json.RawMessage) {})
	waitForEvent(t, chat, "hello", 5*time.Second, func(json.RawMessage) {})

	// A call on the chat connection answers while the sync connection is idle.
	var status ShellStatusResult
	if err := chat.Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("shell.status on the grouped chat connection: %v", err)
	}
	if status.State != "connected" {
		t.Fatalf("shell.status = %+v", status)
	}
	// The sync connection is still healthy after the other one made a call.
	if err := sync.Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("shell.status on the grouped sync connection: %v", err)
	}

	// Closing one logical connection never disturbs the other.
	if err := sync.Close(); err != nil {
		t.Fatalf("close sync client: %v", err)
	}
	select {
	case <-sync.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the closed sync client never finished")
	}
	if err := chat.Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("the chat connection died with its sibling: %v", err)
	}
}
