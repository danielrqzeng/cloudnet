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

func TestMatrixDistributionRouting(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-dist")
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

	kv := matrix.NewMemoryKV()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go matrix.NewCollectorKV(kv, "/cn", 10*time.Millisecond, nil).Run(ctx)

	backendPort := startEcho(t)

	gA, gR, gB := matrix.New(), matrix.New(), matrix.New()
	localA, localR := matrix.New(), matrix.New()
	localA.Seed(1, 2, topology.Metrics{Cost: 100})
	localA.Seed(1, 3, topology.Metrics{})
	localR.Seed(3, 2, topology.Metrics{})

	pB := proxy.New(proxy.Config{
		NodeID:           2,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		Matrix:           gB,
		KV:               kv,
		Prefix:           "/cn",
		ProbeInterval:    20 * time.Millisecond,
		ServerTLS:        p2Server,
		ClientTLS:        p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B listen", func() bool { return pB.Addr() != "" })
	startEndpointLeaf(t, ctx, pB, 2, 100, p2Client)
	gA.Seed(2, 100, topology.Metrics{RTTms: 1})
	gR.Seed(2, 100, topology.Metrics{RTTms: 1})

	pR := proxy.New(proxy.Config{
		NodeID:           3,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		Matrix:           gR,
		Local:            localR,
		KV:               kv,
		Prefix:           "/cn",
		ProbeInterval:    20 * time.Millisecond,
		ServerTLS:        p3Server,
		ClientTLS:        p3Client,
	})
	go func() { _ = pR.Run(ctx) }()
	waitFor(t, "proxy R listen", func() bool { return pR.Addr() != "" })

	gStatic := topology.New()
	gStatic.SetLink(1, 3, topology.Metrics{RTTms: 1})
	gStatic.SetLink(3, 2, topology.Metrics{RTTms: 1})
	gStatic.SetLink(2, 100, topology.Metrics{RTTms: 1})
	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Peers:            map[uint32]string{3: pR.Addr()},
		Graph:            gStatic,
		Matrix:           gA,
		Local:            localA,
		KV:               kv,
		Prefix:           "/cn",
		ProbeInterval:    20 * time.Millisecond,
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A ingress", func() bool { return pA.TCPAddr() != "" })

	// A 从 collector 学到 R->B，而不是来自本地探测。
	waitFor(t, "distributed matrix", func() bool {
		return gA.Has(1, 3) && gA.Has(3, 2)
	})
	gA.Seed(2, 100, topology.Metrics{RTTms: 1})
	gR.Seed(2, 100, topology.Metrics{RTTms: 1})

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
		t.Fatal("expected A->R->B from the distributed matrix")
	}
}
