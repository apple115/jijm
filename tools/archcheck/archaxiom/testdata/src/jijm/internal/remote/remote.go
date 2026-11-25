package remote

import "net"

func startAllowedListener() {
	_, _ = net.Listen("tcp", "127.0.0.1:0") // ok: allowlisted transport package
}
