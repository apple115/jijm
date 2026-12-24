package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"jijm/internal/model"
	"net/url"
	"strings"
	"time"
)

const (
	ProtocolVersion = model.ProtocolVersion

	HandshakeVersion = model.HandshakeVersion
	DefaultPort      = model.DefaultPort
	MinPort          = model.MinPort
	MaxPort          = model.MaxPort
	PSKSize          = model.PSKSize

	PendingPairingTTL = model.PendingPairingTTL
)

type Device = model.Device

type deviceJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PSK      string `json:"psk"`
	PairedAt int64  `json:"paired_at"`
	LastSeen int64  `json:"last_seen"`
}

var NewDevice = model.NewDevice

func newDeviceID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

type PendingPairing struct {
	DeviceID  string
	CreatedAt time.Time
}

func NewPendingPairing(deviceID string, now time.Time) PendingPairing {
	return PendingPairing{DeviceID: deviceID, CreatedAt: now}
}

func (p PendingPairing) Expired(now time.Time) bool {
	return !now.Before(p.CreatedAt.Add(PendingPairingTTL))
}

type Pairing = model.Pairing

var pairingHostKinds = map[string]bool{"macos": true, "linux": true, "vps": true}

func validatePairing(p Pairing) error {
	if p.Version != ProtocolVersion {
		return fmt.Errorf("remote: unsupported pairing version %d", p.Version)
	}
	if p.DeviceID == "" {
		return errors.New("remote: pairing has no device id")
	}
	if len(p.HostName) > 255 {
		return errors.New("remote: pairing host name is too long")
	}
	if len(p.PSK) != PSKSize {
		return fmt.Errorf("remote: pairing psk is %d bytes, want %d", len(p.PSK), PSKSize)
	}
	if p.Port < MinPort || p.Port > MaxPort {
		return fmt.Errorf("remote: pairing port %d out of range", p.Port)
	}
	if !validFingerprint(p.CertFingerprint) {
		return errors.New("remote: pairing fingerprint is not a sha-256 hex digest")
	}
	if p.Relay == "" && p.Room != "" {
		return errors.New("remote: pairing has a relay room without a relay")
	}
	if p.Relay != "" {
		if err := validateRelayBase(p.Relay); err != nil {
			return err
		}
		if !ValidRelayRoom(p.Room) {
			return errors.New("remote: pairing relay room must be 32 lowercase hex characters")
		}
	}
	if len(p.Hosts) == 0 && p.Relay == "" {
		return errors.New("remote: pairing has no hosts")
	}
	for _, host := range p.Hosts {
		if strings.TrimSpace(host) == "" {
			return errors.New("remote: pairing has an empty host")
		}
	}
	identity := p.WorkspaceID != "" || p.HostID != "" || p.HostKind != ""
	if identity {
		if p.WorkspaceID == "" {
			return errors.New("remote: pairing identity has no workspace id")
		}
		if p.HostID == "" {
			return errors.New("remote: pairing identity has no host id")
		}
		if p.HostKind == "" {
			return errors.New("remote: pairing identity has no host kind")
		}
		if !pairingHostKinds[p.HostKind] {
			return fmt.Errorf("remote: pairing host kind %q is not macos, linux or vps", p.HostKind)
		}
	}
	return nil
}

func isDocumentHostID(v string) bool {
	if len(v) != 16 {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validFingerprint(fp string) bool {
	b, err := hex.DecodeString(fp)
	return err == nil && len(b) == sha256.Size
}

var ValidRelayRoom = model.ValidRelayRoom

func canonicalRelayBase(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return trimmed
	}
	return u.String()
}

func validateRelayBase(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("remote: pairing relay is not a valid URL")
	}
	switch u.Scheme {
	case "https", "wss", "http", "ws":
		return nil
	default:
		return fmt.Errorf("remote: pairing relay scheme %q is not supported", u.Scheme)
	}
}

var PairingURI = model.PairingURI

var ParsePairingURI = model.ParsePairingURI
