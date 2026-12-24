package remote

import (
	"errors"
	"net"
	"strconv"
	"time"
)

type MirrorOptions struct {
	Host string

	Port int

	Open StreamOpener

	Name string

	Bind net.IP
}

type PreviewMirror struct {
	entry *previewProxyEntry
}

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

func (m *PreviewMirror) Origin() string { return m.entry.proxyOrigin }

func (m *PreviewMirror) Port() int { return m.entry.listenPort }

func (m *PreviewMirror) Close() error {
	if m == nil || m.entry == nil {
		return nil
	}
	m.entry.close()
	return nil
}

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
