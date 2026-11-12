package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"jijm/internal/remote"
)

// fixtureRelay is the fixture's local Worker + Durable Object stand-in. It
// speaks the same host/device protocol as relay/src/index.js: one host, up to
// eight devices, binary messages wrapped with a big-endian conn id, and JSON
// open/close controls.
type fixtureRelay struct {
	room    string
	hostKey string

	mu      sync.Mutex
	host    *websocket.Conn
	devices map[uint32]*websocket.Conn
	nextID  uint32
}

// fixtureRelayServer owns the loopback WS listener and the real relay client
// that registers as its host.
type fixtureRelayServer struct {
	relay   *remote.Relay
	httpSrv *http.Server
	// Base is the pairing link's relay value, a ws:// loopback URL.
	Base    string
	Room    string
	HostKey string

	addr string
}

// Addr is the listener address, reused by the next run.
func (f *fixtureRelayServer) Addr() string { return f.addr }

// fixtureRelayIdentity is what a restarted fixture must keep: the phone's
// pairing link pins the relay address and room, so a new port, room or host
// key would strand a phone that is already paired.
type fixtureRelayIdentity struct {
	Addr    string `json:"addr"`
	Room    string `json:"room"`
	HostKey string `json:"host_key"`
}

// startFixtureRelay binds a loopback TCP listener, serves /v1/host and
// /v1/device, and connects the real remote.Relay to it so devices pair with
// the same server the QUIC path serves. The returned Base is what the pairing
// link carries as relay. saved reuses a previous run's listener address, room
// and host key.
func startFixtureRelay(server *remote.Server, saved fixtureRelayIdentity) (*fixtureRelayServer, error) {
	room, hostKey := saved.Room, saved.HostKey
	if !remote.ValidRelayRoom(room) || strings.TrimSpace(hostKey) == "" {
		var err error
		room, err = remote.GenerateRelayRoom()
		if err != nil {
			return nil, err
		}
		hostKey, err = remote.GenerateRelayHostKey()
		if err != nil {
			return nil, err
		}
	}
	addr := strings.TrimSpace(saved.Addr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil && addr != "127.0.0.1:0" {
		// The pinned port is taken. A different port means an already-paired
		// phone cannot reconnect, so say why rather than failing silently.
		log.Printf("fixture relay: cannot reuse %s: %v; using a new port", addr, err)
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return nil, err
	}
	do := &fixtureRelay{room: room, hostKey: hostKey, devices: map[uint32]*websocket.Conn{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/host", do.handleHost)
	mux.HandleFunc("/v1/device", do.handleDevice)
	httpSrv := &http.Server{Handler: mux}
	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("fixture relay: serve: %v", err)
		}
	}()
	base := "http://" + ln.Addr().String()
	relay := remote.NewRelay(remote.RelayConfig{URL: base, Room: room, HostKey: hostKey}, log.Printf)
	if err := relay.Start(server.ServeStream); err != nil {
		_ = httpSrv.Close()
		return nil, err
	}
	relayBase := "ws://" + ln.Addr().String()
	log.Printf("fixture relay: %s room=%s…", relayBase, room[:8])
	return &fixtureRelayServer{
		relay:   relay,
		httpSrv: httpSrv,
		Base:    relayBase,
		Room:    room,
		HostKey: hostKey,
		addr:    ln.Addr().String(),
	}, nil
}

// startRemoteRelay connects the real host client to a deployed Worker (or
// any compatible relay base) instead of the loopback stand-in.
func startRemoteRelay(server *remote.Server, base string, saved fixtureRelayIdentity) (*fixtureRelayServer, error) {
	room, hostKey := saved.Room, saved.HostKey
	if !remote.ValidRelayRoom(room) || strings.TrimSpace(hostKey) == "" {
		var err error
		room, err = remote.GenerateRelayRoom()
		if err != nil {
			return nil, err
		}
		hostKey, err = remote.GenerateRelayHostKey()
		if err != nil {
			return nil, err
		}
	}
	base = strings.TrimSpace(base)
	relay := remote.NewRelay(remote.RelayConfig{URL: base, Room: room, HostKey: hostKey}, log.Printf)
	if err := relay.Start(server.ServeStream); err != nil {
		return nil, err
	}
	log.Printf("fixture relay: remote %s room=%s…", base, room[:8])
	return &fixtureRelayServer{relay: relay, Base: base, Room: room, HostKey: hostKey}, nil
}

func (f *fixtureRelayServer) close() {
	if f == nil {
		return
	}
	f.relay.Stop()
	if f.httpSrv != nil {
		_ = f.httpSrv.Close()
	}
}

func (d *fixtureRelay) handleHost(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("room") != d.room {
		http.Error(w, "unknown room", http.StatusForbidden)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+d.hostKey {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	host, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	d.mu.Lock()
	old, oldDevices := d.host, d.devices
	d.host = host
	d.devices = map[uint32]*websocket.Conn{}
	d.mu.Unlock()
	if old != nil {
		_ = old.Close(websocket.StatusTryAgainLater, "host replaced")
	}
	for _, device := range oldDevices {
		_ = device.Close(websocket.StatusTryAgainLater, "host replaced")
	}
	// Host messages are [u32 BE conn_id][payload] toward devices, and close
	// controls. The fixture logs nothing per message: payloads stay private.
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
				if err := device.Write(context.Background(), websocket.MessageBinary, data[4:]); err != nil {
					continue
				}
			}
		case websocket.MessageText:
			var ctl struct {
				T  string `json:"t"`
				ID uint32 `json:"id"`
			}
			if json.Unmarshal(data, &ctl) == nil && ctl.T == "close" {
				d.removeDevice(ctl.ID, websocket.StatusNormalClosure, "host closed stream")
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

func (d *fixtureRelay) handleDevice(w http.ResponseWriter, r *http.Request) {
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
		d.removeDevice(id, websocket.StatusTryAgainLater, "host unavailable")
		return
	}
	defer d.notifyHostClose(id)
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

func (d *fixtureRelay) removeDevice(id uint32, code websocket.StatusCode, reason string) {
	d.mu.Lock()
	device := d.devices[id]
	delete(d.devices, id)
	d.mu.Unlock()
	if device != nil {
		_ = device.Close(code, reason)
	}
}

// notifyHostClose tells the host a device stream ended, mirroring webSocketClose.
func (d *fixtureRelay) notifyHostClose(id uint32) {
	d.mu.Lock()
	delete(d.devices, id)
	host := d.host
	d.mu.Unlock()
	if host == nil {
		return
	}
	closeFrame, _ := json.Marshal(map[string]any{"t": "close", "id": id, "code": 1006})
	_ = host.Write(context.Background(), websocket.MessageText, closeFrame)
}
