package pki

import (
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"
)

func TestCRLRevocation(t *testing.T) {
	ca, err := NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	_, csr, err := NewCSR("node-a")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.Issue(csr, "node-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	serial := leaf.SerialNumber.Text(16)

	crlPEM, err := ca.CRL([]string{serial}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	list, err := ParseCRL(crlPEM)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.RevokedCertificateEntries) != 1 {
		t.Fatalf("entries %d", len(list.RevokedCertificateEntries))
	}

	verify, err := CRLVerifier(crlPEM)
	if err != nil {
		t.Fatal(err)
	}
	if err := verify([][]byte{leaf.Raw}, nil); err == nil {
		t.Fatal("revoked certificate was accepted")
	}

	_, csr2, _ := NewCSR("node-b")
	cert2PEM, _ := ca.Issue(csr2, "node-b", time.Hour)
	block2, _ := pem.Decode(cert2PEM)
	other, _ := x509.ParseCertificate(block2.Bytes)
	if err := verify([][]byte{other.Raw}, nil); err != nil {
		t.Fatalf("valid certificate rejected: %v", err)
	}
}
