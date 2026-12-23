package transport

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func keyPEM(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: der,
	})
}

func certs(t *testing.T) (caPEM, serverCert, serverKey, clientCert, clientKey []byte) {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id string) ([]byte, []byte) {
		key, csr, err := pki.NewCSR(id)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := ca.Issue(csr, id, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return cert, keyPEM(t, key)
	}
	serverCert, serverKey = mk("server")
	clientCert, clientKey = mk("client")
	return ca.CertPEM, serverCert, serverKey, clientCert, clientKey
}

func TestLinkEcho(t *testing.T) {
	caPEM, serverCert, serverKey, clientCert, clientKey := certs(t)

	serverTLS, err := ServerTLS(serverCert, serverKey, caPEM)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS, err := ClientTLS(clientCert, clientKey, caPEM)
	if err != nil {
		t.Fatal(err)
	}

	ln, err := Listen("127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() {
		link, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		stream, err := link.AcceptStream(ctx)
		if err != nil {
			return
		}
		_, _ = io.Copy(stream, stream)
		_ = stream.Close()
	}()

	link, err := Dial(ctx, ln.Addr().String(), clientTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()

	stream, err := link.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}
