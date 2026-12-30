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

const (
	DirectionC2S = model.DirectionC2S
	DirectionS2C = model.DirectionS2C

	MaxFrameSize = model.MaxFrameSize

	frameHeaderSize = 4
	aeadTagSize     = chacha20poly1305.Overhead
	keySize         = chacha20poly1305.KeySize
)

var (
	ErrFrameMalformed = errors.New("remote: malformed frame")
	ErrFrameTooLarge  = errors.New("remote: frame exceeds 1 MiB")
	ErrFrameAuth      = errors.New("remote: frame authentication failed")

	ErrHandshakeKey = errors.New("remote: invalid handshake key")
)

const x25519KeySize = 32

func NewEphemeralKey() (*ecdh.PrivateKey, error) {
	return ecdh.X25519().GenerateKey(rand.Reader)
}

func EphemeralPublicText(key *ecdh.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
}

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

func hmacSHA256(key []byte, parts ...string) []byte {
	mac := hmac.New(sha256.New, key)
	for _, part := range parts {
		mac.Write([]byte(part))
	}
	return mac.Sum(nil)
}

func hkdfSHA256(secret, salt []byte, info string, n int) ([]byte, error) {
	out := make([]byte, n)
	if _, err := io.ReadFull(hkdf.New(sha256.New, secret, salt, []byte(info)), out); err != nil {
		return nil, err
	}
	return out, nil
}

func transcript(prefix string, version int, fields ...string) []string {
	parts := []string{prefix, fmt.Sprintf("%d", version)}
	return append(parts, fields...)
}

func HelloProof(psk []byte, version int, deviceID, cNonce, clientEph string) []byte {
	return hmacSHA256(psk, transcript("jijm/2 hello", version, deviceID, cNonce, clientEph)...)
}

func WelcomeProof(psk []byte, version int, deviceID, cNonce, sNonce, clientEph, serverEph string) []byte {
	return hmacSHA256(psk, transcript("jijm/2 welcome", version, deviceID, cNonce, sNonce, clientEph, serverEph)...)
}

func TunnelProof(psk []byte, version int, deviceID, cNonce, host string, port int) []byte {
	return hmacSHA256(psk, transcript("jijm-tunnel-hello/1", version, deviceID, cNonce, host, strconv.Itoa(port))...)
}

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

func nonceFor(direction int, counter uint64) []byte {
	var nonce [12]byte
	nonce[0] = byte(direction)
	binary.BigEndian.PutUint64(nonce[4:], counter)
	return nonce[:]
}

func validDirection(direction int) bool {
	return direction == DirectionC2S || direction == DirectionS2C
}

type frameCoder interface {
	Seal(direction int, plaintext []byte) []byte
	Open(direction int, frame []byte) ([]byte, error)
}

type FrameCodec struct {
	keys      [2][]byte
	sendCount [2]uint64
	recvCount [2]uint64
}

func NewFrameCodec(c2s, s2c []byte) *FrameCodec {
	return &FrameCodec{keys: [2][]byte{c2s, s2c}}
}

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

const (
	directionDatagramC2S = 0x10
	directionDatagramS2C = 0x11
	datagramHeaderSize   = 8
	// datagramMaxPlaintext bounds one sealed datagram payload; cast
	// frame chunking sizes chunks to fit under it.
	datagramMaxPlaintext = 1024
)

type datagramCoder interface {
	SealDatagramC2S(seq uint64, plaintext []byte) []byte
	OpenDatagramC2S(datagram []byte) (uint64, []byte, error)
	SealDatagramS2C(seq uint64, plaintext []byte) []byte
	OpenDatagramS2C(datagram []byte) (uint64, []byte, error)
}

func (c *FrameCodec) SealDatagramC2S(seq uint64, plaintext []byte) []byte {
	if c == nil || len(c.keys[DirectionC2S]) != keySize || len(plaintext) > 1024 {
		return nil
	}
	var nonce [12]byte
	nonce[0] = directionDatagramC2S
	binary.BigEndian.PutUint64(nonce[4:], seq)
	sealed := sealAEAD(c.keys[DirectionC2S], nonce[:], []byte{directionDatagramC2S}, plaintext)
	if sealed == nil {
		return nil
	}
	out := make([]byte, datagramHeaderSize+len(sealed))
	binary.BigEndian.PutUint64(out[:datagramHeaderSize], seq)
	copy(out[datagramHeaderSize:], sealed)
	return out
}

func (c *FrameCodec) SealDatagramS2C(seq uint64, plaintext []byte) []byte {
	if c == nil || len(c.keys[DirectionS2C]) != keySize || len(plaintext) > datagramMaxPlaintext {
		return nil
	}
	var nonce [12]byte
	nonce[0] = directionDatagramS2C
	binary.BigEndian.PutUint64(nonce[4:], seq)
	sealed := sealAEAD(c.keys[DirectionS2C], nonce[:], []byte{directionDatagramS2C}, plaintext)
	if sealed == nil {
		return nil
	}
	out := make([]byte, datagramHeaderSize+len(sealed))
	binary.BigEndian.PutUint64(out[:datagramHeaderSize], seq)
	copy(out[datagramHeaderSize:], sealed)
	return out
}

func (c *FrameCodec) OpenDatagramS2C(datagram []byte) (uint64, []byte, error) {
	if c == nil || len(c.keys[DirectionS2C]) != keySize {
		return 0, nil, ErrFrameMalformed
	}
	if len(datagram) < datagramHeaderSize+aeadTagSize {
		return 0, nil, ErrFrameMalformed
	}
	seq := binary.BigEndian.Uint64(datagram[:datagramHeaderSize])
	var nonce [12]byte
	nonce[0] = directionDatagramS2C
	binary.BigEndian.PutUint64(nonce[4:], seq)
	plaintext, err := openAEAD(c.keys[DirectionS2C], nonce[:], []byte{directionDatagramS2C}, datagram[datagramHeaderSize:])
	if err != nil {
		return 0, nil, ErrFrameAuth
	}
	return seq, plaintext, nil
}

func (c *FrameCodec) OpenDatagramC2S(datagram []byte) (uint64, []byte, error) {
	if c == nil || len(c.keys[DirectionC2S]) != keySize {
		return 0, nil, ErrFrameMalformed
	}
	if len(datagram) < datagramHeaderSize+aeadTagSize {
		return 0, nil, ErrFrameMalformed
	}
	seq := binary.BigEndian.Uint64(datagram[:datagramHeaderSize])
	var nonce [12]byte
	nonce[0] = directionDatagramC2S
	binary.BigEndian.PutUint64(nonce[4:], seq)
	plaintext, err := openAEAD(c.keys[DirectionC2S], nonce[:], []byte{directionDatagramC2S}, datagram[datagramHeaderSize:])
	if err != nil {
		return 0, nil, ErrFrameAuth
	}
	return seq, plaintext, nil
}
