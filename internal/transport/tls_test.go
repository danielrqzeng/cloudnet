package transport

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func TestServerTLSFromFilesReloads(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile := filepath.Join(dir, "node.pem")
	keyFile := filepath.Join(dir, "node-key.pem")
	caFile := filepath.Join(dir, "ca.pem")
	_ = os.WriteFile(caFile, ca.CertPEM, 0o600)

	writePair := func() *x509.Certificate {
		key, csr, err := pki.NewCSR("node-a")
		if err != nil {
			t.Fatal(err)
		}
		certPEM, err := ca.Issue(csr, "node-a", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, _ := x509.MarshalECPrivateKey(key)
		keyPEM := pem.EncodeToMemory(&pem.Block{
			Type:  "EC PRIVATE KEY",
			Bytes: keyDER,
		})
		_ = os.WriteFile(certFile, certPEM, 0o600)
		_ = os.WriteFile(keyFile, keyPEM, 0o600)
		block, _ := pem.Decode(certPEM)
		leaf, _ := x509.ParseCertificate(block.Bytes)
		return leaf
	}

	first := writePair()
	cfg, err := ServerTLSFromFiles(certFile, keyFile, caFile)
	if err != nil {
		t.Fatal(err)
	}
	got, err := cfg.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Leaf != nil && got.Leaf.SerialNumber.Cmp(first.SerialNumber) != 0 {
		t.Fatal("unexpected initial certificate")
	}

	second := writePair()
	got, err = cfg.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(got.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.SerialNumber.Cmp(second.SerialNumber) != 0 {
		t.Fatal("certificate was not reloaded")
	}
}
