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

func hasRelayCandidate(addrs []string) bool {
	for _, addr := range addrs {
		if addr == RelayCandidateAddr {
			return true
		}
	}
	return false
}
