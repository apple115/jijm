package remote

import (
	"errors"
	"net"
	"strconv"
	"time"
)

// MirrorOptions names one loopback app on a paired host to serve on this
// client's own loopback.
type MirrorOptions struct {
	// Host is the app's address on the host: localhost, 127.0.0.1 or ::1.
	Host string
	// Port is the app's port. The mirror keeps the same number when it is free
	// here, so pages that reference their own port keep working.
	Port int
	// Open carries one upstream connection as a stream to the host.
	Open StreamOpener
	// Name labels the host on a failure page; empty uses the loopback address.
	Name string
	// Bind is the loopback address to listen on; nil means 127.0.0.1.
	Bind net.IP
}

// PreviewMirror serves a host loopback app on the client's loopback, so a
// browser there sees a trustworthy origin (http://127.0.0.1) and the bytes
// still travel inside the paired host's encrypted transport.
//
// Every request keeps the authority the app expects: Host, Origin, Referer and
// Location are rewritten to the host's own loopback address, which is what
// hosts that validate their authority (Artideck answers 403 otherwise) need.
type PreviewMirror struct {
	entry *previewProxyEntry
}

// NewPreviewMirror binds 127.0.0.1:opts.Port when it is free and any free port
// otherwise.
func NewPreviewMirror(opts MirrorOptions) (*PreviewMirror, error) {
	host, ok := normalizeTunnelTarget(opts.Host)
	if !ok || !validTunnelPort(opts.Port) {
		return nil, errPreviewBadTarget
	}
	if opts.Open == nil {
		return nil, errors.New("remote: preview mirror needs a stream opener")
	}
	bind := opts.Bind
	if bind == nil {
		bind = net.IPv4(127, 0, 0, 1)
	}
	headerHost := net.JoinHostPort(host, strconv.Itoa(opts.Port))
	entry, err := startPreviewEntry(
		bind,
		false,
		opts.Port,
		opts.Port,
		headerHost,
		"http://"+headerHost,
		"",
		opts.Open,
		host,
		opts.Name,
	)
	if err != nil {
		return nil, err
	}
	return &PreviewMirror{entry: entry}, nil
}

// Origin is the address to open in a browser, without a trailing slash.
func (m *PreviewMirror) Origin() string { return m.entry.proxyOrigin }

// Port is the port the mirror listens on.
func (m *PreviewMirror) Port() int { return m.entry.listenPort }

// Close stops listening and releases every idle upstream stream.
func (m *PreviewMirror) Close() error {
	if m == nil || m.entry == nil {
		return nil
	}
	m.entry.close()
	return nil
}

// tunnelNetConn adapts one tunnel stream to net.Conn for http.Transport. The
// stream has no address pair of its own: everything travels inside the paired
// connection, so the loopback identity is only kept for logging.
type tunnelNetConn struct{ StreamConn }

func (tunnelNetConn) LocalAddr() net.Addr  { return loopbackAddr{} }
func (tunnelNetConn) RemoteAddr() net.Addr { return loopbackAddr{} }

func (c tunnelNetConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

type loopbackAddr struct{}

func (loopbackAddr) Network() string { return "tunnel" }
func (loopbackAddr) String() string  { return "tunnel" }
