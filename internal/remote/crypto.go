// Package remote implements the desktop side of the jijm mobile connection:
// pairing primitives, the QUIC transport, the encrypted frame protocol, and
// the projection of desktop state onto a mobile client.
package remote

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"jijm/internal/model"
	"math"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

// Wire constants shared with the iOS client. Directions are the first byte of
// every AEAD nonce; counters start at zero and increase per direction.
const (
	DirectionC2S = model.DirectionC2S
	DirectionS2C = model.DirectionS2C

	// MaxFrameSize caps the ciphertext length of one encrypted frame. The
	// length prefix counts ciphertext bytes, including the 16-byte tag.
	MaxFrameSize = model.MaxFrameSize

	frameHeaderSize = 4
	aeadTagSize     = chacha20poly1305.Overhead
	keySize         = chacha20poly1305.KeySize
)

var (
	ErrFrameMalformed = errors.New("remote: malformed frame")
	ErrFrameTooLarge  = errors.New("remote: frame exceeds 1 MiB")
	ErrFrameAuth      = errors.New("remote: frame authentication failed")
	// ErrHandshakeKey covers a malformed or all-zero X25519 handshake key.
	ErrHandshakeKey = errors.New("remote: invalid handshake key")
)

const x25519KeySize = 32

// NewEphemeralKey returns a fresh X25519 key pair for one handshake. Its
// private half exists only on this connection, which is what makes a later
// PSK leak unable to decrypt recorded traffic.
func NewEphemeralKey() (*ecdh.PrivateKey, error) {
	return ecdh.X25519().GenerateKey(rand.Reader)
}

// EphemeralPublicText renders a public key as the wire carries it: unpadded
// base64url of the 32 raw bytes.
func EphemeralPublicText(key *ecdh.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
}

// ParseEphemeralPublic decodes a wire public key. Anything that is not an
// unpadded base64url 32-byte X25519 key is rejected.
func ParseEphemeralPublic(text string) (*ecdh.PublicKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("%w: decode: %v", ErrHandshakeKey, err)
	}
	if len(raw) != x25519KeySize {
		return nil, fmt.Errorf("%w: %d bytes, want %d", ErrHandshakeKey, len(raw), x25519KeySize)
	}
	key, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHandshakeKey, err)
	}
	return key, nil
}

// SharedSecret runs X25519 and rejects the all-zero output a low-order peer
// point produces. x/crypto's X25519 already refuses one; the explicit check
// keeps the guarantee a property of this function.
func SharedSecret(priv *ecdh.PrivateKey, peer *ecdh.PublicKey) ([]byte, error) {
	if priv == nil || peer == nil {
		return nil, fmt.Errorf("%w: missing key", ErrHandshakeKey)
	}
	secret, err := priv.ECDH(peer)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHandshakeKey, err)
	}
	zero := make([]byte, x25519KeySize)
	if subtle.ConstantTimeCompare(secret, zero) == 1 {
		return nil, fmt.Errorf("%w: all-zero shared secret", ErrHandshakeKey)
	}
	return secret, nil
}

// hmacSHA256 is HMAC-SHA256 over the literal UTF-8 concatenation of parts.
func hmacSHA256(key []byte, parts ...string) []byte {
	mac := hmac.New(sha256.New, key)
	for _, part := range parts {
		mac.Write([]byte(part))
	}
	return mac.Sum(nil)
}

// hkdfSHA256 derives n bytes of HKDF-SHA256 output.
func hkdfSHA256(secret, salt []byte, info string, n int) ([]byte, error) {
	out := make([]byte, n)
	if _, err := io.ReadFull(hkdf.New(sha256.New, secret, salt, []byte(info)), out); err != nil {
		return nil, err
	}
	return out, nil
}

// transcript concatenates the handshake fields exactly as they appear on the
// wire: version rendered as a decimal string.
func transcript(prefix string, version int, fields ...string) []string {
	parts := []string{prefix, fmt.Sprintf("%d", version)}
	return append(parts, fields...)
}

// HelloProof is HMAC-SHA256(psk, "jijm/2 hello" || hv || device_id ||
// c_nonce || client_eph). Binding the client's ephemeral public key means a
// peer cannot swap it for one whose private half it knows.
func HelloProof(psk []byte, version int, deviceID, cNonce, clientEph string) []byte {
	return hmacSHA256(psk, transcript("jijm/2 hello", version, deviceID, cNonce, clientEph)...)
}

// WelcomeProof is HMAC-SHA256(psk, "jijm/2 welcome" || hv || device_id ||
// c_nonce || s_nonce || client_eph || server_eph). It covers the full
// transcript, including both ephemeral keys, so neither side can be swapped.
func WelcomeProof(psk []byte, version int, deviceID, cNonce, sNonce, clientEph, serverEph string) []byte {
	return hmacSHA256(psk, transcript("jijm/2 welcome", version, deviceID, cNonce, sNonce, clientEph, serverEph)...)
}

func TunnelProof(psk []byte, version int, deviceID, cNonce, host string, port int) []byte {
	return hmacSHA256(psk, transcript("jijm-tunnel-hello/1", version, deviceID, cNonce, host, strconv.Itoa(port))...)
}

// SessionKeys derives the per-direction frame keys from the handshake:
//
//	salt   = SHA-256("jijm/1 key" || hv || device_id || c_nonce || s_nonce ||
//	                 client_eph || server_eph || shared_secret)
//	keyC2S = HKDF-SHA256(psk, salt, "jijm/1 c2s", 32)
//	keyS2C = HKDF-SHA256(psk, salt, "jijm/1 s2c", 32)
//
// The PSK remains the authenticating input; the ephemeral shared secret in
// the salt is what a later PSK leak cannot recreate.
func SessionKeys(psk []byte, version int, deviceID, cNonce, sNonce, clientEph, serverEph string, sharedSecret []byte) (c2s, s2c []byte) {
	saltInput := transcript("jijm/1 key", version, deviceID, cNonce, sNonce, clientEph, serverEph)
	hasher := sha256.New()
	hasher.Write([]byte(concat(saltInput)))
	hasher.Write(sharedSecret)
	salt := hasher.Sum(nil)
	c2s, _ = hkdfSHA256(psk, salt, "jijm/1 c2s", keySize)
	s2c, _ = hkdfSHA256(psk, salt, "jijm/1 s2c", keySize)
	return c2s, s2c
}

func concat(parts []string) string {
	total := 0
	for _, part := range parts {
		total += len(part)
	}
	buf := make([]byte, 0, total)
	for _, part := range parts {
		buf = append(buf, part...)
	}
	return string(buf)
}

// sealAEAD and openAEAD wrap ChaCha20-Poly1305 with an explicit nonce and AAD.
func sealAEAD(key, nonce, aad, plaintext []byte) []byte {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil
	}
	return aead.Seal(nil, nonce, plaintext, aad)
}

func openAEAD(key, nonce, aad, ciphertext []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nonce, ciphertext, aad)
}

// nonceFor builds the 12-byte frame nonce: one direction byte followed by an
// 11-byte big-endian counter (the high three counter bytes stay zero).
func nonceFor(direction int, counter uint64) []byte {
	var nonce [12]byte
	nonce[0] = byte(direction)
	binary.BigEndian.PutUint64(nonce[4:], counter)
	return nonce[:]
}

func validDirection(direction int) bool {
	return direction == DirectionC2S || direction == DirectionS2C
}

// frameCoder seals and opens the length-prefixed frames of one connection.
// FrameCodec is the paired (AEAD) implementation; plainFrameCodec serves a
// same-user local socket, where the kernel already authenticated both ends.
type frameCoder interface {
	Seal(direction int, plaintext []byte) []byte
	Open(direction int, frame []byte) ([]byte, error)
}

// FrameCodec seals and opens length-prefixed encrypted frames. Each codec owns
// independent send and receive counters per direction, so peers must open
// frames in the order they were sealed. A failed Open does not advance the
// receive counter.
type FrameCodec struct {
	keys      [2][]byte
	sendCount [2]uint64
	recvCount [2]uint64
}

// NewFrameCodec returns a codec for the given direction keys.
func NewFrameCodec(c2s, s2c []byte) *FrameCodec {
	return &FrameCodec{keys: [2][]byte{c2s, s2c}}
}

// Seal encrypts plaintext for the given direction and returns the frame:
// [u32 LE ciphertext length][ciphertext || tag]. It returns nil when the
// direction is invalid or the plaintext would exceed MaxFrameSize.
func (c *FrameCodec) Seal(direction int, plaintext []byte) []byte {
	if c == nil || !validDirection(direction) {
		return nil
	}
	if len(plaintext) > MaxFrameSize-aeadTagSize {
		return nil
	}
	counter := c.sendCount[direction]
	if counter == math.MaxUint64 {
		return nil
	}
	sealed := sealAEAD(c.keys[direction], nonceFor(direction, counter), []byte{byte(direction)}, plaintext)
	if sealed == nil {
		return nil
	}
	c.sendCount[direction] = counter + 1
	frame := make([]byte, frameHeaderSize+len(sealed))
	binary.LittleEndian.PutUint32(frame[:frameHeaderSize], uint32(len(sealed)))
	copy(frame[frameHeaderSize:], sealed)
	return frame
}

// Open authenticates and decrypts one frame received for the given direction.
// Frames must arrive in seal order; tampered, replayed, out-of-order, and
// oversized frames are rejected.
func (c *FrameCodec) Open(direction int, frame []byte) ([]byte, error) {
	if c == nil || !validDirection(direction) {
		return nil, fmt.Errorf("remote: invalid direction %d", direction)
	}
	if len(frame) < frameHeaderSize+aeadTagSize {
		return nil, ErrFrameMalformed
	}
	size := binary.LittleEndian.Uint32(frame[:frameHeaderSize])
	if size > MaxFrameSize {
		return nil, ErrFrameTooLarge
	}
	if int(size) != len(frame)-frameHeaderSize || int(size) < aeadTagSize {
		return nil, ErrFrameMalformed
	}
	counter := c.recvCount[direction]
	if counter == math.MaxUint64 {
		return nil, ErrFrameMalformed
	}
	plaintext, err := openAEAD(c.keys[direction], nonceFor(direction, counter), []byte{byte(direction)}, frame[frameHeaderSize:])
	if err != nil {
		return nil, ErrFrameAuth
	}
	c.recvCount[direction] = counter + 1
	return plaintext, nil
}
