package hostcore

import (
	"encoding/json"
	"fmt"
	"time"

	"jijm/internal/fileutil"
	"jijm/internal/model"
)

type RelayConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	Room    string `json:"room"`
	HostKey string `json:"host_key"`
	// Only is relay-only mode: the host binds no direct (QUIC) listener and
	// pairing links carry no direct addresses, so the host needs nothing but
	// outbound TCP to the relay. It takes effect on the next Host.Start;
	// toggling it does not add or remove a listener on a running host.
	Only bool `json:"only,omitempty"`
}

type Config struct {
	Enabled bool           `json:"enabled"`
	Port    int            `json:"port"`
	CertPEM string         `json:"cert_pem"`
	KeyPEM  string         `json:"key_pem"`
	Devices []model.Device `json:"devices"`
	Relay   RelayConfig    `json:"relay"`
}

func (cfg *Config) ensureCertificate() error {
	if cfg.CertPEM != "" && cfg.KeyPEM != "" {
		return nil
	}
	certPEM, keyPEM, err := model.GenerateCertificate()
	if err != nil {
		return err
	}
	cfg.CertPEM, cfg.KeyPEM = string(certPEM), string(keyPEM)
	return nil
}

func (cfg RelayConfig) endpoint() (string, string) {
	if cfg.Enabled && cfg.URL != "" && cfg.Room != "" {
		return cfg.URL, cfg.Room
	}
	return "", ""
}

// complete reports whether the relay can actually carry streams: an
// endpoint plus the host key the relay host connection authenticates with.
func (cfg RelayConfig) complete() bool {
	_, room := cfg.endpoint()
	return room != "" && cfg.HostKey != ""
}

var ErrPortRange = fmt.Errorf("端口必须在 %d–%d 之间", model.MinPort, model.MaxPort)

type DeviceState struct {
	Name     string
	LastSeen time.Time
}

type State struct {
	Enabled   bool
	Port      int
	Listening bool
	Addr      string
	LastError string
	// RelayOnly marks a host serving solely through the relay: Listening is
	// then the relay-fed ServeStream, not a bound direct (UDP) listener.
	RelayOnly bool
	Devices   []DeviceState
}

func Default() Config {
	return Config{Port: model.DefaultPort, Devices: []model.Device{}}
}

func Normalize(cfg Config) Config {
	if cfg.Port == 0 {
		cfg.Port = model.DefaultPort
	}
	if cfg.Devices == nil {
		cfg.Devices = []model.Device{}
	}
	return cfg
}

func Decode(raw []byte) (Config, error) {
	cfg := Config{Port: model.DefaultPort}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Default(), err
	}
	return Normalize(cfg), nil
}

func Encode(cfg Config) ([]byte, error) {
	data, err := json.MarshalIndent(Normalize(cfg), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func Save(path string, cfg Config) error {
	return fileutil.WriteJSONAtomicWithOptions(path, Normalize(cfg), fileutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o755,
		NoSync:  true,
	})
}

func ValidatePort(port int) error {
	if port < model.MinPort || port > model.MaxPort {
		return ErrPortRange
	}
	return nil
}

func StateFor(cfg Config, listening bool, addr, lastError string, devices []model.Device) State {
	cfg = Normalize(cfg)
	state := State{
		Enabled:   cfg.Enabled,
		Port:      cfg.Port,
		Listening: listening,
		Addr:      addr,
		LastError: lastError,
		RelayOnly: cfg.Relay.Only,
	}
	if state.Listening && state.Addr == "" {
		state.Addr = fmt.Sprintf(":%d", state.Port)
	}
	for _, device := range devices {
		out := DeviceState{Name: device.Name}
		if device.LastSeen > 0 {
			out.LastSeen = time.UnixMilli(device.LastSeen)
		}
		state.Devices = append(state.Devices, out)
	}
	return state
}
