package remote

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// quicTransport carries several logical connections over one QUIC connection.
// Each OpenClient opens another stream and runs the whole PSK hello/welcome
// exchange on it, so every Client keeps its own frame codec, request budget,
// event channel and close: one logical connection ending cancels that stream
// only, and the connection dies only when the transport does.
//
// Sharing needs the host's agreement: the welcome carries the capability bit
// (welcomeMessage.Streams), and a host that does not send it is an older one
// whose accept loop reads exactly one stream. In that case this transport
// dials one connection per Client, which is what every earlier build did.
type quicTransport struct {
	mu     sync.Mutex
	conn   *quic.Conn
	shared bool
	closed bool

	// done is closed by Close. A caller waiting for the first dial selects on
	// it too, so closing the transport ends that wait even when the dial
	// itself is slow.
	done chan struct{}
	// dialing is true while one goroutine dials the first connection, and
	// dialDone is closed when that attempt ends. The other callers wait for
	// the attempt and then retry: opening a stream on the connection it
	// published, or becoming the next dialer. Without this, two concurrent
	// first OpenClients dialed two connections and the later one overwrote
	// t.conn, leaking the earlier connection outside Close's reach.
	dialing  bool
	dialDone chan struct{}

	// tunnelGoodAddr is the direct address that last carried a tunnel, and
	// tunnelGoodAt when. A preview opens several connections in a row, so the
	// working candidate goes first for a while instead of re-paying a failed
	// candidate's timeout each time.
	tunnelGoodAddr string
	tunnelGoodAt   time.Time
}

// NewDirectTransport returns the transport for a host reached by its own
// addresses: one QUIC connection carrying every logical connection when the
// host supports it, one connection per logical connection otherwise.
//
// A client whose config carries its own Dialer keeps dialing per connection:
// that seam names a transport this type cannot open a second stream on (tests
// and fixtures), and guessing otherwise would break it.
func NewDirectTransport() Transport { return &quicTransport{done: make(chan struct{})} }

func (t *quicTransport) OpenClient(ctx context.Context, cfg ClientConfig) (*Client, error) {
	// A caller-installed Dialer names a transport this type cannot open a
	// second stream on. withDefaults fills the field in, so the check has to
	// happen before it.
	customDialer := cfg.Dialer != nil
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil, ErrClientClosed
	}
	if customDialer {
		return dial(ctx, cfg, streamOwnsConn)
	}

	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return nil, ErrClientClosed
		}
		conn := t.conn
		if conn != nil && t.shared {
			t.mu.Unlock()
			return t.openStream(ctx, conn, cfg)
		}
		if t.dialing {
			attempt, closed := t.dialDone, t.done
			t.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-closed:
				return nil, ErrClientClosed
			case <-attempt:
			}
			continue
		}
		// The first logical connection (or an older host, one failed attempt
		// ago): this caller becomes the one dialer for the connection.
		attempt := make(chan struct{})
		t.dialing, t.dialDone = true, attempt
		t.mu.Unlock()

		// The stream the dial opens belongs to this transport when the host
		// agreed to share, so the transport, not the Client, owns the QUIC
		// connection.
		client, err := dial(ctx, cfg, streamInTransit)
		if err != nil {
			t.finishDial(attempt)
			return nil, err
		}
		if client.quicConn != nil && client.serverStreams {
			t.mu.Lock()
			if t.closed {
				t.mu.Unlock()
				t.finishDial(attempt)
				closeDialResult(client)
				return nil, ErrClientClosed
			}
			t.conn, t.shared = client.quicConn, true
			t.mu.Unlock()
			t.finishDial(attempt)
			return client, nil
		}
		if stream, ok := client.stream.(*quicClientStream); ok {
			// An older host: the stream owns its own connection, exactly as
			// before this type existed.
			stream.ownsConn.Store(true)
		}
		t.mu.Lock()
		closed := t.closed
		t.mu.Unlock()
		t.finishDial(attempt)
		if closed {
			closeDialResult(client)
			return nil, ErrClientClosed
		}
		return client, nil
	}
}

// OpenTunnel opens one raw preview tunnel stream. A published shared direct
// connection carries it as another stream, so a tunnel costs no new handshake
// beyond its own; otherwise the direct candidates are dialed in turn, each
// under a short budget, and the address that worked goes first next time.
func (t *quicTransport) OpenTunnel(ctx context.Context, cfg ClientConfig, host string, port int) (StreamConn, error) {
	target, ok := normalizeTunnelTarget(host)
	if !ok || !validTunnelPort(port) {
		return nil, fmt.Errorf("remote: invalid tunnel target %q:%d", host, port)
	}
	// Capture the injected dialer before withDefaults installs dialQUIC: a
	// caller-provided Dialer names a transport this type cannot multiplex.
	dial := cfg.Dialer
	if dial == nil {
		dial = dialQUIC
	}
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, tunnelOpenBudget)
	defer cancel()

	t.mu.Lock()
	closed := t.closed
	conn, shared := t.conn, t.shared
	good, goodAt := t.tunnelGoodAddr, t.tunnelGoodAt
	t.mu.Unlock()
	if closed {
		return nil, ErrClientClosed
	}

	if conn != nil && shared {
		stream, err := conn.OpenStreamSync(ctx)
		if err == nil {
			tunnel, err := openTunnelStream(ctx, &quicClientStream{conn: conn, stream: stream}, cfg, target, port)
			if err != nil {
				cancelQUICStream(stream)
				return nil, err
			}
			return tunnel, nil
		}
		if conn.Context().Err() != nil {
			t.retire(conn)
		}
	}

	addrs := directTunnelAddrs(cfg.Addrs)
	if len(addrs) == 0 {
		return nil, ErrTunnelNeedsDirect
	}
	if good != "" && time.Since(goodAt) < tunnelGoodAddrTTL {
		addrs = moveAddrFirst(addrs, good)
	}
	var lastErr error
	for _, addr := range addrs {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, tunnelCandidateTimeout)
		stream, err := dial(attemptCtx, addr, cfg.CertFingerprint)
		if err != nil {
			attemptCancel()
			lastErr = err
			continue
		}
		if quicStream, ok := stream.(*quicClientStream); ok {
			// This stream is the only reason the connection exists.
			quicStream.ownsConn.Store(true)
		}
		tunnel, err := openTunnelStream(attemptCtx, stream, cfg, target, port)
		attemptCancel()
		if err != nil {
			_ = stream.Close()
			lastErr = err
			continue
		}
		t.rememberTunnelAddr(addr)
		return tunnel, nil
	}
	if lastErr == nil {
		lastErr = ErrTunnelNeedsDirect
	}
	return nil, lastErr
}

// rememberTunnelAddr publishes the address that carried a tunnel.
func (t *quicTransport) rememberTunnelAddr(addr string) {
	t.mu.Lock()
	t.tunnelGoodAddr, t.tunnelGoodAt = addr, time.Now()
	t.mu.Unlock()
}

// openStream adds one logical connection to the shared QUIC connection.
func (t *quicTransport) openStream(ctx context.Context, conn *quic.Conn, cfg ClientConfig) (*Client, error) {
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		// Retire only a connection that is actually dead. A caller's own
		// cancellation or deadline says nothing about the transport: the
		// Clients already riding it keep their connection and stay reachable.
		if conn.Context().Err() != nil {
			t.retire(conn)
		}
		return nil, err
	}
	client, err := handshakeStream(&quicClientStream{conn: conn, stream: stream}, cfg)
	if err != nil {
		cancelQUICStream(stream)
		return nil, err
	}
	return client, nil
}

// finishDial ends the single-flight dial so the waiting callers retry against
// whatever it published.
func (t *quicTransport) finishDial(attempt chan struct{}) {
	t.mu.Lock()
	t.dialing, t.dialDone = false, nil
	t.mu.Unlock()
	close(attempt)
}

// closeDialResult tears down a dial that lost the race with Close. A shared
// client's Close only cancels its own stream, so its QUIC connection has to be
// closed explicitly; for an owned connection that second close is a no-op.
func closeDialResult(client *Client) {
	_ = client.Close()
	if client.quicConn != nil {
		_ = client.quicConn.CloseWithError(0, "")
	}
}

// retire forgets a connection that can no longer open streams, so a later
// OpenClient dials a fresh one instead of retrying a dead transport.
func (t *quicTransport) retire(conn *quic.Conn) {
	t.mu.Lock()
	if t.conn == conn {
		t.conn, t.shared = nil, false
	}
	t.mu.Unlock()
}

// Close tears the shared connection down, which fails every Client it carried.
// A dial already in flight when Close runs is closed when it returns, and its
// caller sees ErrClientClosed.
func (t *quicTransport) Close() error {
	t.mu.Lock()
	conn := t.conn
	alreadyClosed := t.closed
	t.conn, t.shared, t.closed = nil, false, true
	done := t.done
	t.mu.Unlock()
	if !alreadyClosed && done != nil {
		close(done)
	}
	if conn != nil {
		return conn.CloseWithError(0, "")
	}
	return nil
}
