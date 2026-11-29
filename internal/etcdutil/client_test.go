package etcdutil

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func TestTLSConfig(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	key, csr, err := pki.NewCSR("etcd-client")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.Issue(csr, "etcd-client", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	certFile := filepath.Join(dir, "client.pem")
	keyFile := filepath.Join(dir, "client-key.pem")
	_ = os.WriteFile(caFile, ca.CertPEM, 0o600)
	_ = os.WriteFile(certFile, certPEM, 0o600)
	_ = os.WriteFile(keyFile, keyPEM, 0o600)

	cfg, err := TLSConfig(caFile, certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Certificates) != 1 {
		t.Fatal("missing client certificate")
	}
	if cfg.RootCAs == nil {
		t.Fatal("missing root CA")
	}
	if _, err := TLSConfig("", certFile, keyFile); err != nil {
		t.Fatalf("mTLS without CA should still load: %v", err)
	}
	if _, err := TLSConfig(caFile, certFile, ""); err == nil {
		t.Fatal("expected error for missing key")
	}
}
