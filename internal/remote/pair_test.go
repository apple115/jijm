package remote

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testPairing() Pairing {
	psk := make([]byte, 32)
	for i := range psk {
		psk[i] = byte(i)
	}
	return Pairing{
		Version:         1,
		DeviceID:        "7d6f4f38-6f0a-4c31-9f5d-2a1b6c0d9e42",
		DeviceName:      "Alice 的 iPhone",
		CertFingerprint: strings.Repeat("ab", 32),
		PSK:             psk,
		Port:            47800,
		Hosts:           []string{"192.168.1.10", "{{SERIAL_jn9kx2md}}"},
	}
}

func TestPairingURIRoundTrip(t *testing.T) {
	p := testPairing()
	uri, err := PairingURI(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "jijm://pair?") {
		t.Fatalf("uri = %q, want jijm://pair? prefix", uri)
	}
	got, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse %q: %v", uri, err)
	}
	if got.Version != p.Version || got.DeviceID != p.DeviceID || got.DeviceName != p.DeviceName {
		t.Fatalf("round trip identity = %+v, want %+v", got, p)
	}
	if got.CertFingerprint != p.CertFingerprint || got.Port != p.Port {
		t.Fatalf("round trip cert/port = %+v, want %+v", got, p)
	}
	if !bytes.Equal(got.PSK, p.PSK) {
		t.Fatalf("round trip psk = %x, want %x", got.PSK, p.PSK)
	}
	if len(got.Hosts) != 2 || got.Hosts[0] != p.Hosts[0] || got.Hosts[1] != p.Hosts[1] {
		t.Fatalf("round trip hosts = %v, want %v", got.Hosts, p.Hosts)
	}
}

func TestPairingURIRejectsMalformed(t *testing.T) {
	valid, err := PairingURI(testPairing())
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(key, value string) string {
		u, err := url.Parse(valid)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set(key, value)
		u.RawQuery = q.Encode()
		return u.String()
	}
	drop := func(key string) string {
		u, err := url.Parse(valid)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Del(key)
		u.RawQuery = q.Encode()
		return u.String()
	}
	shortPSK := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	cases := map[string]string{
		"wrong scheme":    strings.Replace(valid, "jijm://", "https://", 1),
		"wrong host":      strings.Replace(valid, "jijm://pair?", "jijm://connect?", 1),
		"unsupported ver": mutate("v", "2"),
		"bad version":     mutate("v", "abc"),
		"port too high":   mutate("port", "70000"),
		"port too low":    mutate("port", "80"),
		"bad port":        mutate("port", "abc"),
		"short psk":       mutate("psk", shortPSK),
		"bad psk":         mutate("psk", "!!!"),
		"missing psk":     drop("psk"),
		"missing device":  drop("device_id"),
		"bad fingerprint": mutate("fp", "zz"),
		"missing fp":      drop("fp"),
		"missing host":    drop("host"),
	}
	for name, uri := range cases {
		if _, err := ParsePairingURI(uri); err == nil {
			t.Errorf("%s: %q parsed without error", name, uri)
		}
	}
}

func TestPairingNewDevice(t *testing.T) {
	d, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.PSK) != 32 {
		t.Fatalf("psk length = %d, want 32", len(d.PSK))
	}
	if len(d.ID) != 36 || strings.Count(d.ID, "-") != 4 {
		t.Fatalf("device id = %q, want uuid shape", d.ID)
	}
	if d.Name != "iPhone" || d.PairedAt <= 0 || d.LastSeen != 0 {
		t.Fatalf("device = %+v", d)
	}
	other, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID == other.ID || bytes.Equal(d.PSK, other.PSK) {
		t.Fatal("two devices share identity or psk")
	}
}

func TestPairingDeviceJSONUsesBase64URL(t *testing.T) {
	d := Device{ID: "dev", Name: "iPhone", PSK: bytes.Repeat([]byte{0xfb, 0xff}, 16), PairedAt: 12, LastSeen: 34}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	psk, ok := fields["psk"].(string)
	if !ok {
		t.Fatalf("psk missing from %s", raw)
	}
	if strings.ContainsAny(psk, "+/=") {
		t.Fatalf("psk %q is not raw base64url", psk)
	}
	if decoded, err := base64.RawURLEncoding.DecodeString(psk); err != nil || !bytes.Equal(decoded, d.PSK) {
		t.Fatalf("psk %q does not round trip: %v", psk, err)
	}
	if fields["id"] != "dev" || fields["name"] != "iPhone" {
		t.Fatalf("json = %s", raw)
	}
	var back Device
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back.PSK, d.PSK) || back.PairedAt != 12 || back.LastSeen != 34 {
		t.Fatalf("round trip = %+v", back)
	}
}

func TestPairingPendingExpiry(t *testing.T) {
	now := time.Unix(1700000000, 0)
	p := NewPendingPairing("dev-1", now)
	if p.Expired(now.Add(9 * time.Minute)) {
		t.Fatal("pending pairing expired early")
	}
	if !p.Expired(now.Add(PendingPairingTTL)) {
		t.Fatal("pending pairing should expire at the ttl")
	}
	if !p.Expired(now.Add(11 * time.Minute)) {
		t.Fatal("pending pairing should expire after the ttl")
	}
}
