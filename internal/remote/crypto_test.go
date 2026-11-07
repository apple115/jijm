package remote

import (
	"bytes"
	"crypto/hmac"
	"encoding/binary"
	"encoding/hex"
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

func testSessionMaterial() ([]byte, string, string, string) {
	psk := make([]byte, 32)
	for i := range psk {
		psk[i] = byte(i)
	}
	return psk, "dev-1", "Y05vbmNl", "czNub25jZQ"
}

func TestCryptoHandshakeProofVectors(t *testing.T) {
	// Golden vectors shared with the iOS implementation. The transcript is
	// literal concatenation of these UTF-8 strings (version as decimal):
	//   hello   = "jijm/1 hello"   || v || device_id || c_nonce
	//   welcome = "jijm/1 welcome" || v || device_id || c_nonce || s_nonce
	psk, deviceID, cNonce, sNonce := testSessionMaterial()
	hello := HelloProof(psk, 1, deviceID, cNonce)
	wantHello := mustHex(t, "93e07696322a672e2f6cf964a5e8bc5d705fcdd1805bda2e754f1095cac5732e")
	if !bytes.Equal(hello, wantHello) {
		t.Fatalf("HelloProof = %x, want %x", hello, wantHello)
	}
	welcome := WelcomeProof(psk, 1, deviceID, cNonce, sNonce)
	wantWelcome := mustHex(t, "12d5f74981fe9adbd2bdb92aa68f9c9d0079e138619c3614d2b2fa09036dbcca")
	if !bytes.Equal(welcome, wantWelcome) {
		t.Fatalf("WelcomeProof = %x, want %x", welcome, wantWelcome)
	}
}

func TestCryptoSessionKeyVectors(t *testing.T) {
	// Golden vectors shared with the iOS implementation.
	//   salt   = SHA-256("jijm/1 key" || v || device_id || c_nonce || s_nonce)
	//   keyC2S = HKDF-SHA256(psk, salt, "jijm/1 c2s", 32)
	//   keyS2C = HKDF-SHA256(psk, salt, "jijm/1 s2c", 32)
	psk, deviceID, cNonce, sNonce := testSessionMaterial()
	c2s, s2c := SessionKeys(psk, 1, deviceID, cNonce, sNonce)
	wantC2S := mustHex(t, "66cb89ca6891b97fd9c17e5b90d5c051956e4581e5bd8dd1e46136b15fb5bf40")
	wantS2C := mustHex(t, "d7f8bd1ad6f3400d60ebda4791ebbdacb9ca50086216074e24059bf76d171056")
	if !bytes.Equal(c2s, wantC2S) {
		t.Fatalf("keyC2S = %x, want %x", c2s, wantC2S)
	}
	if !bytes.Equal(s2c, wantS2C) {
		t.Fatalf("keyS2C = %x, want %x", s2c, wantS2C)
	}
	if bytes.Equal(c2s, s2c) {
		t.Fatal("direction keys must differ")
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
