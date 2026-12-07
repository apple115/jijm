package host

import "testing"

func TestCapsHasTunnel(t *testing.T) {
	if (Caps{Version: HostTunnelAPIVersion - 1}).HasTunnel() {
		t.Fatalf("version %d reports tunnel support", HostTunnelAPIVersion-1)
	}
	if !(Caps{Version: HostTunnelAPIVersion}).HasTunnel() {
		t.Fatalf("version %d does not report tunnel support", HostTunnelAPIVersion)
	}
}
