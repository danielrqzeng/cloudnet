package pki

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// LoadOrCreateCA loads ca.pem/ca-key.pem from dir, creating them on first
// start. Reusing the CA across mgr restarts keeps existing node certs valid.
func LoadOrCreateCA(dir string) (*CA, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	certPath := filepath.Join(dir, "ca.pem")
	keyPath := filepath.Join(dir, "ca-key.pem")

	if ca, err := loadCAFiles(certPath, keyPath); err == nil {
		return ca, nil
	}

	lockPath := filepath.Join(dir, ".ca.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if !os.IsExist(err) {
			return nil, err
		}
		// Another mgr is creating the CA; wait for it.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if ca, err := loadCAFiles(certPath, keyPath); err == nil {
				return ca, nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return nil, fmt.Errorf("timed out waiting for CA creation")
	}
	_ = lock.Close()
	defer os.Remove(lockPath)

	ca, err := NewCA("cloudnet-mgr")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(certPath, ca.CertPEM, 0o644); err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(ca.Key)
	if err != nil {
		return nil, err
	}
	keyBlock := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyBlock, 0o600); err != nil {
		return nil, err
	}
	return ca, nil
}

func loadCAFiles(certPath, keyPath string) (*CA, error) {
	certPEM, certErr := os.ReadFile(certPath)
	keyPEM, keyErr := os.ReadFile(keyPath)
	if certErr != nil || keyErr != nil {
		return nil, os.ErrNotExist
	}
	return parseCA(certPEM, keyPEM)
}

func parseCA(certPEM, keyPEM []byte) (*CA, error) {
	cb, _ := pem.Decode(certPEM)
	if cb == nil {
		return nil, fmt.Errorf("invalid ca certificate")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, err
	}
	kb, _ := pem.Decode(keyPEM)
	if kb == nil {
		return nil, fmt.Errorf("invalid ca key")
	}
	key, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		return nil, err
	}
	if !cert.IsCA {
		return nil, fmt.Errorf("certificate is not a CA")
	}
	return &CA{Cert: cert, Key: key, CertPEM: certPEM}, nil
}
