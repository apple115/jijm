//go:build darwin || linux

package remote

import (
	"fmt"
	"net"
	"os"
)

func verifyLocalHostPeer(conn *net.UnixConn, _ string) error {
	uid, err := peerUID(conn)
	if err != nil {
		return fmt.Errorf("peer credentials: %w", err)
	}
	if uid != uint32(os.Geteuid()) {
		return fmt.Errorf("host runs as a different user")
	}
	return nil
}
