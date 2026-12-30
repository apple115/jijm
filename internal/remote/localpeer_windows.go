//go:build windows

package remote

import (
	"errors"
	"net"
	"path/filepath"
)

func verifyLocalHostPeer(_ *net.UnixConn, socket string) error {
	if !filepath.IsAbs(socket) {
		return errors.New("local socket path must be absolute")
	}
	return verifyDirOwnedByCurrentUser(filepath.Dir(socket))
}
