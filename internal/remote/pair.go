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
	// ProtocolVersion is the pairing-link version. It stays 1: the PSK is
	// still the pairing credential.
	ProtocolVersion = 1
	// HandshakeVersion is the application-layer hello/welcome version that
	// both peers must announce. Version 2 adds one X25519 key pair per
	// connection to the PSK proof, so recorded traffic stays undecryptable
	// after the static PSK leaks. A peer that does not announce it is
	// rejected, never downgraded to v1.
	HandshakeVersion = 2
	DefaultPort      = 47800
	MinPort          = 1024
	MaxPort          = 65535
	PSKSize          = 32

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
//
// WorkspaceID, HostID and HostKind are the optional M5 identity: the
// workspace document the phone joins, this host's document id and its role.
// They travel together. A link without any of them is an old link and still
// parses. Hosts stays the transport address list; HostID is never one of
// those addresses.
type Pairing struct {
	Version         int      `json:"version"`
	DeviceID        string   `json:"device_id"`
	DeviceName      string   `json:"device_name"`
	CertFingerprint string   `json:"cert_fingerprint"`
	PSK             []byte   `json:"psk"`
	Port            int      `json:"port"`
	Hosts           []string `json:"hosts,omitempty"`
	Relay           string   `json:"relay,omitempty"`
	Room            string   `json:"room,omitempty"`
	WorkspaceID     string   `json:"workspace,omitempty"`
	HostID          string   `json:"host,omitempty"`
	HostKind        string   `json:"kind,omitempty"`
}

// Host kinds a pairing link may name. A Mac and a Linux host both execute;
// vps is the same Linux build deployed remotely. Keep this list aligned with
// the spec's host roles.
var pairingHostKinds = map[string]bool{"macos": true, "linux": true, "vps": true}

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

// isDocumentHostID reports whether a host-list value is a document host id
// rather than a transport address. The new link carries the id under both
// host_id and the first host value, so an older parser that only knows host
// still sees it; a 16-lowercase-hex value next to workspace/kind is the id.
// Old links have neither workspace nor kind, so their host values are always
// addresses.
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
//
// host is the transport address list that phones have always dialed. When
// the pairing carries document identity, the host id is also the first host
// value and is repeated under host_id: a peer that only reads host (the
// pre-M5 shape) sees the id rather than needing a new key, and this parser
// uses host_id to keep the id out of the address list. workspace and kind
// are plain optional parameters.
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
	if p.HostID != "" {
		// The identity-first host value lets a parser that only knows the
		// old host key find the host id, while host_id makes the split
		// unambiguous for this parser.
		q.Add("host", p.HostID)
		q.Set("host_id", p.HostID)
	}
	for _, host := range p.Hosts {
		q.Add("host", host)
	}
	if p.WorkspaceID != "" {
		q.Set("workspace", p.WorkspaceID)
	}
	if p.HostKind != "" {
		q.Set("kind", p.HostKind)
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
	hosts := append([]string(nil), q["host"]...)
	workspaceID, hostID, hostKind := q.Get("workspace"), q.Get("host_id"), q.Get("kind")
	if q.Has("workspace") && workspaceID == "" {
		return Pairing{}, errors.New("remote: pairing has an empty workspace id")
	}
	if q.Has("host_id") && hostID == "" {
		return Pairing{}, errors.New("remote: pairing has an empty host id")
	}
	if q.Has("kind") && hostKind == "" {
		return Pairing{}, errors.New("remote: pairing has an empty host kind")
	}
	if hostID == "" && !q.Has("host_id") && (workspaceID != "" || hostKind != "") {
		// A link from a peer that only knows the contract's host parameter:
		// the document id is the one 16-hex host value, never an address.
		for i, host := range hosts {
			if !isDocumentHostID(host) {
				continue
			}
			hostID = host
			hosts = append(hosts[:i], hosts[i+1:]...)
			break
		}
	}
	if hostID != "" {
		kept := hosts[:0]
		for _, host := range hosts {
			if host != hostID {
				kept = append(kept, host)
			}
		}
		hosts = kept
	}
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
		WorkspaceID:     workspaceID,
		HostID:          hostID,
		HostKind:        hostKind,
	}
	if err := validatePairing(p); err != nil {
		return Pairing{}, err
	}
	return p, nil
}
