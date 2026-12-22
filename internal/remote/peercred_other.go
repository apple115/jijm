//go:build (!darwin || ios) && !linux

package remote

import (
	"errors"
	"net"
)

// peerUID is unavailable on this platform; local sockets stay disabled.
func peerUID(*net.UnixConn) (uint32, error) {
	return 0, errors.New("remote: peer credentials are unsupported on this platform")
}
