package remote

import (
	"crypto/tls"
	"fmt"
	"jijm/internal/model"
)

var GenerateCertificate = model.GenerateCertificate

var CertificateFingerprint = model.CertificateFingerprint

func NewTLSConfig(certPEM, keyPEM []byte) (*tls.Config, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("remote: load certificate: %w", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		MaxVersion:   tls.VersionTLS13,
	}, nil
}
