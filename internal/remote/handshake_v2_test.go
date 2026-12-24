package remote

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func newStreamServerPair(t *testing.T, srv *Server) net.Conn {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	go srv.ServeStream(serverSide, "203.0.113.7", func() { _ = serverSide.Close() })
	t.Cleanup(func() { _ = clientSide.Close() })
	return clientSide
}

func writeHandshakeLine(t *testing.T, stream StreamConn, value any) error {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal handshake: %v", err)
	}
	_ = stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer stream.SetWriteDeadline(time.Time{})
	_, err = stream.Write(append(raw, '\n'))
	return err
}

func v2Hello(psk []byte, deviceID, nonce, eph, proofEph string) map[string]any {
	return map[string]any{
		"t": "hello", "v": ProtocolVersion, "hv": HandshakeVersion,
		"device_id": deviceID, "device_name": "iPhone",
		"c_nonce": nonce, "eph": eph,
		"proof": base64.RawURLEncoding.EncodeToString(
			HelloProof(psk, HandshakeVersion, deviceID, nonce, proofEph)),
	}
}

func expectClosedHandshake(t *testing.T, stream StreamConn) {
	t.Helper()
	_ = stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	defer stream.SetReadDeadline(time.Time{})
	if line, err := readHandshakeLine(stream, maxHandshakeLine); err == nil {
		t.Fatalf("server replied to a rejected handshake: %q", line)
	}
}

func TestHandshakeV2RoundTrip(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device)
	stream := newStreamServerPair(t, srv)
	codec, err := testV2Handshake(stream, device.PSK, device.ID, device.Name, randomNonce())
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	client := &streamTestClient{t: t, stream: stream, codec: codec}
	if resp := client.request("ping", nil); !resp.OK {
		t.Fatalf("ping after v2 handshake failed: %+v", resp)
	}
}

func TestHandshakeV2RejectsOldHandshakeVersion(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device)
	stream := newStreamServerPair(t, srv)
	key, err := NewEphemeralKey()
	if err != nil {
		t.Fatal(err)
	}
	eph := EphemeralPublicText(key)
	nonce := randomNonce()

	hello := v2Hello(device.PSK, device.ID, nonce, eph, eph)
	delete(hello, "hv")
	if err := writeHandshakeLine(t, stream, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	if err != nil {
		t.Fatalf("read refusal: %v", err)
	}
	var refusal welcomeMessage
	if err := json.Unmarshal(line, &refusal); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if refusal.T != "welcome" || refusal.Error == "" || refusal.HV != HandshakeVersion {
		t.Fatalf("refusal = %+v, want an explicit unsupported-version welcome", refusal)
	}
	if !strings.Contains(refusal.Error, "handshake version") {
		t.Fatalf("refusal reason = %q", refusal.Error)
	}
}

func TestHandshakeV2RejectsTamperedClientEphemeral(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device)
	stream := newStreamServerPair(t, srv)
	proofKey, err := NewEphemeralKey()
	if err != nil {
		t.Fatal(err)
	}
	sentKey, err := NewEphemeralKey()
	if err != nil {
		t.Fatal(err)
	}
	hello := v2Hello(device.PSK, device.ID, randomNonce(),
		EphemeralPublicText(sentKey), EphemeralPublicText(proofKey))
	if err := writeHandshakeLine(t, stream, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	expectClosedHandshake(t, stream)
}

func TestHandshakeV2RejectsMalformedClientEphemeral(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}

	short := base64.RawURLEncoding.EncodeToString([]byte("short"))
	badProof := base64.RawURLEncoding.EncodeToString(
		HelloProof(device.PSK, HandshakeVersion, device.ID, "nonce-value", short))
	stream := newStreamServerPair(t, newStreamTestServer(t, device))
	if err := writeHandshakeLine(t, stream, map[string]any{
		"t": "hello", "v": ProtocolVersion, "hv": HandshakeVersion,
		"device_id": device.ID, "device_name": "iPhone",
		"c_nonce": "nonce-value", "eph": short, "proof": badProof,
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	expectClosedHandshake(t, stream)
}

func TestHandshakeV2RejectsAllZeroClientEphemeral(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	stream := newStreamServerPair(t, newStreamTestServer(t, device))
	zeroEph := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	hello := v2Hello(device.PSK, device.ID, randomNonce(), zeroEph, zeroEph)
	if err := writeHandshakeLine(t, stream, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	expectClosedHandshake(t, stream)
}

func TestHandshakeV2RejectsOversizedHello(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	stream := newStreamServerPair(t, newStreamTestServer(t, device))
	_ = stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	line := append([]byte(`{"t":"hello","padding":"`), make([]byte, maxHandshakeLine)...)
	line = append(line, []byte(`"}`)...)

	_, _ = stream.Write(append(line, '\n'))
	expectClosedHandshake(t, stream)
}

func fakeWelcomeServer(t *testing.T, stream StreamConn, psk []byte, mutate func(hello helloMessage, welcome *welcomeMessage)) {
	t.Helper()
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	if err != nil {
		return
	}
	var hello helloMessage
	if err := json.Unmarshal(line, &hello); err != nil {
		return
	}
	clientPub, err := ParseEphemeralPublic(hello.Eph)
	if err != nil {
		return
	}
	serverKey, err := NewEphemeralKey()
	if err != nil {
		return
	}
	if _, err := SharedSecret(serverKey, clientPub); err != nil {
		return
	}
	serverEph := EphemeralPublicText(serverKey)
	const sNonce = "server-nonce"
	welcome := welcomeMessage{
		T: "welcome", V: ProtocolVersion, HV: HandshakeVersion,
		SNonce: sNonce, Eph: serverEph,
		Proof: base64.RawURLEncoding.EncodeToString(
			WelcomeProof(psk, HandshakeVersion, hello.DeviceID, hello.CNonce, sNonce, hello.Eph, serverEph)),
	}
	if mutate != nil {
		mutate(hello, &welcome)
	}
	_ = writeHandshakeLine(t, stream, welcome)
}

func clientHandshakeConfig(psk []byte) ClientConfig {
	return ClientConfig{
		DeviceID:         "dev-1",
		DeviceName:       "desktop jijm",
		PSK:              psk,
		HandshakeTimeout: 5 * time.Second,
	}
}

func TestClientHandshakeV2RejectsTamperedServerEphemeral(t *testing.T) {
	psk := make([]byte, PSKSize)
	for i := range psk {
		psk[i] = byte(i)
	}
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close() })
	go func() {
		defer serverSide.Close()
		fakeWelcomeServer(t, serverSide, psk, func(_ helloMessage, welcome *welcomeMessage) {

			other, err := NewEphemeralKey()
			if err != nil {
				return
			}
			welcome.Eph = EphemeralPublicText(other)
		})
	}()
	_, err := handshakeStream(clientSide, clientHandshakeConfig(psk))
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("tampered server ephemeral key error = %v, want ErrHandshake", err)
	}
	if !strings.Contains(err.Error(), "proof") {
		t.Fatalf("error does not name the proof: %v", err)
	}
}

func TestClientHandshakeV2RejectsAllZeroServerEphemeral(t *testing.T) {
	psk := make([]byte, PSKSize)
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close() })
	go func() {
		defer serverSide.Close()
		fakeWelcomeServer(t, serverSide, psk, func(hello helloMessage, welcome *welcomeMessage) {
			zero := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
			welcome.Eph = zero

			welcome.Proof = base64.RawURLEncoding.EncodeToString(
				WelcomeProof(psk, HandshakeVersion, hello.DeviceID, hello.CNonce, welcome.SNonce, hello.Eph, zero))
		})
	}()

	_, err := handshakeStream(clientSide, clientHandshakeConfig(psk))
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("all-zero server ephemeral key error = %v, want ErrHandshake", err)
	}
}

func TestClientHandshakeV2RejectsOldServer(t *testing.T) {
	psk := make([]byte, PSKSize)
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close() })
	go func() {
		defer serverSide.Close()
		if _, err := readHandshakeLine(serverSide, maxHandshakeLine); err != nil {
			return
		}

		_ = writeHandshakeLine(t, serverSide, map[string]any{
			"t": "welcome", "v": ProtocolVersion, "s_nonce": "server-nonce",
			"proof": base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		})
	}()
	_, err := handshakeStream(clientSide, clientHandshakeConfig(psk))
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("old host error = %v, want ErrHandshake", err)
	}
}
