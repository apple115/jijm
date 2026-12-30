package model

import (
	"bytes"
	"strings"
	"testing"
)

func TestPairingURIWindowsHostKind(t *testing.T) {
	psk := bytes.Repeat([]byte{0x42}, PSKSize)
	fp := strings.Repeat("ab", 32)
	p := Pairing{
		Version:         ProtocolVersion,
		DeviceID:        "dev-1",
		DeviceName:      "iPhone",
		CertFingerprint: fp,
		PSK:             psk,
		Port:            DefaultPort,
		Hosts:           []string{"192.168.1.50"},
		WorkspaceID:     "0123456789abcdef",
		HostID:          "fedcba9876543210",
		HostKind:        "windows",
		HostName:        "WorkPC",
	}
	uri, err := PairingURI(p)
	if err != nil {
		t.Fatalf("PairingURI: %v", err)
	}
	got, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	if got.HostKind != "windows" {
		t.Fatalf("HostKind = %q, want windows", got.HostKind)
	}
}
