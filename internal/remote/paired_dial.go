package remote

import (
	"strings"
	"time"
)

type PairedHostDial struct {
	Local           bool
	Socket          string
	Addrs           []string
	CertFingerprint string
	DeviceID        string
	DeviceName      string
	PSK             []byte

	Link        string
	RelayURL    string
	Room        string
	DialTimeout time.Duration
}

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

func (d PairedHostDial) DialConfig() ClientConfig {
	cfg := d.ClientConfig()
	if relay, ok := d.RelayConfig(); ok {
		cfg = ClientConfigWithRelay(cfg, relay)
	}
	return cfg
}
