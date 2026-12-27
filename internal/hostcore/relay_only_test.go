package hostcore

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"jijm/internal/core"
	"jijm/internal/model"
	"jijm/internal/remote"
)

type countingStartServer struct {
	fakeAsyncServer
	starts atomic.Int32
	uri    string
	hosts  []string
}

func (s *countingStartServer) Start() error {
	s.starts.Add(1)
	return nil
}

func (s *countingStartServer) PairingURI(_ string, _ string, hosts []string) (string, error) {
	s.hosts = append([]string(nil), hosts...)
	return s.uri, nil
}

type fakeRelayClient struct {
	starts atomic.Int32
	serve  func(stream core.StreamConn, remoteAddr string, closeFn func())
}

func (f *fakeRelayClient) Start(serve func(stream core.StreamConn, remoteAddr string, closeFn func())) error {
	f.starts.Add(1)
	f.serve = serve
	return nil
}

func (f *fakeRelayClient) Stop()             {}
func (f *fakeRelayClient) Connected() bool   { return true }
func (f *fakeRelayClient) LastError() string { return "" }

const relayOnlyTestRoom = "0123456789abcdef0123456789abcdef"

func relayOnlyHost(t *testing.T, srv *countingStartServer, relay *fakeRelayClient, cfg RelayConfig) *Host {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mobile.json")
	h := NewHost(Deps{
		Path:    func() string { return path },
		Backend: func() core.Backend { return nil },
		Post:    func(fn func()) { fn() },
		NewServer: func(remote.Config, remote.Backend, func(func())) Server {
			return srv
		},
		NewRelay: func(core.RelayConfig, func(string, ...any)) Relay {
			return relay
		},
	})
	h.Config.Port = remote.DefaultPort
	h.Config.Relay = cfg
	t.Cleanup(h.Stop)
	return h
}

func completeRelay(only bool) RelayConfig {
	return RelayConfig{
		Enabled: true,
		URL:     "https://relay.example",
		Room:    relayOnlyTestRoom,
		HostKey: "host-key",
		Only:    only,
	}
}

// Relay-only is the TCP-egress-only mode: Start must not bind the direct
// listener at all, yet must still bring the relay up feeding ServeStream.
func TestRelayOnlyStartSkipsDirectListenerButStartsRelay(t *testing.T) {
	srv := &countingStartServer{}
	relay := &fakeRelayClient{}
	h := relayOnlyHost(t, srv, relay, completeRelay(true))

	if err := h.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := srv.starts.Load(); got != 0 {
		t.Fatalf("direct listener starts = %d, want 0 in relay-only mode", got)
	}
	if got := relay.starts.Load(); got != 1 {
		t.Fatalf("relay starts = %d, want 1", got)
	}
	if relay.serve == nil {
		t.Fatal("relay was started without a stream handler")
	}
	if h.Server == nil || h.Relay == nil {
		t.Fatal("host must be serving (through the relay) after Start")
	}
}

// Fail closed: relay-only with an incomplete relay has no fallback path, so
// Start must refuse rather than silently open a direct-only host.
func TestRelayOnlyStartFailsClosedWithoutCompleteRelay(t *testing.T) {
	srv := &countingStartServer{}
	relay := &fakeRelayClient{}
	cfg := completeRelay(true)
	cfg.Enabled = false
	h := relayOnlyHost(t, srv, relay, cfg)

	err := h.Start()
	if !errors.Is(err, ErrRelayOnlyNeedsRelay) {
		t.Fatalf("Start error = %v, want ErrRelayOnlyNeedsRelay", err)
	}
	if srv.starts.Load() != 0 || relay.starts.Load() != 0 {
		t.Fatal("neither the direct listener nor the relay may start when relay-only is incomplete")
	}
	if h.Server != nil {
		t.Fatal("host must not be serving after a refused relay-only start")
	}
}

// The non-relay-only path is unchanged: the direct listener still starts.
func TestNonRelayOnlyStartStillBindsDirectListener(t *testing.T) {
	srv := &countingStartServer{}
	relay := &fakeRelayClient{}
	h := relayOnlyHost(t, srv, relay, completeRelay(false))

	if err := h.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := srv.starts.Load(); got != 1 {
		t.Fatalf("direct listener starts = %d, want 1", got)
	}
	if relay.starts.Load() != 1 {
		t.Fatalf("relay starts = %d, want 1", relay.starts.Load())
	}
}

func TestStateReportsRelayOnly(t *testing.T) {
	state := StateFor(Config{Relay: completeRelay(true)}, true, "", "", nil)
	if !state.RelayOnly {
		t.Fatal("State.RelayOnly must propagate from the relay config")
	}
	state = StateFor(Config{Relay: completeRelay(false)}, true, "", "", nil)
	if state.RelayOnly {
		t.Fatal("State.RelayOnly must be false outside relay-only mode")
	}
}

func TestSetRelayOnlyRequiresCompleteRelay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mobile.json")
	h := NewHost(Deps{Path: func() string { return path }})

	if err := h.SetRelayOnly(true); !errors.Is(err, ErrRelayOnlyNeedsRelay) {
		t.Fatalf("SetRelayOnly on empty relay error = %v, want ErrRelayOnlyNeedsRelay", err)
	}
	h.Config.Relay = completeRelay(false)
	if err := h.SetRelayOnly(true); err != nil {
		t.Fatalf("SetRelayOnly on complete relay: %v", err)
	}
	if !h.Config.Relay.Only {
		t.Fatal("SetRelayOnly(true) did not latch the mode")
	}
	if err := h.SetRelayOnly(false); err != nil {
		t.Fatalf("SetRelayOnly(false): %v", err)
	}
	if h.Config.Relay.Only {
		t.Fatal("SetRelayOnly(false) did not clear the mode")
	}
}

// A relay-only pairing link carries no direct addresses; the phone can only
// reach the host through the relay named in the link.
func TestRelayOnlyPairingLinkHasNoDirectHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mobile.json")
	h := NewHost(Deps{Path: func() string { return path }})
	h.Config.Relay = completeRelay(true)
	if err := h.SaveConfig(); err != nil {
		t.Fatal(err)
	}

	_, uri, err := h.CreatePairingDevice("iPhone")
	if err != nil {
		t.Fatalf("CreatePairingDevice: %v", err)
	}
	pairing, err := model.ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse pairing link: %v", err)
	}
	if len(pairing.Hosts) != 0 {
		t.Fatalf("pairing hosts = %v, want none in relay-only mode", pairing.Hosts)
	}
	// PairingURI canonicalizes https:// to wss://.
	if pairing.Relay != "wss://relay.example" || pairing.Room != relayOnlyTestRoom {
		t.Fatalf("pairing relay = %q room = %q, want the configured relay/room", pairing.Relay, pairing.Room)
	}
}

// Online pairing (server already running) goes through the same gate.
func TestRelayOnlyOnlinePairingPassesNoHostsToServer(t *testing.T) {
	srv := &countingStartServer{uri: "jijm://pair?x=1"}
	relay := &fakeRelayClient{}
	h := relayOnlyHost(t, srv, relay, completeRelay(true))
	if err := h.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if _, _, err := h.CreatePairingDevice("iPhone"); err != nil {
		t.Fatalf("CreatePairingDevice: %v", err)
	}
	if len(srv.hosts) != 0 {
		t.Fatalf("server pairing hosts = %v, want none in relay-only mode", srv.hosts)
	}
}
