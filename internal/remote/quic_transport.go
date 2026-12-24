package remote

import (
	"context"
	"fmt"
	"jijm/internal/core"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

type quicTransport struct {
	mu     sync.Mutex
	conn   *quic.Conn
	shared bool
	closed bool

	done chan struct{}

	dialing  bool
	dialDone chan struct{}

	tunnelGoodAddr string
	tunnelGoodAt   time.Time
}

func NewDirectTransport() Transport { return &quicTransport{done: make(chan struct{})} }

func (t *quicTransport) OpenClient(ctx context.Context, cfg ClientConfig) (core.PairedClient, error) {

	customDialer := cfg.Dialer != nil
	cfg = clientConfigWithDefaults(cfg)
	if err := validateClientConfig(cfg); err != nil {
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

		attempt := make(chan struct{})
		t.dialing, t.dialDone = true, attempt
		t.mu.Unlock()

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

func (t *quicTransport) OpenTunnel(ctx context.Context, cfg ClientConfig, host string, port int) (StreamConn, error) {
	target, ok := normalizeTunnelTarget(host)
	if !ok || !validTunnelPort(port) {
		return nil, fmt.Errorf("remote: invalid tunnel target %q:%d", host, port)
	}
	dial := cfg.Dialer
	if dial == nil {
		dial = dialQUIC
	}
	cfg = clientConfigWithDefaults(cfg)
	if err := validateClientConfig(cfg); err != nil {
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

func (t *quicTransport) rememberTunnelAddr(addr string) {
	t.mu.Lock()
	t.tunnelGoodAddr, t.tunnelGoodAt = addr, time.Now()
	t.mu.Unlock()
}

func (t *quicTransport) openStream(ctx context.Context, conn *quic.Conn, cfg ClientConfig) (*Client, error) {
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {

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

func (t *quicTransport) finishDial(attempt chan struct{}) {
	t.mu.Lock()
	t.dialing, t.dialDone = false, nil
	t.mu.Unlock()
	close(attempt)
}

func closeDialResult(client *Client) {
	_ = client.Close()
	if client.quicConn != nil {
		_ = client.quicConn.CloseWithError(0, "")
	}
}

func (t *quicTransport) retire(conn *quic.Conn) {
	t.mu.Lock()
	if t.conn == conn {
		t.conn, t.shared = nil, false
	}
	t.mu.Unlock()
}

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
