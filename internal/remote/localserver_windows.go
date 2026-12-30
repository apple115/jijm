//go:build windows

package remote

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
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
	if !info.IsDir() {
		return nil, fmt.Errorf("remote: local socket directory is not a directory: %s", dir)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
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
	return &localListener{UnixListener: ln, lock: lock}, nil
}

func prepareLocalSocket(path string) error {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("remote: local socket: %w", err)
	}
	if conn, err := net.DialTimeout("unix", path, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		return errors.New("remote: local socket is in use")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remote: remove stale socket: %w", err)
	}
	return nil
}

// On Windows, the local socket resides inside the per-user AppData directory
// protected by user ACLs so same-user medium- and high-integrity processes
// can communicate without POSIX SO_PEERCRED.
func verifyLocalPeer(_ *net.UnixConn, _ uint32) (uint32, error) {
	return 0, nil
}
