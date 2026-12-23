package renew

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/mgr"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

func TestOnceRenews(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, pki.NewTokenStore([]byte("s")))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	key, csr, err := pki.NewCSR("node-a")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.Issue(csr, "node-a", 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: keyDER,
	})

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "node.pem"), certPEM, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "node-key.pem"), keyPEM, 0o600)

	renewed, err := Once(context.Background(), Config{
		MgrURL:      ts.URL,
		StateDir:    dir,
		RenewBefore: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if renewed {
		t.Fatal("renewed too early")
	}

	renewed, err = Once(context.Background(), Config{
		MgrURL:   ts.URL,
		StateDir: dir,
		Force:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !renewed {
		t.Fatal("expected renewal")
	}
	newPEM, _ := os.ReadFile(filepath.Join(dir, "node.pem"))
	block, _ := pem.Decode(newPEM)
	newCert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	oldBlock, _ := pem.Decode(certPEM)
	oldCert, _ := x509.ParseCertificate(oldBlock.Bytes)
	if newCert.SerialNumber.Cmp(oldCert.SerialNumber) == 0 {
		t.Fatal("serial did not change")
	}
	if _, err := newCert.Verify(x509.VerifyOptions{
		Roots:     ca.CertPool(),
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		t.Fatal(err)
	}
}
