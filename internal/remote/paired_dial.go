package remote

import (
	"strings"

	"jijm/internal/core"
)

func ClientConfigFor(d core.DialSpec) ClientConfig {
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

func RelayConfigFor(d core.DialSpec) (RelayClientConfig, bool) {
	if d.Local || d.RelayURL == "" || d.Room == "" {
		return RelayClientConfig{}, false
	}
	relay := RelayClientConfig{URL: d.RelayURL, Room: d.Room, Link: d.Link}
	if d.DialTimeout > 0 {
		relay.ConnectTimeout = d.DialTimeout
	}
	return relay, true
}

func DialConfigFor(d core.DialSpec) ClientConfig {
	cfg := ClientConfigFor(d)
	if relay, ok := RelayConfigFor(d); ok {
		cfg = ClientConfigWithRelay(cfg, relay)
	}
	return cfg
}
