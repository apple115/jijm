package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
)

// One preview page opens about six browser connections, so the transport
// gives a fresh tunnel dial a few seconds per candidate and a generous total
// budget, then remembers the address that worked.
const (
	tunnelCandidateTimeout = 3 * time.Second
	tunnelOpenBudget       = 20 * time.Second
	tunnelGoodAddrTTL      = 10 * time.Minute
)

// openTunnelStream runs the tunnel hello over an already-open byte stream and
// reads the host's one-line ack. It returns the same stream for raw bytes.
func openTunnelStream(ctx context.Context, stream StreamConn, cfg ClientConfig, host string, port int) (StreamConn, error) {
	target, ok := normalizeTunnelTarget(host)
	if !ok || !validTunnelPort(port) {
		return nil, fmt.Errorf("remote: invalid tunnel target %q:%d", host, port)
	}
	cNonce, err := randomToken(32)
	if err != nil {
		return nil, fmt.Errorf("%w: tunnel nonce: %v", ErrHandshake, err)
	}
	hello, err := json.Marshal(helloMessage{
		T:          "hello",
		V:          ProtocolVersion,
		DeviceID:   cfg.DeviceID,
		DeviceName: cfg.DeviceName,
		CNonce:     cNonce,
		Proof:      base64.RawURLEncoding.EncodeToString(TunnelProof(cfg.PSK, ProtocolVersion, cfg.DeviceID, cNonce, target, port)),
		Tunnel:     &tunnelHello{Host: target, Port: port},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode tunnel hello: %v", ErrHandshake, err)
	}
	deadline := time.Now().Add(cfg.HandshakeTimeout)
	if ctx != nil {
		if ctxDeadline, has := ctx.Deadline(); has && ctxDeadline.Before(deadline) {
			deadline = ctxDeadline
		}
	}
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(hello, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		return nil, fmt.Errorf("%w: write tunnel hello: %v", ErrHandshake, err)
	}

	_ = stream.SetReadDeadline(deadline)
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		return nil, fmt.Errorf("%w: read tunnel ack: %v", ErrHandshake, err)
	}
	var ack tunnelAck
	if err := json.Unmarshal(line, &ack); err != nil {
		return nil, fmt.Errorf("%w: decode tunnel ack: %v", ErrHandshake, err)
	}
	if ack.T != "tunnel" {
		return nil, fmt.Errorf("%w: unexpected tunnel ack", ErrHandshake)
	}
	if !ack.OK {
		reason := strings.TrimSpace(ack.Error)
		if reason == "" {
			reason = "host refused the tunnel"
		}
		return nil, fmt.Errorf("%w: %s", ErrTunnelFailed, reason)
	}
	return stream, nil
}

// directTunnelAddrs orders the addresses a tunnel may dial: the relay is never
// one, and the host's own loopback only stands in when nothing else is left.
// Both rules keep a preview from spending its budget on addresses that cannot
// carry it.
func directTunnelAddrs(addrs []string) []string {
	var direct, loopback []string
	seen := make(map[string]bool, len(addrs))
	for _, addr := range addrs {
		addr = strings.TrimSpace(addr)
		if addr == "" || addr == RelayCandidateAddr || seen[addr] {
			continue
		}
		seen[addr] = true
		if isLoopbackAddr(addr) {
			loopback = append(loopback, addr)
			continue
		}
		direct = append(direct, addr)
	}
	if len(direct) == 0 {
		return loopback
	}
	return direct
}

// isLoopbackAddr reports whether host:port names this machine.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// moveAddrFirst returns addrs with addr first, keeping the order of the rest.
func moveAddrFirst(addrs []string, addr string) []string {
	for i, candidate := range addrs {
		if candidate != addr {
			continue
		}
		if i == 0 {
			return addrs
		}
		out := make([]string, 0, len(addrs))
		out = append(out, addr)
		out = append(out, addrs[:i]...)
		out = append(out, addrs[i+1:]...)
		return out
	}
	return addrs
}
