package pki

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
	"time"
)

func TestIssueAndVerifyCert(t *testing.T) {
	ca, err := NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	key, csr, err := NewCSR("node-a")
	if err != nil {
		t.Fatal(err)
	}
	_ = key

	certPEM, err := ca.Issue(csr, "node-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("no cert PEM")
	}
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
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "spiffe://cloudnet/node/node-a" {
		t.Fatalf("unexpected URI SAN: %v", leaf.URIs)
	}
}

func TestTokenSingleUse(t *testing.T) {
	s := NewTokenStore([]byte("test-secret"))
	raw, err := s.Issue("node-a", map[string]string{"region": "hk"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Consume(raw, "node-a"); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if err := s.Consume(raw, "node-a"); !errors.Is(err, ErrTokenUsed) {
		t.Fatalf("second consume: got %v, want ErrTokenUsed", err)
	}
}

func TestTokenWrongNode(t *testing.T) {
	s := NewTokenStore([]byte("test-secret"))
	raw, err := s.Issue("node-a", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Consume(raw, "node-b"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("got %v, want ErrTokenInvalid", err)
	}
}
