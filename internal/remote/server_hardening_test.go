package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

// TestServerPublishSealsConcurrentlyWithResponses drives Publish and the
// request handler at the same time. Every frame must decrypt in seal order,
// and every ping must get its response.
func TestServerPublishSealsConcurrentlyWithResponses(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	const requests = 200
	var publishers sync.WaitGroup
	for i := 0; i < requests; i++ {
		version := uint64(100 + i)
		publishers.Add(1)
		go func() {
			defer publishers.Done()
			backend.setSnapshot(Snapshot{
				Version: version,
				Chats: []ChatSummary{{
					ID: "chat-1", Title: "First chat", UpdatedMS: int64(version),
				}},
			})
			srv.Publish()
		}()
		if resp := client.request(t, "ping", nil); !resp.OK {
			t.Fatalf("ping %d failed: %+v", i, resp.Error)
		}
	}
	publishers.Wait()
}

// TestServerPublishSkipsUnreadyConnection pins the resync rule: a connection
// inserted before its handshake finishes must not consume its full-list
// resend, so the first tick after readiness delivers chats, runs and
// projects.
func TestServerPublishSkipsUnreadyConnection(t *testing.T) {
	backend := newFakeBackend()
	srv := New(Config{}, backend, func(fn func()) { fn() })
	c2s := bytes.Repeat([]byte{1}, PSKSize)
	s2c := bytes.Repeat([]byte{2}, PSKSize)
	c := &conn{
		srv:    srv,
		queue:  make(chan []byte, sendQueueSize),
		done:   make(chan struct{}),
		resync: true,
	}
	srv.conns[c] = struct{}{}

	srv.Publish()
	if got := len(c.queue); got != 0 {
		t.Fatalf("unready connection queued %d frames", got)
	}
	c.mu.Lock()
	resync := c.resync
	c.mu.Unlock()
	if !resync {
		t.Fatal("Publish consumed resync before the codec existed")
	}

	c.codec = NewFrameCodec(c2s, s2c)
	srv.Publish()
	if got := len(c.queue); got != 3 {
		t.Fatalf("queued %d list frames after readiness, want 3", got)
	}
	decoder := NewFrameCodec(nil, s2c)
	var names []string
	for i := 0; i < 3; i++ {
		frame := <-c.queue
		raw, err := decoder.Open(DirectionS2C, frame)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		var ev struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("frame %d json: %v", i, err)
		}
		names = append(names, ev.Event)
	}
	for i, want := range []string{"chats", "runs", "projects"} {
		if names[i] != want {
			t.Fatalf("frame %d event = %q, want %q (all: %v)", i, names[i], want, names)
		}
	}
}

// TestServerQueueOverflowClosesConnection pins the overflow rule: a sealed
// frame cannot be skipped, because the receiver's nonce counter would then
// reject every later frame. The connection closes instead, and the client
// reconnects with a fresh handshake and resync.
func TestServerQueueOverflowClosesConnection(t *testing.T) {
	srv := New(Config{}, newFakeBackend(), func(fn func()) { fn() })
	// A bare conn in a test has no QUIC connection; close must tolerate it.
	c := &conn{srv: srv, queue: make(chan []byte, 1), done: make(chan struct{})}

	c.enqueue([]byte("first"))
	if got := len(c.queue); got != 1 {
		t.Fatalf("queued %d frames, want 1", got)
	}
	c.enqueue([]byte("second"))

	select {
	case <-c.done:
	default:
		t.Fatal("queue overflow left the connection open")
	}
	select {
	case frame := <-c.queue:
		if string(frame) != "first" {
			t.Fatalf("queued frame = %q, want the first frame retained", frame)
		}
	default:
		t.Fatal("overflow discarded the already-queued frame")
	}
	if got := len(c.queue); got != 0 {
		t.Fatalf("overflow queued %d more frames after closing", got)
	}
}

// TestServerCountsSealDrops keeps the last-line drop observable: a producer
// that somehow exceeds the frame cap leaves a counter instead of silence.
func TestServerCountsSealDrops(t *testing.T) {
	srv := New(Config{}, newFakeBackend(), func(fn func()) { fn() })
	keys := bytes.Repeat([]byte{3}, PSKSize)
	c := &conn{
		srv:   srv,
		queue: make(chan []byte, sendQueueSize),
		done:  make(chan struct{}),
	}
	c.setCodec(keys, keys)

	c.send(bytes.Repeat([]byte{'x'}, MaxFrameSize))
	if got := srv.SealFailures(); got != 1 {
		t.Fatalf("seal failures = %d, want 1", got)
	}
	if got := len(c.queue); got != 0 {
		t.Fatalf("queued %d frames for a dropped message", got)
	}
}

// TestServerListFrameTrimsOversizeLists protects the frame cap even for a
// backend that returns a list the app projection did not bound.
func TestServerListFrameTrimsOversizeLists(t *testing.T) {
	backend := newFakeBackend()
	title := strings.Repeat("聊", 120)
	chats := make([]ChatSummary, 5000)
	for i := range chats {
		chats[i] = ChatSummary{ID: fmt.Sprintf("chat-%05d", i), Title: title, UpdatedMS: int64(i)}
	}
	backend.setSnapshot(Snapshot{Version: 7, Chats: chats})
	srv := New(Config{}, backend, func(fn func()) { fn() })
	s2c := bytes.Repeat([]byte{4}, PSKSize)
	c := &conn{
		srv:    srv,
		queue:  make(chan []byte, sendQueueSize),
		done:   make(chan struct{}),
		resync: true,
	}
	srv.conns[c] = struct{}{}
	c.setCodec(bytes.Repeat([]byte{5}, PSKSize), s2c)

	srv.Publish()
	if got := len(c.queue); got != 3 {
		t.Fatalf("queued %d list frames, want 3", got)
	}
	decoder := NewFrameCodec(nil, s2c)
	frame := <-c.queue
	if len(frame) > MaxFrameSize {
		t.Fatalf("chats frame = %d bytes, max is %d", len(frame), MaxFrameSize)
	}
	raw, err := decoder.Open(DirectionS2C, frame)
	if err != nil {
		t.Fatalf("open chats frame: %v", err)
	}
	var ev struct {
		Event string `json:"event"`
		Data  struct {
			Chats []ChatSummary `json:"chats"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatalf("decode chats frame: %v", err)
	}
	if ev.Event != "chats" || len(ev.Data.Chats) == 0 || len(ev.Data.Chats) >= len(chats) {
		t.Fatalf("chats event = %q with %d chats, want a bounded list", ev.Event, len(ev.Data.Chats))
	}
	if newest := ev.Data.Chats[len(ev.Data.Chats)-1].ID; newest != chats[len(chats)-1].ID {
		t.Fatalf("newest chat = %q, want %q", newest, chats[len(chats)-1].ID)
	}
}

// TestServerRejectsIdlePreAuthConnection checks that a peer that completes
// the QUIC handshake but never opens the protocol stream cannot hold a
// connection slot: the hello decides admission, so a silent peer holds none,
// and the handshake deadline still tears its transport down.
func TestServerRejectsIdlePreAuthConnection(t *testing.T) {
	old := handshakeTimeout
	handshakeTimeout = 500 * time.Millisecond
	t.Cleanup(func() { handshakeTimeout = old })

	srv, _, _, certPEM := newTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	qconn, err := quic.DialAddr(ctx, srv.Addr().String(), pinningTLSConfig(t, certPEM), &quic.Config{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer qconn.CloseWithError(0, "")

	if got := srv.Connected(); got != 0 {
		t.Fatalf("idle peer holds %d connection slots, want none", got)
	}
	waitFor(t, 2*time.Second, func() bool { return srv.QUICConnections() == 1 })
	waitFor(t, 3*time.Second, func() bool { return srv.QUICConnections() == 0 })
	if got := srv.Connected(); got != 0 {
		t.Fatalf("idle peer left %d connection slots behind", got)
	}
}

// tryDialTestClient performs the PSK handshake and returns the failure
// instead of stopping the test, so rejection can be asserted.
func tryDialTestClient(t *testing.T, addr string, certPEM []byte, device Device) (*testClient, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, addr, pinningTLSConfig(t, certPEM), &quic.Config{})
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*testClient, error) {
		_ = conn.CloseWithError(0, "")
		return nil, err
	}
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return fail(err)
	}
	nonce := randomNonce()
	hello := map[string]any{
		"t": "hello", "v": 1, "device_id": device.ID, "device_name": device.Name,
		"c_nonce": nonce,
		"proof":   base64.RawURLEncoding.EncodeToString(HelloProof(device.PSK, 1, device.ID, nonce)),
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		return fail(err)
	}
	_ = stream.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := stream.Write(append(raw, '\n')); err != nil {
		return fail(err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	if err != nil {
		return fail(err)
	}
	var welcome struct {
		T      string `json:"t"`
		SNonce string `json:"s_nonce"`
		Proof  string `json:"proof"`
	}
	if err := json.Unmarshal(line, &welcome); err != nil {
		return fail(err)
	}
	if welcome.T != "welcome" {
		return fail(fmt.Errorf("unexpected handshake reply %q", welcome.T))
	}
	c2s, s2c := SessionKeys(device.PSK, 1, device.ID, nonce, welcome.SNonce)
	client := &testClient{t: t, conn: conn, stream: stream, codec: NewFrameCodec(c2s, s2c)}
	t.Cleanup(client.close)
	return client, nil
}

// TestServerRejectsExpiredPendingDevice keeps a never-connected pairing
// valid only for PendingPairingTTL; a device that has connected once stays
// valid even with the same PairedAt.
func TestServerRejectsExpiredPendingDevice(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	past := time.Now().Add(-PendingPairingTTL - time.Minute).UnixMilli()

	pending := device
	pending.PairedAt = past
	pending.LastSeen = 0
	srv.SetDevices([]Device{pending})
	if _, err := tryDialTestClient(t, srv.Addr().String(), certPEM, pending); err == nil {
		t.Fatal("expired pending device was accepted")
	}

	seen := pending
	seen.LastSeen = time.Now().UnixMilli()
	srv.SetDevices([]Device{seen})
	client, err := tryDialTestClient(t, srv.Addr().String(), certPEM, seen)
	if err != nil {
		t.Fatalf("authenticated device was rejected: %v", err)
	}
	client.readEvent(t, "hello", 2*time.Second)
}
