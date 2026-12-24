package hostcore

import (
	"encoding/json"
	"fmt"
	"time"

	"jijm/internal/fileutil"
	"jijm/internal/remote"
)

type RelayConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	Room    string `json:"room"`
	HostKey string `json:"host_key"`
}

type Config struct {
	Enabled bool            `json:"enabled"`
	Port    int             `json:"port"`
	CertPEM string          `json:"cert_pem"`
	KeyPEM  string          `json:"key_pem"`
	Devices []remote.Device `json:"devices"`
	Relay   RelayConfig     `json:"relay"`
}

func (cfg *Config) ensureCertificate() error {
	if cfg.CertPEM != "" && cfg.KeyPEM != "" {
		return nil
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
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

var ErrPortRange = fmt.Errorf("端口必须在 %d–%d 之间", remote.MinPort, remote.MaxPort)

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
	Devices   []DeviceState
}

func Default() Config {
	return Config{Port: remote.DefaultPort, Devices: []remote.Device{}}
}

func Normalize(cfg Config) Config {
	if cfg.Port == 0 {
		cfg.Port = remote.DefaultPort
	}
	if cfg.Devices == nil {
		cfg.Devices = []remote.Device{}
	}
	return cfg
}

func Decode(raw []byte) (Config, error) {
	cfg := Config{Port: remote.DefaultPort}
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
	if port < remote.MinPort || port > remote.MaxPort {
		return ErrPortRange
	}
	return nil
}

func StateFor(cfg Config, listening bool, addr, lastError string, devices []remote.Device) State {
	cfg = Normalize(cfg)
	state := State{
		Enabled:   cfg.Enabled,
		Port:      cfg.Port,
		Listening: listening,
		Addr:      addr,
		LastError: lastError,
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
