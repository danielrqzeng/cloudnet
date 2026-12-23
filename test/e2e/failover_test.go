package e2e

import (
	"context"
	"io"
	"os"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestPathFailoverSkipsUnavailableHop(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-failover")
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
	dir, err := os.MkdirTemp("", "cn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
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

	g := topology.New()
	g.SetLink(1, 3, topology.Metrics{RTTms: 1})
	g.SetLink(3, 2, topology.Metrics{RTTms: 1})
	g.SetLink(1, 2, topology.Metrics{RTTms: 100})
	g.SetLink(2, 100, topology.Metrics{RTTms: 1})

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		Graph:            g,
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.TCPAddr() != "" && pA.PeerReadyFor(2) })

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
	if pA.Relayed() != 0 {
		t.Fatalf("expected direct fallback, relayed=%d", pA.Relayed())
	}
}
