package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/gateway"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/traffic"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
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

func certFor(t *testing.T, ca *pki.CA, id string) ([]byte, []byte) {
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

func proxyListeners(protocols ...string) []traffic.Listener {
	out := make([]traffic.Listener, 0, len(protocols))
	for _, protocol := range protocols {
		out = append(out, traffic.Listener{
			Protocol: protocol,
			Addr:     "127.0.0.1:0",
		})
	}
	return out
}

func startEndpointLeaf(t *testing.T, ctx context.Context, p *proxy.Proxy, proxyID, leafID uint32, tlsClient *tls.Config) {
	t.Helper()
	e := gateway.New(gateway.Config{
		NodeID:    leafID,
		TLSClient: tlsClient,
	})
	e.AddProxyTarget(p.Addr(), proxyID)
	go func() { _ = e.Run(ctx) }()
	waitFor(t, "endpoint leaf link", func() bool { return p.PeerReadyFor(leafID) })
}

func waitFor(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestTCPThroughOverlay(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-e2e")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, _ := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	backendPort := startEcho(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pB := proxy.New(proxy.Config{
		NodeID:           2,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		ServerTLS:        p2Server,
		ClientTLS:        p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B listen", func() bool { return pB.Addr() != "" })
	startEndpointLeaf(t, ctx, pB, 2, 100, p2Client)

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A ingress", func() bool { return pA.TCPAddr() != "" })
	waitFor(t, "proxy A peer", pA.PeerReady)

	conn := openOverlay(t, pA.TCPAddr(), 100, backendPort, tunnel.FlagHopByHop, p1Client)
	defer conn.Close()
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello" {
		t.Fatalf("got %q", buf)
	}
}

func openOverlay(t *testing.T, proxyAddr string, dst uint32, port uint16, flags uint16, client *tls.Config) net.Conn {
	t.Helper()
	d := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := tls.DialWithDialer(d, "tcp", proxyAddr, client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	open := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Flags:   flags,
		Session: uint64(time.Now().UnixNano()),
		DstNode: dst,
		Payload: tunnel.PortPayload(port),
	}
	if err := tunnel.WriteFrame(conn, open); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	return conn
}
