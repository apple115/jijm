package remote

import (
	"context"
	"errors"
	"jijm/internal/core"
	"jijm/internal/model"
	"sync"
)

var ErrTunnelNeedsDirect = model.ErrTunnelNeedsDirect

var ErrTunnelFailed = errors.New("remote: preview tunnel failed")

type TunnelOpener = core.TunnelOpener

type Transport = core.Transport

// NewRelayTransport returns the transport for a paired host that is reachable
// through the relay. Every OpenClient opens another device socket in one link
// group (RelayClientConfig.Link), and the relay counts a group as one device
// slot, so a desktop that keeps a sync connection and a live chat connection
// uses one of the room's eight slots instead of two.
//
// Direct addresses in cfg are still tried first, exactly as they are for a
// single-connection dial; the relay is the last candidate.
//
// dial is how one logical connection is opened; nil uses Dial. It exists so a
// test or a fixture can keep deciding how bytes are dialed while still going
// through the link group.
func NewRelayTransport(relay RelayClientConfig, dial func(context.Context, ClientConfig) (*Client, error)) Transport {
	if dial == nil {
		dial = Dial
	}
	return &relayTransport{relay: relay, dial: dial}
}

type relayTransport struct {
	relay RelayClientConfig
	dial  func(context.Context, ClientConfig) (*Client, error)

	mu     sync.Mutex
	closed bool
}

func (t *relayTransport) OpenClient(ctx context.Context, cfg ClientConfig) (core.PairedClient, error) {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil, ErrClientClosed
	}
	// The relay candidate is appended here so a caller never has to know that
	// this transport speaks the relay; an address list that already carries it
	// (ClientConfigWithRelay) is left alone.
	if !hasRelayCandidate(cfg.Addrs) {
		cfg.Addrs = append(append([]string(nil), cfg.Addrs...), RelayCandidateAddr)
	}
	cfg.Dialer = RelayFallbackDialer(cfg.Dialer, t.relay)
	return t.dial(ctx, cfg)
}

func (t *relayTransport) Close() error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	return nil
}

func (t *relayTransport) OpenTunnel(context.Context, ClientConfig, string, int) (StreamConn, error) {
	return nil, ErrTunnelNeedsDirect
}

// hasRelayCandidate reports whether addrs already names the relay.
func hasRelayCandidate(addrs []string) bool {
	for _, addr := range addrs {
		if addr == RelayCandidateAddr {
			return true
		}
	}
	return false
}
