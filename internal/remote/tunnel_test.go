package remote

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestTunnelHelloRoundTrip(t *testing.T) {
	hello := helloMessage{
		T:        "hello",
		V:        ProtocolVersion,
		DeviceID: "d1",
		CNonce:   "nonce",
		Proof:    "proof",
		Tunnel:   &tunnelHello{Host: "127.0.0.1", Port: 5173},
	}
	data, err := json.Marshal(hello)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back helloMessage
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.Tunnel == nil || back.Tunnel.Host != "127.0.0.1" || back.Tunnel.Port != 5173 {
		t.Fatalf("tunnel = %+v, want 127.0.0.1:5173", back.Tunnel)
	}

	plain, err := json.Marshal(helloMessage{T: "hello", V: ProtocolVersion})
	if err != nil {
		t.Fatalf("marshal plain: %v", err)
	}
	if bytes.Contains(plain, []byte("tunnel")) {
		t.Fatalf("plain hello carries tunnel: %s", plain)
	}
}

func TestTunnelProofBindsHostAndPort(t *testing.T) {
	psk := []byte("0123456789abcdef0123456789abcdef")
	base := TunnelProof(psk, ProtocolVersion, "device", "nonce", "127.0.0.1", 5173)
	if again := TunnelProof(psk, ProtocolVersion, "device", "nonce", "127.0.0.1", 5173); !bytes.Equal(base, again) {
		t.Fatal("TunnelProof is not deterministic")
	}
	if bytes.Equal(base, TunnelProof(psk, ProtocolVersion, "device", "nonce", "127.0.0.1", 5174)) {
		t.Fatal("TunnelProof does not bind the port")
	}
	if bytes.Equal(base, TunnelProof(psk, ProtocolVersion, "device", "nonce", "::1", 5173)) {
		t.Fatal("TunnelProof does not bind the target host")
	}
	if bytes.Equal(base, TunnelProof(psk, ProtocolVersion, "device", "other", "127.0.0.1", 5173)) {
		t.Fatal("TunnelProof does not bind the client nonce")
	}
	if bytes.Equal(base, HelloProof(psk, HandshakeVersion, "device", "nonce", "eph")) {
		t.Fatal("TunnelProof equals HelloProof for different domain inputs")
	}
}

func TestNormalizeTunnelTarget(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"localhost", "localhost", true},
		{"LOCALHOST", "localhost", true},
		{"127.0.0.1", "127.0.0.1", true},
		{"::1", "::1", true},
		{"[::1]", "::1", true},
		{"0.0.0.0", "127.0.0.1", true},
		{" 127.0.0.1 ", "127.0.0.1", true},
		{"example.com", "", false},
		{"192.168.1.2", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeTunnelTarget(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("normalizeTunnelTarget(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestValidTunnelPort(t *testing.T) {
	for _, port := range []int{1024, 5173, 65535} {
		if !validTunnelPort(port) {
			t.Errorf("port %d rejected", port)
		}
	}
	for _, port := range []int{-1, 0, 80, 443, 22, 1023, 65536} {
		if validTunnelPort(port) {
			t.Errorf("port %d accepted", port)
		}
	}
}
