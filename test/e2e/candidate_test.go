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

func TestCandidateFallback(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-candidate")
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
	waitFor(t, "proxy B", func() bool { return pB.Addr() != "" })
	startEndpointLeaf(t, ctx, pB, 2, 100, p2Client)

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.TCPAddr() != "" })

	pA.AddPeerCandidates(2, []proxy.Candidate{
		{
			Addr:  "127.0.0.1:1",
			Scope: "private",
			Cost:  0,
		},
		{
			Addr:  pB.Addr(),
			Scope: "public",
			Cost:  1,
		},
	})
	waitFor(t, "fallback link", func() bool { return pA.PeerReadyFor(2) })
	if got := pA.PeerScope(2); got != "public" {
		t.Fatalf("scope %q", got)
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
