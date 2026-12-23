package join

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
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

func TestJoinWritesCertificates(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	tokens := pki.NewTokenStore([]byte("test-secret"))
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, tokens)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	token, err := tokens.Issue("node-a", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	err = Run(context.Background(), Config{
		MgrURL: ts.URL,
		Token:  token,
		NodeID: "node-a",
		Index:  1,
		Type:   "proxy",
		Inner: model.Inner{
			Scheme:       "quic",
			ExternalAddr: "127.0.0.1:4433",
		},
		StateDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}

	certPEM, err := os.ReadFile(filepath.Join(dir, "node.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:     ca.CertPool(),
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node-key.pem")); err != nil {
		t.Fatal(err)
	}
}

func TestJoinTLS(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	tokens := pki.NewTokenStore([]byte("test-secret"))
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, tokens)
	ts := httptest.NewTLSServer(srv.Handler())
	defer ts.Close()

	token, err := tokens.Issue("node-tls", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	err = Run(context.Background(), Config{
		MgrURL:     ts.URL,
		Token:      token,
		NodeID:     "node-tls",
		Index:      2,
		Type:       "proxy",
		StateDir:   dir,
		HTTPClient: ts.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node.pem")); err != nil {
		t.Fatal(err)
	}
}
