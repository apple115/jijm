package remote

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"time"
)

type localListener struct {
	*net.UnixListener
	lock *os.File
}

func (l *localListener) Close() error {
	return errors.Join(l.UnixListener.Close(), l.lock.Close())
}

func (s *Server) StartLocal(path string) error {
	if s == nil {
		return errors.New("remote: nil server")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("remote: local socket path is empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("remote: server closed")
	}
	if s.localLn != nil {
		return errors.New("remote: local listener already started")
	}
	ln, err := listenLocal(path)
	if err != nil {
		return err
	}
	s.localLn = ln
	s.localUID.Store(uint32(os.Geteuid()))
	go s.acceptLocal(ln)
	return nil
}

func (s *Server) acceptLocal(ln *localListener) {
	for {
		conn, err := ln.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.logf("local: accept: %v", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go s.serveLocalConn(conn, ln)
	}
}

func (s *Server) serveLocalConn(conn *net.UnixConn, ln *localListener) {
	uid, err := verifyLocalPeer(conn, s.localUID.Load())
	if err != nil {
		s.logf("local: %v", err)
		_ = conn.Close()
		return
	}

	s.mu.Lock()
	current := s.localLn == ln
	s.mu.Unlock()
	if !current {
		_ = conn.Close()
		return
	}
	c := s.newConn(conn, "local", func() { _ = conn.Close() }, false)
	c.local = true
	c.peerUID = uid
	if !s.registerConn(c) {
		c.close()
		return
	}
	defer s.finishConn(c)
	deadline := time.Now().Add(handshakeTimeout)
	if hello, ok := s.readHello(c, deadline); ok {
		s.serveLocalHello(c, hello, deadline)
	}
}

func (s *Server) serveLocalHello(c *conn, hello helloMessage, deadline time.Time) {
	id, remoteAddr, stream := c.id, c.remoteAddr, c.stream
	if hello.T != "hello" || hello.V != ProtocolVersion || !hello.Local {
		s.logf("conn %s local: unsupported hello type=%q version=%d local=%t", id, remoteAddr, hello.T, hello.V, hello.Local)
		return
	}
	if hello.Tunnel != nil {
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "tunnel requires a network connection"})
		return
	}
	deviceID := strings.TrimSpace(hello.DeviceID)
	if deviceID == "" || len(deviceID) > 128 {
		s.logf("conn %s local: invalid device id", id)
		return
	}
	deviceName := strings.TrimSpace(hello.DeviceName)
	if deviceName == "" {
		deviceName = "jijm GUI"
	}

	welcome, err := json.Marshal(welcomeMessage{T: "welcome", V: ProtocolVersion})
	if err != nil {
		s.logf("conn %s local: encode welcome: %v", id, err)
		return
	}
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(welcome, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		s.logf("conn %s local: write welcome: %v", id, err)
		return
	}

	c.mu.Lock()
	c.deviceID = deviceID
	c.deviceName = deviceName
	c.mu.Unlock()
	c.setPlainCodec()
	s.logf("conn %s local: authenticated uid=%d device=%q name=%q conns=%d", id, c.peerUID, deviceID, deviceName, s.Connected())
	s.startServing(c, deviceName)
}
