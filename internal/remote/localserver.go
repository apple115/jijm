package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type localListener struct {
	*net.UnixListener
	lock *os.File
}

func (l *localListener) Close() error {
	return errors.Join(l.UnixListener.Close(), l.lock.Close())
}

// StartLocal serves the same protocol on a same-user Unix socket. It is
// independent of Start: a host can serve its GUI locally while the network
// listener is disabled, and both can run on one Server.
//
// Access is the socket file's ownership plus the kernel's peer credentials;
// no certificate and no PSK are involved. The path must be inside a directory
// only this user can write.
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

func listenLocal(path string) (_ *localListener, err error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("remote: local socket path must be absolute")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("remote: local socket dir: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !ok || stat.Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("remote: local socket directory must be owned and writable only by this user: %s", dir)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("remote: open local socket lock: %w", err)
	}
	defer func() {
		if err != nil {
			_ = lock.Close()
		}
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("remote: lock local socket: %w", err)
	}
	if err := prepareLocalSocket(path); err != nil {
		return nil, err
	}
	addr := &net.UnixAddr{Name: path, Net: "unix"}
	ln, err := net.ListenUnix("unix", addr)
	if err != nil {
		return nil, fmt.Errorf("remote: listen %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("remote: local socket mode: %w", err)
	}
	return &localListener{UnixListener: ln, lock: lock}, nil
}

// prepareLocalSocket clears a stale socket
// left by a host that exited without unlinking it. A non-socket at the path
// is an error: removing it could destroy a file the caller did not mean to
// replace.
func prepareLocalSocket(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("remote: local socket: %w", err)
	case info.Mode()&os.ModeSocket == 0:
		return fmt.Errorf("remote: %s exists and is not a socket", path)
	}
	if conn, err := net.DialTimeout("unix", path, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		return fmt.Errorf("remote: local socket is in use: %w", syscall.EADDRINUSE)
	} else if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remote: check existing socket: %w", err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remote: remove stale socket: %w", err)
	}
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
	uid, err := peerUID(conn)
	if err != nil {
		s.logf("local: peer uid: %v", err)
		_ = conn.Close()
		return
	}
	if want := s.localUID.Load(); uid != want {
		s.logf("local: rejected uid=%d (want %d)", uid, want)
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

// serveLocalHello authenticates a hello that arrived on a same-user socket.
// The acceptor verified the peer uid, so there is no proof and no session
// keys; the connection still announces its device id and receives the same
// hello event a paired client does.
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
