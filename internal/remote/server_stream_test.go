package remote

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// newStreamTestServer builds a server that is never bound: ServeStream is
// the only entry point these tests use.
func newStreamTestServer(t *testing.T, devices ...Device) *Server {
	t.Helper()
	srv := New(Config{
		Port:     DefaultPort,
		Devices:  devices,
		RelayURL: "https://relay.example.workers.dev",
		Room:     relayTestRoom,
	}, newFakeBackend(), func(fn func()) { fn() })
	t.Cleanup(srv.Stop)
	return srv
}

// streamTestClient is one end of an in-memory stream that speaks the
// handshake and frame protocol exactly like the QUIC client.
type streamTestClient struct {
	t      *testing.T
	stream net.Conn
	codec  *FrameCodec
	nextID int64
}

// dialStream hands the server end of a net.Pipe to ServeStream and performs
// the client handshake with an explicit nonce.
func dialStream(t *testing.T, srv *Server, device Device, nonce string) (*streamTestClient, <-chan struct{}) {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	closed := make(chan struct{})
	go srv.ServeStream(serverSide, "203.0.113.7", func() {
		_ = serverSide.Close()
		close(closed)
	})
	client := &streamTestClient{t: t, stream: clientSide}
	t.Cleanup(func() { _ = clientSide.Close() })
	client.writeLine(map[string]any{
		"t": "hello", "v": 1, "device_id": device.ID, "device_name": device.Name,
		"c_nonce": nonce,
		"proof":   base64.RawURLEncoding.EncodeToString(HelloProof(device.PSK, 1, device.ID, nonce)),
	})
	line, err := client.readLine()
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}
	var welcome struct {
		T      string `json:"t"`
		V      int    `json:"v"`
		SNonce string `json:"s_nonce"`
		Proof  string `json:"proof"`
	}
	if err := json.Unmarshal(line, &welcome); err != nil {
		t.Fatalf("decode welcome %q: %v", line, err)
	}
	if welcome.T != "welcome" || welcome.V != 1 {
		t.Fatalf("welcome = %+v", welcome)
	}
	proof, err := base64.RawURLEncoding.DecodeString(welcome.Proof)
	if err != nil {
		t.Fatalf("decode welcome proof: %v", err)
	}
	if want := WelcomeProof(device.PSK, 1, device.ID, nonce, welcome.SNonce); !hmac.Equal(proof, want) {
		t.Fatalf("welcome proof does not verify")
	}
	c2s, s2c := SessionKeys(device.PSK, 1, device.ID, nonce, welcome.SNonce)
	client.codec = NewFrameCodec(c2s, s2c)
	return client, closed
}

func (c *streamTestClient) writeLine(v any) {
	c.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		c.t.Fatal(err)
	}
	_ = c.stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer c.stream.SetWriteDeadline(time.Time{})
	if _, err := c.stream.Write(append(raw, '\n')); err != nil {
		c.t.Fatalf("write handshake: %v", err)
	}
}

func (c *streamTestClient) readLine() ([]byte, error) {
	_ = c.stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer c.stream.SetReadDeadline(time.Time{})
	return readHandshakeLine(c.stream, maxHandshakeLine)
}

func (c *streamTestClient) writeFrame(plaintext []byte) error {
	frame := c.codec.Seal(DirectionC2S, plaintext)
	if frame == nil {
		return errors.New("seal failed")
	}
	_ = c.stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer c.stream.SetWriteDeadline(time.Time{})
	_, err := c.stream.Write(frame)
	return err
}

// request sends one method call and returns its response, skipping events
// the server pushes in between.
func (c *streamTestClient) request(method string, params any) serverMessage {
	c.t.Helper()
	c.nextID++
	payload := map[string]any{"id": c.nextID, "method": method}
	if params != nil {
		payload["params"] = params
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.writeFrame(raw); err != nil {
		c.t.Fatalf("write %s: %v", method, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		msg, err := c.readMessage(time.Until(deadline))
		if err != nil {
			c.t.Fatalf("read %s response: %v", method, err)
		}
		if msg.Event == "" {
			if msg.ID != c.nextID {
				c.t.Fatalf("response id %d, want %d", msg.ID, c.nextID)
			}
			return msg
		}
	}
}

func (c *streamTestClient) readMessage(timeout time.Duration) (serverMessage, error) {
	_ = c.stream.SetReadDeadline(time.Now().Add(timeout))
	defer c.stream.SetReadDeadline(time.Time{})
	var header [4]byte
	if _, err := io.ReadFull(c.stream, header[:]); err != nil {
		return serverMessage{}, err
	}
	size := binary.LittleEndian.Uint32(header[:])
	if size > MaxFrameSize {
		return serverMessage{}, ErrFrameTooLarge
	}
	frame := make([]byte, frameHeaderSize+int(size))
	copy(frame, header[:])
	if _, err := io.ReadFull(c.stream, frame[frameHeaderSize:]); err != nil {
		return serverMessage{}, err
	}
	plaintext, err := c.codec.Open(DirectionS2C, frame)
	if err != nil {
		return serverMessage{}, err
	}
	var msg serverMessage
	if err := json.Unmarshal(plaintext, &msg); err != nil {
		return serverMessage{}, err
	}
	return msg, nil
}

func TestServeStreamHandshakeFramesAndClose(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device)
	nonce := randomNonce()
	client, closed := dialStream(t, srv, device, nonce)

	hello, err := client.readMessage(5 * time.Second)
	if err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if hello.Event != "hello" {
		t.Fatalf("first event = %q, want hello", hello.Event)
	}
	var helloData helloEvent
	if err := json.Unmarshal(hello.Data, &helloData); err != nil {
		t.Fatalf("decode hello: %v", err)
	}
	if helloData.Relay != "https://relay.example.workers.dev" || helloData.Room != relayTestRoom {
		t.Fatalf("hello relay = %+v", helloData)
	}
	if got := srv.Connected(); got != 1 {
		t.Fatalf("connected = %d, want 1", got)
	}

	if err := client.writeFrame([]byte(`{"id":1,"method":"ping"}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	msg, err := client.readMessage(5 * time.Second)
	if err != nil {
		t.Fatalf("read ping response: %v", err)
	}
	if msg.ID != 1 || !msg.OK {
		t.Fatalf("ping response = %+v", msg)
	}

	_ = client.stream.Close()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeStream did not call closeFn after the peer closed")
	}
	deadline := time.Now().Add(5 * time.Second)
	for srv.Connected() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := srv.Connected(); got != 0 {
		t.Fatalf("connected = %d after close, want 0", got)
	}
}

func TestServeStreamRejectsRepeatedHello(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewDevice("iPad")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device, other)
	nonce := randomNonce()

	first, _ := dialStream(t, srv, device, nonce)
	_ = first.stream.Close()

	// The same nonce for the same device must be refused: no welcome arrives
	// and the server hangs up.
	clientSide, serverSide := net.Pipe()
	go srv.ServeStream(serverSide, "203.0.113.7", func() { _ = serverSide.Close() })
	t.Cleanup(func() { _ = clientSide.Close() })
	replay := &streamTestClient{t: t, stream: clientSide}
	replay.writeLine(map[string]any{
		"t": "hello", "v": 1, "device_id": device.ID, "device_name": device.Name,
		"c_nonce": nonce,
		"proof":   base64.RawURLEncoding.EncodeToString(HelloProof(device.PSK, 1, device.ID, nonce)),
	})
	if line, err := replay.readLine(); err == nil {
		t.Fatalf("replayed hello was welcomed: %q", line)
	}

	// A fresh nonce for the same device is accepted.
	fresh, _ := dialStream(t, srv, device, randomNonce())
	_ = fresh.stream.Close()

	// The cache is per device: another device may use the replayed nonce.
	otherClient, _ := dialStream(t, srv, other, nonce)
	_ = otherClient.stream.Close()
}

func TestNonceCacheBoundsAndTTL(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device)
	now := time.Unix(1700000000, 0)

	if !srv.acceptNonce(device.ID, "first", now) {
		t.Fatal("first nonce refused")
	}
	if srv.acceptNonce(device.ID, "first", now.Add(time.Minute)) {
		t.Fatal("repeated nonce accepted inside the TTL")
	}
	if !srv.acceptNonce(device.ID, "first", now.Add(nonceReplayTTL+time.Second)) {
		t.Fatal("nonce refused after the TTL expired")
	}

	now = now.Add(time.Hour)
	for i := 0; i < nonceReplayLimit; i++ {
		if !srv.acceptNonce(device.ID, string(rune('a'+i%26))+string(rune('a'+i/26)), now) {
			t.Fatalf("nonce %d refused", i)
		}
	}
	oldest := string(rune('a'+0)) + string(rune('a'+0))
	if srv.acceptNonce(device.ID, oldest, now) {
		t.Fatal("a nonce at the cache bound was not evicted")
	}
	// The most recent nonces stay replay-protected.
	last := string(rune('a'+((nonceReplayLimit-1)%26))) + string(rune('a'+((nonceReplayLimit-1)/26)))
	if srv.acceptNonce(device.ID, last, now) {
		t.Fatal("the newest nonce was evicted")
	}
}

func TestServeStreamClosedServerRefuses(t *testing.T) {
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := newStreamTestServer(t, device)
	srv.Stop()
	clientSide, serverSide := net.Pipe()
	closed := make(chan struct{})
	go srv.ServeStream(serverSide, "203.0.113.7", func() {
		_ = serverSide.Close()
		close(closed)
	})
	t.Cleanup(func() { _ = clientSide.Close() })
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeStream on a closed server did not reject the stream")
	}
}
