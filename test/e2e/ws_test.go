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
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestWebSocketTransport(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-ws-e2e")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, _ := tunnel.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := tunnel.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := tunnel.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := tunnel.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	backendPort := startEcho(t)
	sockB := filepath.Join(t.TempDir(), "ep-b.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	epB := endpoint.New(endpoint.Config{Socket: sockB})
	go func() { _ = epB.Run(ctx) }()
	waitFor(t, "endpoint B", func() bool { _, err := os.Stat(sockB); return err == nil })

	pB := proxy.New(proxy.Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0", Transport: "ws",
		WSListenAddr: "127.0.0.1:0", EndpointSocket: sockB,
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B ws", func() bool { return pB.WSAddr() != "" })

	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", Transport: "all",
		WSListenAddr: "127.0.0.1:0", IngressAddr: "127.0.0.1:0",
		EndpointSocket: filepath.Join(t.TempDir(), "unused.sock"),
		ServerTLS:      p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.IngressAddr() != "" })

	pA.AddPeerCandidates(2, []proxy.Candidate{{Addr: pB.WSAddr(), Scope: "public", Transport: "ws"}})
	waitFor(t, "ws link", func() bool { return pA.PeerReadyFor(2) })
	if got := pA.PeerTransport(2); got != "ws" {
		t.Fatalf("transport %q", got)
	}

	epA := endpoint.New(endpoint.Config{
		ListenAddr: "127.0.0.1:0", ForwardNode: 2, ForwardPort: backendPort,
		ProxyIngress: pA.IngressAddr(),
	})
	go func() { _ = epA.Run(ctx) }()
	waitFor(t, "endpoint A", func() bool { return epA.Addr() != "" })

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
}
