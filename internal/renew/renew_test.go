package renew

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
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
	handler := srv.Handler()
	var gotPath string
	var gotReq request
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read renew request: %v", err)
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var decoded request
		if _, err := api.DecodeRequest(raw, &decoded); err != nil {
			t.Errorf("renew request is not a valid envelope: %v", err)
		}
		gotReq = decoded
		handler.ServeHTTP(w, r)
	}))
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
	if gotPath != "/cloudnet/node/api/v1/renew" {
		t.Fatalf("renew path = %q", gotPath)
	}
	if len(gotReq.Cert) == 0 || len(gotReq.CSR) == 0 || len(gotReq.Nonce) == 0 || len(gotReq.Signature) == 0 {
		t.Fatalf("renew envelope request = %+v", gotReq)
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
