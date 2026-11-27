package tsnetbridge

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

var ErrCertificatePin = errors.New("tailnet bridge: certificate fingerprint mismatch")

type Stream struct {
	conn   *quic.Conn
	stream *quic.Stream
	pc     net.PacketConn
}

func (s *Stream) Read(p []byte) (int, error) {
	return s.stream.Read(p)
}

func (s *Stream) Write(p []byte) (int, error) {
	return s.stream.Write(p)
}

func (s *Stream) Close() error {
	err := s.stream.Close()
	_ = s.conn.CloseWithError(0, "")
	if s.pc != nil {
		if closeErr := s.pc.Close(); err == nil {
			err = closeErr
		}
	}
	return err
}

func (s *Stream) SetDeadline(t time.Time) error {
	return s.stream.SetDeadline(t)
}

func (s *Stream) SetReadDeadline(t time.Time) error {
	return s.stream.SetReadDeadline(t)
}

func (s *Stream) SetWriteDeadline(t time.Time) error {
	return s.stream.SetWriteDeadline(t)
}

func DialQUIC(ctx context.Context, pc net.PacketConn, addr net.Addr, fingerprint, alpn string) (*Stream, error) {
	want := strings.ToLower(strings.TrimSpace(fingerprint))
	tlsConfig := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{alpn},
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("tailnet bridge: peer presented no certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			got := hex.EncodeToString(sum[:])
			if got != want {
				return fmt.Errorf("%w: got %s want %s", ErrCertificatePin, got, want)
			}
			return nil
		},
	}
	conn, err := quic.Dial(ctx, pc, addr, tlsConfig, &quic.Config{MaxIdleTimeout: 120 * time.Second, KeepAlivePeriod: 10 * time.Second})
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		_ = conn.CloseWithError(0, "")
		_ = pc.Close()
		return nil, err
	}
	return &Stream{conn: conn, stream: stream, pc: pc}, nil
}
