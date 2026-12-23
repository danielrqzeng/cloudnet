package e2e

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestProbeMatrixRouting(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-matrix")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p3Cert, p3Key := certFor(t, ca, "proxy-3")

	p1Server, _ := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)
	p3Server, _ := transport.ServerTLS(p3Cert, p3Key, ca.CertPEM)
	p3Client, _ := transport.ClientTLS(p3Cert, p3Key, ca.CertPEM)

	store := matrix.New()
	// A->B 直连被策略惩罚，经中转更便宜。
	store.Seed(1, 2, topology.Metrics{Cost: 100})
	store.Seed(1, 3, topology.Metrics{})
	store.Seed(3, 2, topology.Metrics{})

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

	pR := proxy.New(proxy.Config{
		NodeID:           3,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		Matrix:           store,
		ProbeInterval:    20 * time.Millisecond,
		ServerTLS:        p3Server,
		ClientTLS:        p3Client,
	})
	go func() { _ = pR.Run(ctx) }()
	waitFor(t, "proxy R listen", func() bool { return pR.Addr() != "" })

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Peers: map[uint32]string{
			2: pB.Addr(),
			3: pR.Addr(),
		},
		Matrix:        store,
		ProbeInterval: 20 * time.Millisecond,
		ServerTLS:     p1Server,
		ClientTLS:     p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A ingress", func() bool { return pA.TCPAddr() != "" })

	waitFor(t, "matrix edges", func() bool {
		return store.Has(1, 3) && store.Has(3, 2) && store.Has(1, 2)
	})
	store.Seed(2, 100, topology.Metrics{RTTms: 1})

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
	if pR.Relayed() == 0 {
		t.Fatal("expected the relay path A->R->B")
	}
}
