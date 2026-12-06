package remote

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("decode hex %q: %v", s, err)
	}
	return b
}

func TestCryptoHMACSHA256RFC4231(t *testing.T) {
	// RFC 4231, test case 1.
	got := hmacSHA256(bytes.Repeat([]byte{0x0b}, 20), "Hi There")
	want := mustHex(t, "b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7")
	if !hmac.Equal(got, want) {
		t.Fatalf("HMAC-SHA256 = %x, want %x", got, want)
	}
}

func TestCryptoHKDFRFC5869(t *testing.T) {
	// RFC 5869, test case 1.
	ikm := bytes.Repeat([]byte{0x0b}, 22)
	salt := mustHex(t, "000102030405060708090a0b0c")
	info := string(mustHex(t, "f0f1f2f3f4f5f6f7f8f9"))
	got, err := hkdfSHA256(ikm, salt, info, 42)
	if err != nil {
		t.Fatal(err)
	}
	want := mustHex(t, "3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865")
	if !bytes.Equal(got, want) {
		t.Fatalf("HKDF OKM = %x, want %x", got, want)
	}
}

func TestCryptoChaCha20Poly1305RFC8439(t *testing.T) {
	// RFC 8439, section 2.8.2 (AEAD_CHACHA20_POLY1305).
	key := mustHex(t, "808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")
	nonce := mustHex(t, "070000004041424344454647")
	aad := mustHex(t, "50515253c0c1c2c3c4c5c6c7")
	plain := []byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it.")
	want := mustHex(t, "d31a8d34648e60db7b86afbc53ef7ec2a4aded51296e08fea9e2b5a736ee62d6"+
		"3dbea45e8ca9671282fafb69da92728b1a71de0a9e060b2905d6a5b67ecd3b36"+
		"92ddbd7f2d778b8c9803aee328091b58fab324e4fad675945585808b4831d7bc"+
		"3ff4def08e4b7a9de576d26586cec64b6116"+
		"1ae10b594f09e26a7e902ecbd0600691")
	if got := sealAEAD(key, nonce, aad, plain); !bytes.Equal(got, want) {
		t.Fatalf("sealAEAD = %x, want %x", got, want)
	}
	got, err := openAEAD(key, nonce, aad, want)
	if err != nil {
		t.Fatalf("openAEAD: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("openAEAD plaintext = %q, want %q", got, plain)
	}
}

// handshakeVector is the shared Go/Swift fixture. Both implementations read
// the same numbers, so a derivation tweak on one side cannot pass alone.
type handshakeVector struct {
	HandshakeVersion    int    `json:"handshake_version"`
	PSKHex              string `json:"psk_hex"`
	DeviceID            string `json:"device_id"`
	CNonce              string `json:"c_nonce"`
	SNonce              string `json:"s_nonce"`
	ClientEphPrivateHex string `json:"client_eph_private_hex"`
	ClientEphPublic     string `json:"client_eph_public"`
	ServerEphPrivateHex string `json:"server_eph_private_hex"`
	ServerEphPublic     string `json:"server_eph_public"`
	SharedSecretHex     string `json:"shared_secret_hex"`
	HelloProofHex       string `json:"hello_proof_hex"`
	WelcomeProofHex     string `json:"welcome_proof_hex"`
	KeyC2SHex           string `json:"key_c2s_hex"`
	KeyS2CHex           string `json:"key_s2c_hex"`
}

func loadHandshakeVector(t *testing.T) handshakeVector {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "handshake_v2_vectors.json"))
	if err != nil {
		t.Fatalf("read handshake vectors: %v", err)
	}
	var v handshakeVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode handshake vectors: %v", err)
	}
	if v.HandshakeVersion != HandshakeVersion {
		t.Fatalf("vector handshake version = %d, want %d", v.HandshakeVersion, HandshakeVersion)
	}
	return v
}

func TestCryptoHandshakeV2Vectors(t *testing.T) {
	v := loadHandshakeVector(t)
	psk := mustHex(t, v.PSKHex)
	clientKey, err := ecdh.X25519().NewPrivateKey(mustHex(t, v.ClientEphPrivateHex))
	if err != nil {
		t.Fatalf("client private key: %v", err)
	}
	serverKey, err := ecdh.X25519().NewPrivateKey(mustHex(t, v.ServerEphPrivateHex))
	if err != nil {
		t.Fatalf("server private key: %v", err)
	}
	if got := EphemeralPublicText(clientKey); got != v.ClientEphPublic {
		t.Fatalf("client ephemeral public = %q, want %q", got, v.ClientEphPublic)
	}
	if got := EphemeralPublicText(serverKey); got != v.ServerEphPublic {
		t.Fatalf("server ephemeral public = %q, want %q", got, v.ServerEphPublic)
	}

	shared, err := SharedSecret(clientKey, serverKey.PublicKey())
	if err != nil {
		t.Fatalf("client shared secret: %v", err)
	}
	peerShared, err := SharedSecret(serverKey, clientKey.PublicKey())
	if err != nil {
		t.Fatalf("server shared secret: %v", err)
	}
	if !bytes.Equal(shared, peerShared) {
		t.Fatal("X25519 shared secrets differ by direction")
	}
	if !bytes.Equal(shared, mustHex(t, v.SharedSecretHex)) {
		t.Fatalf("shared secret = %x, want %s", shared, v.SharedSecretHex)
	}

	hello := HelloProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.ClientEphPublic)
	if !bytes.Equal(hello, mustHex(t, v.HelloProofHex)) {
		t.Fatalf("HelloProof = %x, want %s", hello, v.HelloProofHex)
	}
	welcome := WelcomeProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce, v.ClientEphPublic, v.ServerEphPublic)
	if !bytes.Equal(welcome, mustHex(t, v.WelcomeProofHex)) {
		t.Fatalf("WelcomeProof = %x, want %s", welcome, v.WelcomeProofHex)
	}

	c2s, s2c := SessionKeys(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce, v.ClientEphPublic, v.ServerEphPublic, shared)
	if !bytes.Equal(c2s, mustHex(t, v.KeyC2SHex)) {
		t.Fatalf("keyC2S = %x, want %s", c2s, v.KeyC2SHex)
	}
	if !bytes.Equal(s2c, mustHex(t, v.KeyS2CHex)) {
		t.Fatalf("keyS2C = %x, want %s", s2c, v.KeyS2CHex)
	}
	if bytes.Equal(c2s, s2c) {
		t.Fatal("direction keys must differ")
	}
}

func TestCryptoHandshakeV2ProofsBindTranscript(t *testing.T) {
	v := loadHandshakeVector(t)
	psk := mustHex(t, v.PSKHex)
	hello := HelloProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.ClientEphPublic)
	cases := []struct {
		name  string
		proof []byte
	}{
		{"version", HelloProof(psk, v.HandshakeVersion+1, v.DeviceID, v.CNonce, v.ClientEphPublic)},
		{"device", HelloProof(psk, v.HandshakeVersion, v.DeviceID+"x", v.CNonce, v.ClientEphPublic)},
		{"c_nonce", HelloProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce+"x", v.ClientEphPublic)},
		{"client_eph", HelloProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.ServerEphPublic)},
		{"psk", HelloProof(bytes.Repeat([]byte{0x42}, 32), v.HandshakeVersion, v.DeviceID, v.CNonce, v.ClientEphPublic)},
	}
	for _, tc := range cases {
		if bytes.Equal(tc.proof, hello) {
			t.Fatalf("HelloProof does not bind %s", tc.name)
		}
	}

	welcome := WelcomeProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce, v.ClientEphPublic, v.ServerEphPublic)
	welcomeCases := []struct {
		name  string
		proof []byte
	}{
		{"version", WelcomeProof(psk, v.HandshakeVersion+1, v.DeviceID, v.CNonce, v.SNonce, v.ClientEphPublic, v.ServerEphPublic)},
		{"device", WelcomeProof(psk, v.HandshakeVersion, v.DeviceID+"x", v.CNonce, v.SNonce, v.ClientEphPublic, v.ServerEphPublic)},
		{"c_nonce", WelcomeProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce+"x", v.SNonce, v.ClientEphPublic, v.ServerEphPublic)},
		{"s_nonce", WelcomeProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce+"x", v.ClientEphPublic, v.ServerEphPublic)},
		{"client_eph", WelcomeProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce, v.ServerEphPublic, v.ServerEphPublic)},
		{"server_eph", WelcomeProof(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce, v.ClientEphPublic, v.ClientEphPublic)},
	}
	for _, tc := range welcomeCases {
		if bytes.Equal(tc.proof, welcome) {
			t.Fatalf("WelcomeProof does not bind %s", tc.name)
		}
	}
}

func TestCryptoHandshakeV2SessionKeysUseSharedSecret(t *testing.T) {
	v := loadHandshakeVector(t)
	psk := mustHex(t, v.PSKHex)
	shared := mustHex(t, v.SharedSecretHex)
	other := append([]byte(nil), shared...)
	other[0] ^= 0xff
	c2s, s2c := SessionKeys(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce, v.ClientEphPublic, v.ServerEphPublic, shared)
	otherC2S, otherS2C := SessionKeys(psk, v.HandshakeVersion, v.DeviceID, v.CNonce, v.SNonce, v.ClientEphPublic, v.ServerEphPublic, other)
	if bytes.Equal(c2s, otherC2S) || bytes.Equal(s2c, otherS2C) {
		t.Fatal("session keys do not depend on the ephemeral shared secret")
	}
}

func TestCryptoHandshakeV2RejectsMalformedKeys(t *testing.T) {
	for _, text := range []string{"", "AAAA", strings.Repeat("A", 44), "not base64!!"} {
		if _, err := ParseEphemeralPublic(text); err == nil {
			t.Fatalf("ParseEphemeralPublic accepted %q", text)
		}
	}
	key, err := NewEphemeralKey()
	if err != nil {
		t.Fatal(err)
	}
	valid := EphemeralPublicText(key)
	if _, err := ParseEphemeralPublic(valid); err != nil {
		t.Fatalf("ParseEphemeralPublic rejected a valid key: %v", err)
	}
}

func TestCryptoHandshakeV2RejectsLowOrderSharedSecret(t *testing.T) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	zeroPub, err := ecdh.X25519().NewPublicKey(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SharedSecret(priv, zeroPub); err == nil {
		t.Fatal("all-zero peer key produced a shared secret")
	}
	// The canonical low-order point 1 must be refused too.
	one := make([]byte, 32)
	one[0] = 1
	lowOrder, err := ecdh.X25519().NewPublicKey(one)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SharedSecret(priv, lowOrder); err == nil {
		t.Fatal("low-order peer key produced a shared secret")
	}
}

func testCodec(t *testing.T) *FrameCodec {
	t.Helper()
	return NewFrameCodec(bytes.Repeat([]byte{0x11}, 32), bytes.Repeat([]byte{0x22}, 32))
}

func TestCryptoFrameRoundTrip(t *testing.T) {
	codec := testCodec(t)
	frames := [][]byte{
		codec.Seal(DirectionC2S, []byte("hello")),
		codec.Seal(DirectionC2S, []byte("world")),
	}
	for i, frame := range frames {
		if len(frame) < 4 {
			t.Fatalf("frame %d too short: %d bytes", i, len(frame))
		}
		if got, want := binary.LittleEndian.Uint32(frame[:4]), uint32(len(frame)-4); got != want {
			t.Fatalf("frame %d length prefix = %d, want %d", i, got, want)
		}
	}
	peer := testCodec(t)
	for i, want := range []string{"hello", "world"} {
		got, err := peer.Open(DirectionC2S, frames[i])
		if err != nil {
			t.Fatalf("open frame %d: %v", i, err)
		}
		if string(got) != want {
			t.Fatalf("open frame %d = %q, want %q", i, got, want)
		}
	}
}

func TestCryptoFrameRejectsTampered(t *testing.T) {
	codec := testCodec(t)
	frame := codec.Seal(DirectionC2S, []byte("hello"))
	frame[len(frame)-1] ^= 0xff
	if _, err := testCodec(t).Open(DirectionC2S, frame); err == nil {
		t.Fatal("tampered frame was accepted")
	}
}

func TestCryptoFrameRejectsWrongDirection(t *testing.T) {
	codec := testCodec(t)
	frame := codec.Seal(DirectionC2S, []byte("hello"))
	if _, err := testCodec(t).Open(DirectionS2C, frame); err == nil {
		t.Fatal("frame opened with the wrong direction")
	}
}

func TestCryptoFrameRejectsOutOfOrderAndReplay(t *testing.T) {
	codec := testCodec(t)
	first := codec.Seal(DirectionC2S, []byte("first"))
	second := codec.Seal(DirectionC2S, []byte("second"))
	peer := testCodec(t)
	if _, err := peer.Open(DirectionC2S, second); err == nil {
		t.Fatal("out-of-order frame was accepted")
	}
	if _, err := peer.Open(DirectionC2S, first); err != nil {
		t.Fatalf("in-order frame after rejection: %v", err)
	}
	if _, err := peer.Open(DirectionC2S, first); err == nil {
		t.Fatal("replayed frame was accepted")
	}
}

func TestCryptoFrameRejectsOversized(t *testing.T) {
	if frame := testCodec(t).Seal(DirectionC2S, make([]byte, MaxFrameSize)); frame != nil {
		t.Fatalf("Seal accepted a %d-byte plaintext", MaxFrameSize)
	}
	oversized := make([]byte, 4+MaxFrameSize+1)
	binary.LittleEndian.PutUint32(oversized[:4], MaxFrameSize+1)
	if _, err := testCodec(t).Open(DirectionC2S, oversized); err == nil {
		t.Fatal("frame over 1 MiB was accepted")
	}
}

func TestCryptoFrameRejectsBadDirection(t *testing.T) {
	codec := testCodec(t)
	if frame := codec.Seal(7, []byte("hello")); frame != nil {
		t.Fatal("Seal accepted direction 7")
	}
	if _, err := codec.Open(7, codec.Seal(DirectionC2S, []byte("hello"))); err == nil {
		t.Fatal("Open accepted direction 7")
	}
}
