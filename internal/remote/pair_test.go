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

// TestPairingURICarriesWorkspaceIdentity covers the M5 pairing identity: a
// new link names the workspace, this host and its kind, while the transport
// host addresses keep their own place in the link.
func TestPairingURICarriesWorkspaceIdentity(t *testing.T) {
	p := testPairing()
	p.WorkspaceID = "0123456789abcdef"
	p.HostID = "fedcba9876543210"
	p.HostKind = "linux"
	uri, err := PairingURI(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse %q: %v", uri, err)
	}
	if got.WorkspaceID != p.WorkspaceID || got.HostID != p.HostID || got.HostKind != p.HostKind {
		t.Fatalf("round trip identity = %q/%q/%q, want %q/%q/%q",
			got.WorkspaceID, got.HostID, got.HostKind,
			p.WorkspaceID, p.HostID, p.HostKind)
	}
	if len(got.Hosts) != len(p.Hosts) {
		t.Fatalf("round trip hosts = %v, want %v", got.Hosts, p.Hosts)
	}
	for _, host := range got.Hosts {
		if host == p.HostID {
			t.Fatalf("host id leaked into the transport address list: %v", got.Hosts)
		}
	}
}

// TestPairingURIOldLinkParsesWithoutIdentity covers compatibility: a link
// rendered before identity existed still parses, with the identity fields
// empty.
func TestPairingURIOldLinkParsesWithoutIdentity(t *testing.T) {
	uri, err := PairingURI(testPairing())
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse old link %q: %v", uri, err)
	}
	if got.WorkspaceID != "" || got.HostID != "" || got.HostKind != "" {
		t.Fatalf("old link gained identity %q/%q/%q", got.WorkspaceID, got.HostID, got.HostKind)
	}
	if len(got.Hosts) != 2 {
		t.Fatalf("old link hosts = %v, want the two addresses", got.Hosts)
	}
}

// TestPairingURIRejectsIncompleteIdentity covers partial or invalid identity:
// identity is all-or-none, ids are never empty and the kind is one of the
// three host roles the spec names.
func TestPairingURIRejectsIncompleteIdentity(t *testing.T) {
	valid := testPairing()
	valid.WorkspaceID, valid.HostID, valid.HostKind = "0123456789abcdef", "fedcba9876543210", "macos"
	rendered, err := PairingURI(valid)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(fn func(url.Values)) string {
		u, err := url.Parse(rendered)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		fn(q)
		u.RawQuery = q.Encode()
		return u.String()
	}
	if _, err := PairingURI(Pairing{
		Version: valid.Version, DeviceID: valid.DeviceID, DeviceName: valid.DeviceName,
		CertFingerprint: valid.CertFingerprint, PSK: valid.PSK, Port: valid.Port,
		Hosts: valid.Hosts, HostID: valid.HostID, HostKind: valid.HostKind,
	}); err == nil {
		t.Fatal("PairingURI accepted a host id without a workspace id")
	}
	cases := map[string]string{
		"empty workspace": mutate(func(q url.Values) { q.Set("workspace", "") }),
		"empty host id":   mutate(func(q url.Values) { q.Set("host_id", "") }),
		"missing workspace": mutate(func(q url.Values) {
			q.Del("workspace")
		}),
		"missing host id": mutate(func(q url.Values) {
			q.Del("host_id")
			kept := q["host"][:0]
			for _, host := range q["host"] {
				if len(host) != 16 {
					kept = append(kept, host)
				}
			}
			q["host"] = kept
		}),
		"unknown kind": mutate(func(q url.Values) { q.Set("kind", "windows") }),
		"missing kind": mutate(func(q url.Values) { q.Del("kind") }),
	}
	for name, uri := range cases {
		if _, err := ParsePairingURI(uri); err == nil {
			t.Errorf("%s: %q parsed without error", name, uri)
		}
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

// relayTestRoom is a valid 32-character lowercase hex room id.
const relayTestRoom = "0123456789abcdef0123456789abcdef"

func TestPairingRelayRoundTrip(t *testing.T) {
	p := testPairing()
	p.Relay = "https://jijm-relay.example.workers.dev"
	p.Room = relayTestRoom
	uri, err := PairingURI(p)
	if err != nil {
		t.Fatal(err)
	}
	// The link carries the canonical wss base the phone accepts (spec §9.3);
	// the stored setting stays https.
	const wantRelay = "wss://jijm-relay.example.workers.dev"
	if got := relayQuery(t, uri); got != wantRelay {
		t.Fatalf("link relay = %q, want %q", got, wantRelay)
	}
	got, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse %q: %v", uri, err)
	}
	if got.Relay != wantRelay || got.Room != p.Room {
		t.Fatalf("round trip relay = %q room = %q, want %q / %q", got.Relay, got.Room, wantRelay, p.Room)
	}
	if len(got.Hosts) != len(p.Hosts) {
		t.Fatalf("round trip hosts = %v, want %v", got.Hosts, p.Hosts)
	}
}

// relayQuery returns the relay parameter of a pairing URI, failing the test
// when the URI does not parse.
func relayQuery(t *testing.T, uri string) string {
	t.Helper()
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("parse uri %q: %v", uri, err)
	}
	return u.Query().Get("relay")
}

func TestPairingRelayLinkSchemeFollowsWebSocket(t *testing.T) {
	cases := map[string]string{
		"https://relay.example.workers.dev": "wss://relay.example.workers.dev",
		"http://127.0.0.1:8787":             "ws://127.0.0.1:8787",
		"wss://relay.example.workers.dev":   "wss://relay.example.workers.dev",
	}
	for base, want := range cases {
		p := testPairing()
		p.Relay, p.Room = base, relayTestRoom
		uri, err := PairingURI(p)
		if err != nil {
			t.Fatalf("%s: render pairing: %v", base, err)
		}
		if got := relayQuery(t, uri); got != want {
			t.Errorf("%s: link relay = %q, want %q", base, got, want)
		}
		parsed, err := ParsePairingURI(uri)
		if err != nil {
			t.Fatalf("%s: parse pairing: %v", base, err)
		}
		if parsed.Relay != want {
			t.Errorf("%s: parsed relay = %q, want %q", base, parsed.Relay, want)
		}
	}
}

func TestPairingRelayOnlyNeedsNoHosts(t *testing.T) {
	p := testPairing()
	p.Hosts = nil
	p.Relay = "wss://relay.example.workers.dev"
	p.Room = relayTestRoom
	uri, err := PairingURI(p)
	if err != nil {
		t.Fatalf("relay-only pairing rejected: %v", err)
	}
	got, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse relay-only uri: %v", err)
	}
	if got.Relay != p.Relay || got.Room != p.Room || len(got.Hosts) != 0 {
		t.Fatalf("relay-only round trip = %+v", got)
	}
}

func TestPairingRelayValidation(t *testing.T) {
	cases := map[string]Pairing{
		"relay without room": func() Pairing { p := testPairing(); p.Relay = "https://relay.example"; return p }(),
		"room without relay": func() Pairing { p := testPairing(); p.Room = relayTestRoom; return p }(),
		"relay with no host": func() Pairing { p := testPairing(); p.Relay = "https://"; p.Room = relayTestRoom; return p }(),
		"relay bad scheme":   func() Pairing { p := testPairing(); p.Relay = "ftp://relay.example"; p.Room = relayTestRoom; return p }(),
		"relay file scheme":  func() Pairing { p := testPairing(); p.Relay = "file:///tmp/relay"; p.Room = relayTestRoom; return p }(),
		"room short":         func() Pairing { p := testPairing(); p.Relay = "https://relay.example"; p.Room = "abcd"; return p }(),
		"room uppercase": func() Pairing {
			p := testPairing()
			p.Relay = "https://relay.example"
			p.Room = "0123456789ABCDEF0123456789abcdef"
			return p
		}(),
		"room non-hex": func() Pairing {
			p := testPairing()
			p.Relay = "https://relay.example"
			p.Room = "0123456789abcdef0123456789abcdeg"
			return p
		}(),
		"empty hosts no relay": func() Pairing { p := testPairing(); p.Hosts = nil; return p }(),
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := PairingURI(p); err == nil {
				t.Fatalf("%s: pairing accepted", name)
			}
		})
	}
}

func TestPairingRelayParseRejectsMismatched(t *testing.T) {
	p := testPairing()
	p.Relay = "https://relay.example.workers.dev"
	p.Room = relayTestRoom
	valid, err := PairingURI(p)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(fn func(url.Values)) string {
		u, err := url.Parse(valid)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		fn(q)
		u.RawQuery = q.Encode()
		return u.String()
	}
	cases := map[string]string{
		"missing relay": mutate(func(q url.Values) { q.Del("relay") }),
		"missing room":  mutate(func(q url.Values) { q.Del("room") }),
		"bad scheme":    mutate(func(q url.Values) { q.Set("relay", "ftp://relay.example") }),
		"bad room":      mutate(func(q url.Values) { q.Set("room", "not-hex") }),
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
