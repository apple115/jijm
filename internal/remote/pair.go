package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Protocol and pairing constants.
const (
	ProtocolVersion = 1
	DefaultPort     = 47800
	MinPort         = 1024
	MaxPort         = 65535
	PSKSize         = 32

	// PendingPairingTTL is how long a freshly created pairing stays valid.
	PendingPairingTTL = 10 * time.Minute
)

// Device is one paired phone. PSK never leaves the desktop except inside the
// pairing URI; JSON uses raw base64url for it.
type Device struct {
	ID       string
	Name     string
	PSK      []byte
	PairedAt int64
	LastSeen int64
}

type deviceJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PSK      string `json:"psk"`
	PairedAt int64  `json:"paired_at"`
	LastSeen int64  `json:"last_seen"`
}

func (d Device) MarshalJSON() ([]byte, error) {
	return json.Marshal(deviceJSON{
		ID:       d.ID,
		Name:     d.Name,
		PSK:      base64.RawURLEncoding.EncodeToString(d.PSK),
		PairedAt: d.PairedAt,
		LastSeen: d.LastSeen,
	})
}

func (d *Device) UnmarshalJSON(data []byte) error {
	var v deviceJSON
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	psk, err := base64.RawURLEncoding.DecodeString(v.PSK)
	if err != nil {
		return fmt.Errorf("remote: decode device psk: %w", err)
	}
	*d = Device{ID: v.ID, Name: v.Name, PSK: psk, PairedAt: v.PairedAt, LastSeen: v.LastSeen}
	return nil
}

// NewDevice creates a device id and a random 32-byte PSK.
func NewDevice(name string) (Device, error) {
	psk := make([]byte, PSKSize)
	if _, err := rand.Read(psk); err != nil {
		return Device{}, err
	}
	id, err := newDeviceID()
	if err != nil {
		return Device{}, err
	}
	return Device{ID: id, Name: name, PSK: psk, PairedAt: time.Now().UnixMilli()}, nil
}

// newDeviceID returns a random RFC 4122 version 4 UUID.
func newDeviceID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// PendingPairing tracks a pairing created recently enough to accept.
type PendingPairing struct {
	DeviceID  string
	CreatedAt time.Time
}

func NewPendingPairing(deviceID string, now time.Time) PendingPairing {
	return PendingPairing{DeviceID: deviceID, CreatedAt: now}
}

// Expired reports whether the pairing is older than PendingPairingTTL.
func (p PendingPairing) Expired(now time.Time) bool {
	return !now.Before(p.CreatedAt.Add(PendingPairingTTL))
}

// Pairing is the content of a jijm://pair URI.
//
// Relay and Room name an optional WSS relay endpoint. When Relay is set the
// phone may connect through it, and Hosts may be empty; when both are empty
// the URI is exactly the direct-only link it has always been.
type Pairing struct {
	Version         int
	DeviceID        string
	DeviceName      string
	CertFingerprint string
	PSK             []byte
	Port            int
	Hosts           []string
	Relay           string
	Room            string
}

func validatePairing(p Pairing) error {
	if p.Version != ProtocolVersion {
		return fmt.Errorf("remote: unsupported pairing version %d", p.Version)
	}
	if p.DeviceID == "" {
		return errors.New("remote: pairing has no device id")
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
	return nil
}

func validFingerprint(fp string) bool {
	b, err := hex.DecodeString(fp)
	return err == nil && len(b) == sha256.Size
}

// ValidRelayRoom reports whether room is the 32-character lowercase hex id
// the relay protocol uses (16 random bytes).
func ValidRelayRoom(room string) bool {
	if len(room) != 32 || room != strings.ToLower(room) {
		return false
	}
	b, err := hex.DecodeString(room)
	return err == nil && len(b) == 16
}

// canonicalRelayBase renders a relay base in the form a pairing link
// carries: the phone's transport is a WebSocket, so https becomes wss and
// http becomes ws (the loopback fixture). The desktop setting stays https;
// only the link and the parsed pairing model are canonical. A value that
// does not parse is returned unchanged for validation to reject.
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

// validateRelayBase accepts the URL forms a pairing may carry for a relay.
// Production settings only allow https (see mobileRelayConfig); ws:// and
// http:// exist for the loopback fixture the iOS smoke drives.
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

// PairingURI renders the pairing as jijm://pair?v=1&device_id=...&host=...
func PairingURI(p Pairing) (string, error) {
	p.Relay = canonicalRelayBase(p.Relay)
	if err := validatePairing(p); err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("v", strconv.Itoa(p.Version))
	q.Set("device_id", p.DeviceID)
	q.Set("name", base64.RawURLEncoding.EncodeToString([]byte(p.DeviceName)))
	q.Set("port", strconv.Itoa(p.Port))
	q.Set("fp", strings.ToLower(p.CertFingerprint))
	q.Set("psk", base64.RawURLEncoding.EncodeToString(p.PSK))
	for _, host := range p.Hosts {
		q.Add("host", host)
	}
	if p.Relay != "" {
		q.Set("relay", p.Relay)
		q.Set("room", p.Room)
	}
	u := url.URL{Scheme: "jijm", Host: "pair", RawQuery: q.Encode()}
	return u.String(), nil
}

// ParsePairingURI parses and validates a jijm://pair URI.
func ParsePairingURI(raw string) (Pairing, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: parse pairing uri: %w", err)
	}
	if u.Scheme != "jijm" || u.Host != "pair" {
		return Pairing{}, errors.New("remote: not a jijm pair uri")
	}
	q := u.Query()
	version, err := strconv.Atoi(q.Get("v"))
	if err != nil || version != ProtocolVersion {
		return Pairing{}, fmt.Errorf("remote: unsupported pairing version %q", q.Get("v"))
	}
	deviceID := q.Get("device_id")
	if deviceID == "" {
		return Pairing{}, errors.New("remote: pairing has no device id")
	}
	name, err := base64.RawURLEncoding.DecodeString(q.Get("name"))
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: decode pairing name: %w", err)
	}
	port, err := strconv.Atoi(q.Get("port"))
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: bad pairing port %q", q.Get("port"))
	}
	psk, err := base64.RawURLEncoding.DecodeString(q.Get("psk"))
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: decode pairing psk: %w", err)
	}
	hosts := q["host"]
	p := Pairing{
		Version:         version,
		DeviceID:        deviceID,
		DeviceName:      string(name),
		CertFingerprint: strings.ToLower(q.Get("fp")),
		PSK:             psk,
		Port:            port,
		Hosts:           hosts,
		Relay:           canonicalRelayBase(q.Get("relay")),
		Room:            q.Get("room"),
	}
	if err := validatePairing(p); err != nil {
		return Pairing{}, err
	}
	return p, nil
}
