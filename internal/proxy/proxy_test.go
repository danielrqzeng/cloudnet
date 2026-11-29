package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func keyPEM(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

func certFor(t *testing.T, ca *pki.CA, id string) (certPEM, keyPEMBytes []byte) {
	t.Helper()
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

func startEcho(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

func startEndpointUDS(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ep.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				f, err := tunnel.ReadFrame(c)
				if err != nil {
					return
				}
				port, err := tunnel.ParsePort(f.Payload)
				if err != nil {
					return
				}
				backend, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
				if err != nil {
					return
				}
				defer backend.Close()
				bridge(c, backend)
			}()
		}
	}()
	return path
}

func waitFor(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestForwardOpenToPeer(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, err := tunnel.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p1Client, err := tunnel.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p2Server, err := tunnel.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p2Client, err := tunnel.ClientTLS(p2Cert, p2Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}

	backendPort := startEcho(t)
	epSock := startEndpointUDS(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p2 := New(Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0", EndpointSocket: epSock,
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = p2.Run(ctx) }()
	waitFor(t, "p2 listen", func() bool { return p2.Addr() != "" })

	p1 := New(Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", PeerAddr: p2.Addr(),
		IngressAddr: "127.0.0.1:0", EndpointSocket: epSock,
		ServerTLS: p1Server, ClientTLS: p1Client,
	})
	go func() { _ = p1.Run(ctx) }()
	waitFor(t, "p1 listen", func() bool { return p1.IngressAddr() != "" })
	waitFor(t, "p1 peer", func() bool { return p1.peerLink() != nil })

	conn, err := net.Dial("tcp", p1.IngressAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := tunnel.WriteFrame(conn, tunnel.Frame{
		Type: tunnel.TypeOpen, Session: 1, DstNode: 2,
		Payload: tunnel.PortPayload(backendPort),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}
