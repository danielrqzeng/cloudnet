package e2e

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/topology"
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
	p1Server, _ := tunnel.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := tunnel.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := tunnel.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := tunnel.ClientTLS(p2Cert, p2Key, ca.CertPEM)
	p3Server, _ := tunnel.ServerTLS(p3Cert, p3Key, ca.CertPEM)
	p3Client, _ := tunnel.ClientTLS(p3Cert, p3Key, ca.CertPEM)

	kv := matrix.NewMemoryKV()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go matrix.NewCollectorKV(kv, "/cn", 10*time.Millisecond, nil).Run(ctx)

	backendPort := startEcho(t)
	sockB := filepath.Join(t.TempDir(), "ep-b.sock")
	epB := endpoint.New(endpoint.Config{Socket: sockB})
	go func() { _ = epB.Run(ctx) }()
	waitFor(t, "endpoint B socket", func() bool { _, err := os.Stat(sockB); return err == nil })

	gA, gR, gB := matrix.New(), matrix.New(), matrix.New()
	localA, localR := matrix.New(), matrix.New()
	localA.Seed(1, 2, topology.Metrics{Cost: 100})
	localA.Seed(1, 3, topology.Metrics{})
	localR.Seed(3, 2, topology.Metrics{})

	pB := proxy.New(proxy.Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0", EndpointSocket: sockB,
		Matrix: gB, KV: kv, Prefix: "/cn", ProbeInterval: 20 * time.Millisecond,
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B listen", func() bool { return pB.Addr() != "" })

	pR := proxy.New(proxy.Config{
		NodeID: 3, ListenAddr: "127.0.0.1:0", EndpointSocket: filepath.Join(t.TempDir(), "unused-r.sock"),
		Peers:  map[uint32]string{2: pB.Addr()},
		Matrix: gR, Local: localR, KV: kv, Prefix: "/cn",
		ProbeInterval: 20 * time.Millisecond,
		ServerTLS:     p3Server, ClientTLS: p3Client,
	})
	go func() { _ = pR.Run(ctx) }()
	waitFor(t, "proxy R listen", func() bool { return pR.Addr() != "" })

	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", IngressAddr: "127.0.0.1:0",
		EndpointSocket: filepath.Join(t.TempDir(), "unused-a.sock"),
		Peers:          map[uint32]string{2: pB.Addr(), 3: pR.Addr()},
		Matrix:         gA, Local: localA, KV: kv, Prefix: "/cn",
		ProbeInterval: 20 * time.Millisecond,
		ServerTLS:     p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A ingress", func() bool { return pA.IngressAddr() != "" })

	// A learns R->B from the collector, not from a local probe.
	waitFor(t, "distributed matrix", func() bool {
		return gA.Has(1, 3) && gA.Has(3, 2)
	})

	epA := endpoint.New(endpoint.Config{
		ListenAddr: "127.0.0.1:0", ForwardNode: 2, ForwardPort: backendPort,
		ProxyIngress: pA.IngressAddr(),
	})
	go func() { _ = epA.Run(ctx) }()
	waitFor(t, "endpoint A listen", func() bool { return epA.Addr() != "" })

	conn, err := net.Dial("tcp", epA.Addr())
	if err != nil {
		t.Fatal(err)
	}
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
