//go:build (!darwin || ios) && !linux

package remote

import (
	"errors"
	"net"
)

func peerUID(*net.UnixConn) (uint32, error) {
	return 0, errors.New("remote: peer credentials are unsupported on this platform")
}
