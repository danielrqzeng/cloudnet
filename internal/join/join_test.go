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
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, tokens, []string{"127.0.0.1:2379"})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	token, err := tokens.Issue("node-a", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	err = Run(context.Background(), Config{
		MgrURL:   ts.URL,
		Token:    token,
		NodeID:   "node-a",
		Index:    1,
		Inner:    model.Inner{Scheme: "quic", ExternalAddr: "127.0.0.1:4433"},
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
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, tokens, nil)
	ts := httptest.NewTLSServer(srv.Handler())
	defer ts.Close()

	token, err := tokens.Issue("node-tls", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	err = Run(context.Background(), Config{
		MgrURL: ts.URL, Token: token, NodeID: "node-tls", Index: 2,
		StateDir: dir, HTTPClient: ts.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node.pem")); err != nil {
		t.Fatal(err)
	}
}

type fakeProvisioner struct{}

func (fakeProvisioner) ProvisionNode(context.Context, string, uint32) (string, string, error) {
	return "node-a", "secret", nil
}

func TestJoinWritesEtcdCreds(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	tokens := pki.NewTokenStore([]byte("test-secret"))
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, tokens, []string{"127.0.0.1:2379"})
	srv.SetNodeProvisioner(fakeProvisioner{})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	token, err := tokens.Issue("node-a", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := Run(context.Background(), Config{
		MgrURL: ts.URL, Token: token, NodeID: "node-a", Index: 1, StateDir: dir,
	}); err != nil {
		t.Fatal(err)
	}
	user, err := os.ReadFile(filepath.Join(dir, "etcd-user"))
	if err != nil {
		t.Fatal(err)
	}
	if string(user) != "node-a" {
		t.Fatalf("user %q", user)
	}
}
