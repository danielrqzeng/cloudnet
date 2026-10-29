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

func TestCRLSetHotSwap(t *testing.T) {
	ca, err := NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id string) *x509.Certificate {
		_, csr, _ := NewCSR(id)
		pemBytes, _ := ca.Issue(csr, id, time.Hour)
		block, _ := pem.Decode(pemBytes)
		cert, _ := x509.ParseCertificate(block.Bytes)
		return cert
	}
	a, b := mk("a"), mk("b")
	set := NewCRLSet()
	crlA, _ := ca.CRL([]string{a.SerialNumber.Text(16)}, time.Hour)
	if err := set.Update(crlA); err != nil {
		t.Fatal(err)
	}
	verify := set.Verifier()
	if err := verify([][]byte{a.Raw}, nil); err == nil {
		t.Fatal("a should be revoked")
	}
	if err := verify([][]byte{b.Raw}, nil); err != nil {
		t.Fatalf("b should be valid: %v", err)
	}
	crlB, _ := ca.CRL([]string{b.SerialNumber.Text(16)}, time.Hour)
	if err := set.Update(crlB); err != nil {
		t.Fatal(err)
	}
	if err := verify([][]byte{b.Raw}, nil); err == nil {
		t.Fatal("b should now be revoked")
	}
}
