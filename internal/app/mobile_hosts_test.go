package app

import (
	"net"
	"reflect"
	"testing"
)

func TestOrderMobileHostsPrefersTailscale(t *testing.T) {
	addrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("192.168.1.103"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("100.93.225.64"), Mask: net.CIDRMask(32, 32)},
		&net.IPNet{IP: net.ParseIP("fd7a:115c:a1e0::1"), Mask: net.CIDRMask(128, 128)},
		&net.IPAddr{IP: net.ParseIP("127.0.0.1")},
		&net.IPAddr{IP: net.ParseIP("fe80::1")},
		// The same LAN address reported twice must appear once.
		&net.IPNet{IP: net.ParseIP("192.168.1.103"), Mask: net.CIDRMask(24, 32)},
	}

	got := orderMobileHosts(addrs)
	want := []string{"100.93.225.64", "fd7a:115c:a1e0::1", "192.168.1.103", "127.0.0.1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("orderMobileHosts = %v, want %v", got, want)
	}

	// Even with nothing bound the simulator's loopback stays a candidate.
	if got := orderMobileHosts(nil); !reflect.DeepEqual(got, []string{"127.0.0.1"}) {
		t.Fatalf("orderMobileHosts(nil) = %v", got)
	}
}
