package e2e

import (
	"context"
	"io"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestDualTransportTCP(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-dual")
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
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		ServerTLS:        p2Server,
		ClientTLS:        p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B tcp", func() bool { return pB.TCPAddr() != "" })
	startEndpointLeaf(t, ctx, pB, 2, 100, p2Client)

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		PreferTransport:  "tcp",
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.TCPAddr() != "" })

	t.Logf("pA tcp=%q pB tcp=%q", pA.TCPAddr(), pB.TCPAddr())
	pA.AddPeerCandidates(2, []proxy.Candidate{{
		Addr:      pB.TCPAddr(),
		Scope:     "private",
		Transport: "tcp",
	}})
	waitFor(t, "tcp link", func() bool { return pA.PeerReadyFor(2) })
	if got := pA.PeerTransport(2); got != "tcp" {
		t.Fatalf("transport %q", got)
	}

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
