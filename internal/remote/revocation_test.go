package remote

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

// TestHandshakeDeviceRevokedBeforeAuthClosesConnection pins the interleaving
// the sweep must handle: the device resolved, then SetDevices removed it, then
// the handshake tried to finish. The connection must close unauthenticated
// instead of joining the live set.
func TestHandshakeDeviceRevokedBeforeAuthClosesConnection(t *testing.T) {
	srv, _, device, _ := newTestServer(t)

	c := srv.newConn(nil, "test", nil, false)
	if !srv.registerConn(c) {
		t.Fatal("registerConn refused a live server")
	}
	t.Cleanup(func() { srv.finishConn(c) })

	// The handshake resolves the device, then the sweep revokes it.
	resolved, ok, reason := srv.device(device.ID)
	if !ok {
		t.Fatalf("device did not resolve: %s", reason)
	}
	srv.SetDevices(nil)

	if srv.authenticateConn(c, resolved, device.Name) {
		t.Fatal("authenticated a device that was revoked before assignment")
	}
	if got := c.authenticatedDeviceID(); got != "" {
		t.Fatalf("connection device id = %q, want empty", got)
	}
	select {
	case <-c.done:
	default:
		t.Fatal("revoked handshake left the connection open")
	}
}

// clientConfigForTest builds the dial config a test client uses for a
// loopback listener.
func clientConfigForTest(t *testing.T, srv *Server, certPEM []byte, device Device) ClientConfig {
	t.Helper()
	addr, ok := srv.Addr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("server address %T is not UDP", srv.Addr())
	}
	fingerprint, err := CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	return ClientConfig{
		Addrs:            []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(addr.Port))},
		CertFingerprint:  fingerprint,
		DeviceID:         device.ID,
		DeviceName:       device.Name,
		PSK:              device.PSK,
		ConnectTimeout:   time.Second,
		HandshakeTimeout: time.Second,
	}
}

// TestRevocationRacesHandshake runs real handshakes while SetDevices removes
// the device. Whatever interleaving wins, no connection may stay
// authenticated once the device is gone. Run under -race, it also proves
// every conn.deviceID access is synchronized.
func TestRevocationRacesHandshake(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	for round := 0; round < 8; round++ {
		srv.SetDevices([]Device{device})
		// This test dials far more often than the per-IP handshake budget
		// allows a person to; reset it so every round reaches the handshake.
		srv.mu.Lock()
		srv.handshakeTimes = map[string][]time.Time{}
		srv.mu.Unlock()

		var wg sync.WaitGroup
		clients := make(chan *Client, 4)
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				client, err := Dial(context.Background(), cfg)
				if err == nil {
					clients <- client
				}
			}()
		}

		// Wait until at least one connection is registered, then revoke the
		// device while the handshakes are in flight.
		waitFor(t, 2*time.Second, func() bool { return srv.Connected() > 0 })
		srv.SetDevices(nil)
		wg.Wait()
		close(clients)

		for client := range clients {
			select {
			case <-client.Done():
			case <-time.After(2 * time.Second):
				_ = client.Close()
				t.Fatal("a connection authenticated after its device was revoked stayed open")
			}
			_ = client.Close()
		}
		waitFor(t, 2*time.Second, func() bool { return srv.Connected() == 0 })
	}
}
