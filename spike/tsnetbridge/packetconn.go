package tsnetbridge

import (
	"net"
	"time"
)

type ConnectedPacketConn struct {
	conn net.Conn
}

func NewConnectedPacketConn(conn net.Conn) *ConnectedPacketConn {
	return &ConnectedPacketConn{conn: conn}
}

func (c *ConnectedPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, err := c.conn.Read(p)
	return n, c.conn.RemoteAddr(), err
}

func (c *ConnectedPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	return c.conn.Write(p)
}

func (c *ConnectedPacketConn) Close() error {
	return c.conn.Close()
}

func (c *ConnectedPacketConn) LocalAddr() net.Addr {
	return c.conn.LocalAddr()
}

func (c *ConnectedPacketConn) SetDeadline(t time.Time) error {
	return c.conn.SetDeadline(t)
}

func (c *ConnectedPacketConn) SetReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

func (c *ConnectedPacketConn) SetWriteDeadline(t time.Time) error {
	return c.conn.SetWriteDeadline(t)
}
