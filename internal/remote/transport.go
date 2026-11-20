package remote

import (
	"context"
	"errors"
	"sync"
)

// ErrTunnelNeedsDirect reports that a transport cannot carry a preview tunnel.
// The relay is a plaintext byte pipe, so v1 tunnels over direct QUIC only.
var ErrTunnelNeedsDirect = errors.New("remote: preview tunnel needs a direct connection")

// ErrTunnelFailed reports that a host answered the tunnel hello with a
// refusal or an unreachable target, as opposed to a transport problem.
var ErrTunnelFailed = errors.New("remote: preview tunnel failed")

// TunnelOpener is implemented by transports that can carry one raw preview
// tunnel stream. The returned stream is the host's loopback connection: bytes
// written to it are bytes the target reads.
type TunnelOpener interface {
	OpenTunnel(ctx context.Context, cfg ClientConfig, host string, port int) (StreamConn, error)
}

// Transport is one paired host's underlying transport: the thing several
// logical connections (Clients) can ride at once, so a host pays for one
// transport per pairing instead of one per connection.
//
// A Transport never shares protocol state between its Clients. Each OpenClient
// performs its own PSK handshake and owns its own frame codec, request budget
// and event channel; a slow sync session and a 120-second panel read never
// wait on each other. What they share is only where the bytes travel, which is
// what the relay counts.
//
// Close releases the transport for new Clients. Clients already open close
// themselves, or fail when the shared transport drops underneath them.
type Transport interface {
	// OpenClient opens one logical connection using cfg's identity (device id
	// and PSK) and its request budget. The transport decides where the bytes
	// travel; an address or relay candidate already in cfg is honoured.
	OpenClient(ctx context.Context, cfg ClientConfig) (*Client, error)
	// Close stops the transport. It is safe to call more than once.
	Close() error
}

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

func (t *relayTransport) OpenClient(ctx context.Context, cfg ClientConfig) (*Client, error) {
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

// OpenTunnel refuses: relay bytes are readable by the relay operator, so a
// preview tunnel never travels that path. The caller falls back to a direct
// transport or reports that the host needs a direct route.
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
