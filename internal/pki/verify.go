package pki

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"strings"
)

// ParseCertificate parses a PEM certificate.
func ParseCertificate(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, fmt.Errorf("invalid certificate PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

// NodeIDFromCert extracts spiffe://cloudnet/node/<id>.
func NodeIDFromCert(cert *x509.Certificate) (string, error) {
	for _, u := range cert.URIs {
		const prefix = "spiffe://cloudnet/node/"
		if strings.HasPrefix(u.String(), prefix) {
			return strings.TrimPrefix(u.String(), prefix), nil
		}
	}
	return "", fmt.Errorf("certificate has no cloudnet node URI")
}

// Sign signs data with ECDSA.
func Sign(key *ecdsa.PrivateKey, data []byte) ([]byte, error) {
	sum := sha256.Sum256(data)
	return ecdsa.SignASN1(rand.Reader, key, sum[:])
}

// Verify checks an ECDSA signature.
func Verify(pub *ecdsa.PublicKey, data, sig []byte) bool {
	sum := sha256.Sum256(data)
	return ecdsa.VerifyASN1(pub, sum[:], sig)
}
