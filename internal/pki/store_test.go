package pki

import (
	"crypto/x509"
	"encoding/pem"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadOrCreateCAReusesKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mgr")
	ca1, err := LoadOrCreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	ca2, err := LoadOrCreateCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ca1.Cert.SerialNumber.Cmp(ca2.Cert.SerialNumber) != 0 {
		t.Fatal("CA was regenerated")
	}

	_, csr, err := NewCSR("node-a")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca2.Issue(csr, "node-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:     ca1.CertPool(),
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		t.Fatalf("certificate not signed by persisted CA: %v", err)
	}
}

func TestLoadOrCreateCAConcurrent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mgr")
	const n = 8
	results := make(chan string, n)
	for i := 0; i < n; i++ {
		go func() {
			ca, err := LoadOrCreateCA(dir)
			if err != nil {
				results <- "err:" + err.Error()
				return
			}
			results <- ca.Cert.SerialNumber.Text(16)
		}()
	}
	first := ""
	for i := 0; i < n; i++ {
		got := <-results
		if first == "" {
			first = got
		}
		if got != first {
			t.Fatalf("different CA: %s vs %s", got, first)
		}
	}
}
