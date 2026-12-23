package transport

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func TestWebSocketLink(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-ws")
	if err != nil {
		t.Fatal(err)
	}
	key, csr, err := pki.NewCSR("node-ws")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.Issue(csr, "node-ws", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509Marshal(key)
	serverTLS, err := ServerTLS(certPEM, keyDER, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS, err := ClientTLS(certPEM, keyDER, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}

	ln, err := ListenWS("127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		session, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		defer session.Close()
		s, err := session.AcceptStream(ctx)
		if err != nil {
			return
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(s, buf); err == nil {
			_, _ = s.Write([]byte("pong"))
		}
	}()

	link := DialWS(ln.Addr().String(), clientTLS)
	s, err := link.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(s, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "pong" {
		t.Fatalf("got %q", buf)
	}
}
