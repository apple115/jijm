package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"jijm/internal/model"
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

var NewDevice = model.NewDevice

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

func validFingerprint(fp string) bool {
	b, err := hex.DecodeString(fp)
	return err == nil && len(b) == sha256.Size
}

var ValidRelayRoom = model.ValidRelayRoom

var PairingURI = model.PairingURI

var ParsePairingURI = model.ParsePairingURI
