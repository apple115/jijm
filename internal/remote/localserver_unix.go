//go:build !windows

package remote

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"jijm/internal/fileutil"
)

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
	if err := fileutil.TryLockExclusive(lock); err != nil {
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

func verifyLocalPeer(conn *net.UnixConn, wantUID uint32) (uint32, error) {
	uid, err := peerUID(conn)
	if err != nil {
		return 0, fmt.Errorf("peer uid: %w", err)
	}
	if uid != wantUID {
		return 0, fmt.Errorf("rejected uid=%d (want %d)", uid, wantUID)
	}
	return uid, nil
}
