package tsnetbridge

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

type closeTrackingPacketConn struct {
	net.PacketConn
	closed atomic.Bool
}

func (c *closeTrackingPacketConn) Close() error {
	c.closed.Store(true)
	return c.PacketConn.Close()
}

func testCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "jijm spike"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	sum := sha256.Sum256(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(sum[:])
}

func startQUICEcho(t *testing.T, cert tls.Certificate) *quic.Listener {
	t.Helper()
	ln, err := quic.ListenAddr("127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"jijm/1"},
		MinVersion:   tls.VersionTLS13,
	}, &quic.Config{})
	if err != nil {
		t.Fatalf("listen quic: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept(context.Background())
			if err != nil {
				return
			}
			go func(conn *quic.Conn) {
				defer conn.CloseWithError(0, "")
				stream, err := conn.AcceptStream(context.Background())
				if err != nil {
					return
				}
				defer stream.Close()
				_, _ = io.Copy(stream, stream)
			}(conn)
		}
	}()
	return ln
}

func dialPacketConn(t *testing.T, addr net.Addr) *ConnectedPacketConn {
	t.Helper()
	udpAddr, ok := addr.(*net.UDPAddr)
	if !ok {
		t.Fatalf("server address is %T, want *net.UDPAddr", addr)
	}
	conn, err := net.DialUDP("udp", nil, udpAddr)
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return NewConnectedPacketConn(conn)
}

func TestDialQUICEchoesOverPinnedQUIC(t *testing.T) {
	cert, fingerprint := testCertificate(t)
	ln := startQUICEcho(t, cert)
	pc := dialPacketConn(t, ln.Addr())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := DialQUIC(ctx, pc, ln.Addr(), fingerprint, "jijm/1")
	if err != nil {
		t.Fatalf("DialQUIC: %v", err)
	}
	defer stream.Close()

	if _, err := stream.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := stream.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := string(buf); got != "hello" {
		t.Fatalf("echo = %q, want %q", got, "hello")
	}
}

func TestStreamCloseClosesPacketConn(t *testing.T) {
	cert, fingerprint := testCertificate(t)
	ln := startQUICEcho(t, cert)
	pc := &closeTrackingPacketConn{PacketConn: dialPacketConn(t, ln.Addr())}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := DialQUIC(ctx, pc, ln.Addr(), fingerprint, "jijm/1")
	if err != nil {
		t.Fatalf("DialQUIC: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !pc.closed.Load() {
		t.Fatal("Stream.Close did not close the PacketConn")
	}
}

func TestDialQUICRejectsWrongFingerprint(t *testing.T) {
	cert, _ := testCertificate(t)
	ln := startQUICEcho(t, cert)
	pc := dialPacketConn(t, ln.Addr())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := DialQUIC(ctx, pc, ln.Addr(), strings.Repeat("0", 64), "jijm/1")
	if !errors.Is(err, ErrCertificatePin) {
		t.Fatalf("err = %v, want ErrCertificatePin", err)
	}
}
