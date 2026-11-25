package mobilehost

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"jijm/internal/remote"
)

func TestDecodeFillsDefaultsAndKeepsSchema(t *testing.T) {
	cfg, err := Decode([]byte(`{"enabled":true,"devices":[{"id":"a","name":"iPhone","psk":"c2VjcmV0","paired_at":5,"last_seen":6}],"relay":{"enabled":true,"url":"https://r","room":"r1","host_key":"k"}}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if cfg.Port != remote.DefaultPort || cfg.Devices == nil {
		t.Fatalf("defaults = %+v", cfg)
	}
	if !cfg.Enabled || !cfg.Relay.Enabled || cfg.Relay.URL != "https://r" || cfg.Relay.Room != "r1" || cfg.Relay.HostKey != "k" {
		t.Fatalf("decoded = %+v", cfg)
	}
	if len(cfg.Devices) != 1 || cfg.Devices[0].ID != "a" || cfg.Devices[0].Name != "iPhone" || cfg.Devices[0].LastSeen != 6 {
		t.Fatalf("devices = %+v", cfg.Devices)
	}

	cfg, err = Decode([]byte("{not json"))
	if err == nil {
		t.Fatal("a damaged file decoded")
	}
	if cfg.Port != remote.DefaultPort || cfg.Devices == nil || cfg.Enabled {
		t.Fatalf("fallback = %+v", cfg)
	}
}

func TestEncodeRoundTripsThePersistedShape(t *testing.T) {
	cfg := Config{
		Enabled: true, Port: 47800, CertPEM: "c", KeyPEM: "k",
		Devices: []remote.Device{{ID: "a", Name: "iPhone", PSK: []byte("secret"), PairedAt: 5, LastSeen: 6}},
		Relay:   RelayConfig{Enabled: true, URL: "https://r", Room: "r1", HostKey: "k"},
	}
	raw, err := Encode(cfg)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if raw[len(raw)-1] != '\n' {
		t.Fatal("encoded file does not end with a newline")
	}
	var shape map[string]any
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatalf("decode shape: %v", err)
	}
	for _, key := range []string{"enabled", "port", "cert_pem", "key_pem", "devices", "relay"} {
		if _, ok := shape[key]; !ok {
			t.Fatalf("encoded shape lacks %q: %v", key, shape)
		}
	}
	back, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode(Encode()): %v", err)
	}
	if back.Port != cfg.Port || len(back.Devices) != 1 || string(back.Devices[0].PSK) != "secret" {
		t.Fatalf("round trip = %+v", back)
	}
}

func TestStateForReportsListenerAndDevices(t *testing.T) {
	cfg := Normalize(Config{Enabled: true, Devices: []remote.Device{
		{Name: "iPhone", LastSeen: 1762764000000},
		{Name: "iPad"},
	}})

	state := StateFor(cfg, true, "", "boom", cfg.Devices)
	if !state.Listening || state.Addr != ":47800" {
		t.Fatalf("listening state = %+v", state)
	}
	if state.Enabled != true || state.Port != remote.DefaultPort || state.LastError != "boom" {
		t.Fatalf("state = %+v", state)
	}
	if len(state.Devices) != 2 || state.Devices[0].Name != "iPhone" ||
		!state.Devices[0].LastSeen.Equal(time.UnixMilli(1762764000000)) {
		t.Fatalf("devices = %+v", state.Devices)
	}
	if !state.Devices[1].LastSeen.IsZero() {
		t.Fatalf("a never-seen device has a time: %+v", state.Devices[1])
	}

	stopped := StateFor(cfg, false, "", "", nil)
	if stopped.Listening || stopped.Addr != "" || len(stopped.Devices) != 0 {
		t.Fatalf("stopped state = %+v", stopped)
	}
}

func TestValidatePortBounds(t *testing.T) {
	for _, port := range []int{remote.MinPort, remote.DefaultPort, remote.MaxPort} {
		if err := ValidatePort(port); err != nil {
			t.Fatalf("ValidatePort(%d) = %v", port, err)
		}
	}
	for _, port := range []int{0, remote.MinPort - 1, remote.MaxPort + 1} {
		if err := ValidatePort(port); !errors.Is(err, ErrPortRange) {
			t.Fatalf("ValidatePort(%d) = %v, want ErrPortRange", port, err)
		}
	}
}
