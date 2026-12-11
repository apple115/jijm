package remote

import (
	"strings"
	"time"
)

// PairedHostDial is one paired host as the primitives a dial needs. It exists
// so the GUI shell and the headless host, which keep different record types,
// build the same ClientConfig and RelayClientConfig from one place: the
// construction is the wire contract, the record is each side's own storage.
//
// A local record is one host on this machine reached through its Unix socket:
// it has no address list, no certificate, no key and no relay.
type PairedHostDial struct {
	Local           bool
	Socket          string
	Addrs           []string
	CertFingerprint string
	DeviceID        string
	DeviceName      string
	PSK             []byte
	// Link is the relay link group the host's sockets share. The caller
	// derives it from its own host id; empty opens an ungrouped socket.
	Link        string
	RelayURL    string
	Room        string
	DialTimeout time.Duration
}

// ClientConfig is the handshake and budget half of the dial: the direct
// endpoints plus the identity a handshake needs. The relay is not part of it —
// RelayConfig carries it and the transport (or DialConfig, for a
// single-connection dial) decides when to try it.
func (d PairedHostDial) ClientConfig() ClientConfig {
	cfg := ClientConfig{DeviceID: d.DeviceID, DeviceName: d.DeviceName}
	if d.Local {
		cfg.Addrs = []string{strings.TrimSpace(d.Socket)}
		cfg.Local = true
	} else {
		cfg.Addrs = append([]string(nil), d.Addrs...)
		cfg.CertFingerprint = d.CertFingerprint
		cfg.PSK = d.PSK
	}
	if d.DialTimeout > 0 {
		cfg.ConnectTimeout = d.DialTimeout
		cfg.HandshakeTimeout = d.DialTimeout
	}
	return cfg
}

// RelayConfig is the relay candidate of one host, including the link group its
// sockets share. ok is false for a host with no relay; the caller then dials
// its direct addresses only. A record with just one of URL and room is refused
// earlier by validate, so both-or-neither is the shape here.
func (d PairedHostDial) RelayConfig() (RelayClientConfig, bool) {
	if d.Local || d.RelayURL == "" || d.Room == "" {
		return RelayClientConfig{}, false
	}
	relay := RelayClientConfig{URL: d.RelayURL, Room: d.Room, Link: d.Link}
	if d.DialTimeout > 0 {
		relay.ConnectTimeout = d.DialTimeout
	}
	return relay, true
}

// DialConfig is the whole single-connection config for one host: the direct
// endpoints, then the relay as the last candidate, all under the host's link
// group. It is what a caller that dials without a shared transport uses.
func (d PairedHostDial) DialConfig() ClientConfig {
	cfg := d.ClientConfig()
	if relay, ok := d.RelayConfig(); ok {
		cfg = ClientConfigWithRelay(cfg, relay)
	}
	return cfg
}
