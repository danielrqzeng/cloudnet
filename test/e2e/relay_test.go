package e2e

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestThreeProxyRelay(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-relay")
	if err != nil {
		t.Fatal(err)
	}
	cert := func(id string) ([]byte, []byte) { return certFor(t, ca, id) }
	p1Cert, p1Key := cert("proxy-1")
	p2Cert, p2Key := cert("proxy-2")
	p3Cert, p3Key := cert("proxy-3")

	p1Server, _ := tunnel.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := tunnel.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := tunnel.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := tunnel.ClientTLS(p2Cert, p2Key, ca.CertPEM)
	p3Server, _ := tunnel.ServerTLS(p3Cert, p3Key, ca.CertPEM)
	p3Client, _ := tunnel.ClientTLS(p3Cert, p3Key, ca.CertPEM)

	backendPort := startEcho(t)
	sockB := filepath.Join(t.TempDir(), "ep-b.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	epB := endpoint.New(endpoint.Config{Socket: sockB})
	go func() { _ = epB.Run(ctx) }()
	waitFor(t, "endpoint B socket", func() bool { _, err := os.Stat(sockB); return err == nil })

	pB := proxy.New(proxy.Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0", EndpointSocket: sockB,
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B listen", func() bool { return pB.Addr() != "" })

	pR := proxy.New(proxy.Config{
		NodeID: 3, ListenAddr: "127.0.0.1:0", EndpointSocket: filepath.Join(t.TempDir(), "unused.sock"),
		Peers:     map[uint32]string{2: pB.Addr()},
		ServerTLS: p3Server, ClientTLS: p3Client,
	})
	go func() { _ = pR.Run(ctx) }()
	waitFor(t, "proxy R listen", func() bool { return pR.Addr() != "" })
	waitFor(t, "R->B link", func() bool { return pR.PeerReadyFor(2) })

	g := topology.New()
	g.SetLink(1, 3, topology.Metrics{RTTms: 12})
	g.SetLink(3, 2, topology.Metrics{RTTms: 28})
	g.SetLink(1, 2, topology.Metrics{RTTms: 210})

	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", IngressAddr: "127.0.0.1:0",
		EndpointSocket: filepath.Join(t.TempDir(), "unused-a.sock"),
		Peers:          map[uint32]string{2: pB.Addr(), 3: pR.Addr()},
		Graph:          g,
		ServerTLS:      p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A ingress", func() bool { return pA.IngressAddr() != "" })
	waitFor(t, "A->B link", func() bool { return pA.PeerReadyFor(2) })
	waitFor(t, "A->R link", func() bool { return pA.PeerReadyFor(3) })

	epA := endpoint.New(endpoint.Config{
		ListenAddr: "127.0.0.1:0", ForwardNode: 2, ForwardPort: backendPort,
		ProxyIngresses: []string{"127.0.0.1:1", pA.IngressAddr()},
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
		t.Fatal("packet did not go through proxy R")
	}
}
