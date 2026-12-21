package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

const relayTestHostKey = "test-host-key-not-a-real-secret"

// fakeRelayDO is a minimal in-process Durable Object: one host socket, up to
// eight device sockets, and the same byte forwarding the Worker performs.
type fakeRelayDO struct {
	room    string
	hostKey string

	mu           sync.Mutex
	host         *websocket.Conn
	hostConnects int
	devices      map[uint32]*websocket.Conn
	nextID       uint32
	opened       chan uint32
}

func newFakeRelayDO(t *testing.T) (*fakeRelayDO, *httptest.Server) {
	t.Helper()
	do := &fakeRelayDO{
		room:    relayTestRoom,
		hostKey: relayTestHostKey,
		devices: map[uint32]*websocket.Conn{},
		opened:  make(chan uint32, 16),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/host", do.handleHost)
	mux.HandleFunc("/v1/device", do.handleDevice)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return do, srv
}

func (d *fakeRelayDO) handleHost(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("room") != d.room {
		http.Error(w, "unknown room", http.StatusForbidden)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+d.hostKey {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	// The Worker forwards a 4-byte conn id plus up to one 64 KiB host
	// message; the library's 32 KiB default would reject a legal frame.
	c.SetReadLimit(relayReadLimit)
	d.mu.Lock()
	old, oldDevices := d.host, d.devices
	d.host = c
	d.devices = map[uint32]*websocket.Conn{}
	d.hostConnects++
	d.mu.Unlock()
	if old != nil {
		_ = old.Close(websocket.StatusTryAgainLater, "host replaced")
	}
	for _, device := range oldDevices {
		_ = device.Close(websocket.StatusTryAgainLater, "host replaced")
	}
	d.readHost(c)
}

func (d *fakeRelayDO) readHost(host *websocket.Conn) {
	for {
		typ, data, err := host.Read(context.Background())
		if err != nil {
			break
		}
		switch typ {
		case websocket.MessageBinary:
			if len(data) < 4 {
				continue
			}
			id := binary.BigEndian.Uint32(data[:4])
			d.mu.Lock()
			device := d.devices[id]
			d.mu.Unlock()
			if device != nil {
				_ = device.Write(context.Background(), websocket.MessageBinary, data[4:])
			}
		case websocket.MessageText:
			var ctl struct {
				T  string `json:"t"`
				ID uint32 `json:"id"`
			}
			if json.Unmarshal(data, &ctl) == nil && ctl.T == "close" {
				d.mu.Lock()
				device := d.devices[ctl.ID]
				delete(d.devices, ctl.ID)
				d.mu.Unlock()
				if device != nil {
					_ = device.Close(websocket.StatusNormalClosure, "host closed stream")
				}
			}
		}
	}
	d.mu.Lock()
	if d.host == host {
		d.host = nil
		devices := d.devices
		d.devices = map[uint32]*websocket.Conn{}
		d.mu.Unlock()
		for _, device := range devices {
			_ = device.Close(websocket.StatusTryAgainLater, "host gone")
		}
		return
	}
	d.mu.Unlock()
}

func (d *fakeRelayDO) handleDevice(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("room") != d.room {
		http.Error(w, "unknown room", http.StatusForbidden)
		return
	}
	d.mu.Lock()
	hasHost := d.host != nil
	full := len(d.devices) >= 8
	d.mu.Unlock()
	if !hasHost || full {
		http.Error(w, "no host", http.StatusServiceUnavailable)
		return
	}
	device, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	// A device may send a full relayMaxBinaryMessage payload in one message.
	device.SetReadLimit(relayReadLimit)
	d.mu.Lock()
	host := d.host
	if host == nil || len(d.devices) >= 8 {
		d.mu.Unlock()
		_ = device.Close(websocket.StatusTryAgainLater, "no host")
		return
	}
	d.nextID++
	id := d.nextID
	d.devices[id] = device
	d.mu.Unlock()

	open, _ := json.Marshal(map[string]any{"t": "open", "id": id, "ip": "127.0.0.1"})
	if err := host.Write(context.Background(), websocket.MessageText, open); err != nil {
		return
	}
	d.opened <- id
	defer func() {
		d.mu.Lock()
		if d.devices[id] == device {
			delete(d.devices, id)
		}
		currentHost := d.host
		d.mu.Unlock()
		if currentHost != nil {
			closeFrame, _ := json.Marshal(map[string]any{"t": "close", "id": id, "code": 1006})
			_ = currentHost.Write(context.Background(), websocket.MessageText, closeFrame)
		}
	}()
	for {
		typ, data, err := device.Read(context.Background())
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		frame := make([]byte, 4+len(data))
		binary.BigEndian.PutUint32(frame[:4], id)
		copy(frame[4:], data)
		if err := host.Write(context.Background(), websocket.MessageBinary, frame); err != nil {
			return
		}
	}
}

// closeHost drops the current host socket, like a Worker eviction.
func (d *fakeRelayDO) closeHost() {
	d.mu.Lock()
	host := d.host
	d.mu.Unlock()
	if host != nil {
		_ = host.CloseNow()
	}
}

func (d *fakeRelayDO) waitHostConnects(t *testing.T, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		got := d.hostConnects
		d.mu.Unlock()
		if got >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("host connects = %d after %s, want at least %d", d.hostConnects, timeout, want)
}

// dialRelayDevice opens one device WebSocket, exactly as the Worker exposes it.
func dialRelayDevice(t *testing.T, srv *httptest.Server, room string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/device?room=" + room
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial device: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func relayTestConfig(srv *httptest.Server) RelayConfig {
	return RelayConfig{URL: srv.URL, Room: relayTestRoom, HostKey: relayTestHostKey}
}

// echoRelayServe echoes every byte chunk back, proving per-stream routing.
func echoRelayServe(stream streamConn, remoteAddr string, closeFn func()) {
	defer closeFn()
	buf := make([]byte, 4096)
	for {
		n, err := stream.Read(buf)
		if n > 0 {
			if _, writeErr := stream.Write(append([]byte("echo:"), buf[:n]...)); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func readDeviceMessage(t *testing.T, conn *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read device message: %v", err)
	}
	if typ != websocket.MessageBinary {
		t.Fatalf("device message type = %v, want binary", typ)
	}
	return data
}

func TestRelayForwardsTwoDevicesWithoutCrosstalk(t *testing.T) {
	do, srv := newFakeRelayDO(t)
	relay := NewRelay(relayTestConfig(srv), t.Logf)
	if err := relay.Start(echoRelayServe); err != nil {
		t.Fatalf("start relay: %v", err)
	}
	t.Cleanup(relay.Stop)
	do.waitHostConnects(t, 1, 5*time.Second)
	waitFor(t, 5*time.Second, relay.Connected)

	a := dialRelayDevice(t, srv, relayTestRoom)
	b := dialRelayDevice(t, srv, relayTestRoom)
	select {
	case <-do.opened:
	case <-time.After(5 * time.Second):
		t.Fatal("first device was not paired with the host")
	}
	select {
	case <-do.opened:
	case <-time.After(5 * time.Second):
		t.Fatal("second device was not paired with the host")
	}

	roundTrip := func(conn *websocket.Conn, text string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := conn.Write(ctx, websocket.MessageBinary, []byte(text))
		cancel()
		if err != nil {
			t.Fatalf("write %q: %v", text, err)
		}
		if got := string(readDeviceMessage(t, conn)); got != "echo:"+text {
			t.Fatalf("reply to %q = %q", text, got)
		}
	}
	roundTrip(a, "alpha-1")
	roundTrip(b, "beta-1")
	roundTrip(a, "alpha-2")
	roundTrip(b, "beta-2")
}

// floodRelayServe writes until its stream closes; the address names the
// behavior so one virtual stream can overflow without touching the other.
func floodRelayServe(stream streamConn, remoteAddr string, closeFn func()) {
	defer closeFn()
	if remoteAddr == "127.0.0.1" {
		return
	}
	for {
		if _, err := stream.Write(make([]byte, 1024)); err != nil {
			return
		}
	}
}

func TestRelaySendQueueOverflowClosesOnlyThatStream(t *testing.T) {
	relay := NewRelay(RelayConfig{URL: "https://relay.example", Room: relayTestRoom, HostKey: "k"}, nil)
	// Fill the shared outbound queue so each stream's pump blocks, which is
	// what a slow socket looks like from the virtual stream.
	for i := 0; i < cap(relay.out); i++ {
		relay.out <- relayOutgoing{}
	}
	flood := newRelayStream(relay, 1)
	calm := newRelayStream(relay, 2)
	t.Cleanup(func() {
		flood.closeLocal(false)
		calm.closeLocal(false)
	})

	var writeErr error
	for i := 0; i < relaySendQueueSize*2 && writeErr == nil; i++ {
		_, writeErr = flood.Write([]byte("x"))
	}
	if writeErr == nil {
		t.Fatalf("%d writes did not overflow the per-stream queue", relaySendQueueSize*2)
	}
	if _, err := flood.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("overflowed stream read error = %v, want EOF", err)
	}

	// The other stream is unaffected and still delivers received bytes.
	calm.deliver([]byte("ok"))
	buf := make([]byte, 2)
	if n, err := calm.Read(buf); err != nil || string(buf[:n]) != "ok" {
		t.Fatalf("calm stream read = %q, %v", buf[:n], err)
	}
}

func TestRelayScreenCastBackpressureKeepsStreamOpen(t *testing.T) {
	relay := NewRelay(RelayConfig{URL: "https://relay.example", Room: relayTestRoom, HostKey: "k"}, nil)
	// A stalled outbound socket leaves no room for screen frames.
	for i := 0; i < cap(relay.out); i++ {
		relay.out <- relayOutgoing{}
	}
	stream := newRelayStream(relay, 1)
	t.Cleanup(func() { stream.closeLocal(false) })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	written := make(chan error, 1)
	go func() { written <- stream.WriteScreenCastFrame(ctx, []byte("frame")) }()

	select {
	case err := <-written:
		t.Fatalf("screen frame returned while socket was stalled: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	// Backpressure must not close or reset the stream like the generic Write
	// overflow path does.
	stream.deliver([]byte("ok"))
	buf := make([]byte, 2)
	if n, err := stream.Read(buf); err != nil || string(buf[:n]) != "ok" {
		t.Fatalf("stream closed during screen backpressure: %q, %v", buf[:n], err)
	}
	// As soon as the socket drains, the frame is delivered.
	drained := make(chan relayOutgoing, relaySendQueueSize+8)
	stopDrain := make(chan struct{})
	go func() {
		for {
			select {
			case msg := <-relay.out:
				drained <- msg
			case <-stopDrain:
				return
			}
		}
	}()
	defer close(stopDrain)
	select {
	case err := <-written:
		if err != nil {
			t.Fatalf("screen frame after drain: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("screen frame stayed blocked after socket drained")
	}
	for {
		select {
		case got := <-drained:
			if len(got.data) == 0 { // sentinel filled into relay.out
				continue
			}
			if got.id != 1 || string(got.data) != "frame" {
				t.Fatalf("outgoing frame = id %d data %q", got.id, got.data)
			}
			return
		case <-time.After(time.Second):
			t.Fatal("screen frame was not queued for the relay socket")
		}
	}
}

func TestRelayReconnectsAfterHostDrop(t *testing.T) {
	do, srv := newFakeRelayDO(t)
	relay := NewRelay(relayTestConfig(srv), t.Logf)
	if err := relay.Start(echoRelayServe); err != nil {
		t.Fatalf("start relay: %v", err)
	}
	t.Cleanup(relay.Stop)
	do.waitHostConnects(t, 1, 5*time.Second)
	waitFor(t, 5*time.Second, relay.Connected)

	do.closeHost()
	waitFor(t, 10*time.Second, func() bool {
		do.mu.Lock()
		defer do.mu.Unlock()
		return do.hostConnects >= 2
	})
	waitFor(t, 5*time.Second, relay.Connected)

	relay.Stop()
	waitFor(t, 5*time.Second, func() bool { return !relay.Connected() })
}

func TestRelayStartRejectsBadConfig(t *testing.T) {
	serve := func(streamConn, string, func()) {}
	cases := map[string]RelayConfig{
		"no url":      {Room: relayTestRoom, HostKey: "k"},
		"bad scheme":  {URL: "ftp://relay.example", Room: relayTestRoom, HostKey: "k"},
		"no room":     {URL: "https://relay.example", HostKey: "k"},
		"short room":  {URL: "https://relay.example", Room: "abcd", HostKey: "k"},
		"no host key": {URL: "https://relay.example", Room: relayTestRoom},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			relay := NewRelay(cfg, nil)
			if err := relay.Start(serve); err == nil {
				relay.Stop()
				t.Fatalf("%s: Start accepted the config", name)
			}
		})
	}
}

func TestRelayRoomAndKeyNeverReachLogs(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	logf := func(format string, args ...any) {
		mu.Lock()
		lines = append(lines, strings.TrimSpace(strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " ")))
		mu.Unlock()
	}
	do, srv := newFakeRelayDO(t)
	relay := NewRelay(RelayConfig{
		URL: srv.URL, Room: relayTestRoom, HostKey: relayTestHostKey,
	}, logf)
	if err := relay.Start(echoRelayServe); err != nil {
		t.Fatalf("start relay: %v", err)
	}
	do.waitHostConnects(t, 1, 5*time.Second)
	relay.Stop()
	mu.Lock()
	defer mu.Unlock()
	for _, line := range lines {
		if strings.Contains(line, relayTestRoom) || strings.Contains(line, relayTestHostKey) {
			t.Fatalf("log line leaks a secret: %q", line)
		}
	}
}

// TestRelayTeardownRefusesLateStreams is the regression for the teardown
// ordering: handleOpen registers a pump, and the connection teardown's
// pumpWG.Wait must never race that Add. Teardown must always finish, and a
// stream control that arrives afterwards must not be served.
func TestRelayTeardownRefusesLateStreams(t *testing.T) {
	relay := NewRelay(RelayConfig{URL: "https://relay.example", Room: relayTestRoom, HostKey: "k"}, nil)
	served := make(chan uint32, 512)
	relay.mu.Lock()
	relay.accepting = true
	relay.serve = func(stream streamConn, remoteAddr string, closeFn func()) {
		served <- 1
	}
	relay.mu.Unlock()

	var opened sync.WaitGroup
	opened.Add(1)
	go func() {
		defer opened.Done()
		for i := uint32(0); i < 200; i++ {
			relay.handleOpen(i, "127.0.0.1")
		}
	}()

	done := make(chan struct{})
	go func() {
		relay.endConnection()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("teardown did not finish; a stream was registered after Wait began")
	}
	opened.Wait()

	// Streams opened before teardown were served on their own goroutines;
	// drain their signals so the late open below is the only possible new
	// one on the channel.
	for {
		select {
		case <-served:
			continue
		case <-time.After(100 * time.Millisecond):
		}
		break
	}

	relay.mu.Lock()
	streams := len(relay.streams)
	relay.mu.Unlock()
	if streams != 0 {
		t.Fatalf("streams after teardown = %d, want 0", streams)
	}

	// A control frame delivered after the connection ended is refused.
	relay.handleOpen(999, "127.0.0.1")
	select {
	case <-served:
		t.Fatal("a stream opened after teardown was served")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestRelayStreamBufferWakesReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var buffer streamBuffer
		readBoth := func(wake func(), want error) {
			t.Helper()
			results := make(chan error, 2)
			for range 2 {
				go func() {
					_, err := buffer.Read(make([]byte, 1))
					results <- err
				}()
			}
			synctest.Wait()
			wake()
			for range 2 {
				if err := <-results; err != want {
					t.Fatalf("Read returned %v, want %v", err, want)
				}
			}
		}
		readBoth(func() { buffer.SetReadDeadline(time.Now()) }, os.ErrDeadlineExceeded)
		buffer.SetReadDeadline(time.Time{})
		readBoth(func() { buffer.bufferIncoming([]byte("ab")) }, nil)
		readBoth(buffer.closeRead, io.EOF)
	})
}
