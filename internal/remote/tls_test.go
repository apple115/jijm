package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestTLSGenerateCertificate(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("certificate is not PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		t.Fatalf("public key = %T, want ECDSA P-256", cert.PublicKey)
	}
	if !cert.NotAfter.After(time.Now().Add(365 * 24 * time.Hour)) {
		t.Fatalf("certificate expires too soon: %v", cert.NotAfter)
	}
	if keyPEM == nil {
		t.Fatal("missing private key PEM")
	}
	if _, err := NewTLSConfig(certPEM, keyPEM); err != nil {
		t.Fatalf("NewTLSConfig: %v", err)
	}
	if _, err := NewTLSConfig([]byte("nope"), keyPEM); err == nil {
		t.Fatal("NewTLSConfig accepted a bad certificate")
	}
}

func TestTLSCertificateFingerprint(t *testing.T) {
	certPEM, _, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	first, err := CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	second, err := CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("fingerprint changed: %q vs %q", first, second)
	}
	sum, err := hex.DecodeString(first)
	if err != nil || len(sum) != sha256.Size {
		t.Fatalf("fingerprint %q is not a sha-256 hex digest: %v", first, err)
	}
	otherPEM, _, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	other, err := CertificateFingerprint(otherPEM)
	if err != nil {
		t.Fatal(err)
	}
	if other == first {
		t.Fatal("two certificates share a fingerprint")
	}
}

func TestTLSNegotiatesTLS13(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	serverConfig, err := NewTLSConfig(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig.NextProtos = []string{ALPN}
	listener, err := quic.ListenAddr("127.0.0.1:0", serverConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept(context.Background())
		if err != nil {
			return
		}
		stream, err := conn.AcceptStream(context.Background())
		if err == nil {
			stream.Close()
		}
		conn.CloseWithError(0, "")
	}()
	clientConfig := pinningTLSConfig(t, certPEM)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, listener.Addr().String(), clientConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseWithError(0, "")
	state := conn.ConnectionState()
	if state.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("negotiated TLS version %x, want TLS 1.3", state.TLS.Version)
	}
	if state.TLS.NegotiatedProtocol != ALPN {
		t.Fatalf("negotiated ALPN %q, want %q", state.TLS.NegotiatedProtocol, ALPN)
	}
}

// pinningTLSConfig trusts exactly the given certificate, as the phone does.
func pinningTLSConfig(t *testing.T, certPEM []byte) *tls.Config {
	t.Helper()
	want, err := CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{ALPN},
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			sum := sha256.Sum256(rawCerts[0])
			if hex.EncodeToString(sum[:]) != want {
				return fmt.Errorf("remote: certificate fingerprint mismatch")
			}
			return nil
		},
	}
}
