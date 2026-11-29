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
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestPassiveNodeDialedOut(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-passive")
	if err != nil {
		t.Fatal(err)
	}
	p3Cert, p3Key := certFor(t, ca, "proxy-3")
	p4Cert, p4Key := certFor(t, ca, "proxy-4")
	p3Server, _ := tunnel.ServerTLS(p3Cert, p3Key, ca.CertPEM)
	p3Client, _ := tunnel.ClientTLS(p3Cert, p3Key, ca.CertPEM)
	p4Server, _ := tunnel.ServerTLS(p4Cert, p4Key, ca.CertPEM)
	p4Client, _ := tunnel.ClientTLS(p4Cert, p4Key, ca.CertPEM)

	store := matrix.New()
	backendPort := startEcho(t)
	sockP := filepath.Join(t.TempDir(), "ep-p.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	epP := endpoint.New(endpoint.Config{Socket: sockP})
	go func() { _ = epP.Run(ctx) }()
	waitFor(t, "endpoint P socket", func() bool { _, err := os.Stat(sockP); return err == nil })

	// R is reachable; P is passive and only dials out to R.
	pR := proxy.New(proxy.Config{
		NodeID: 3, ListenAddr: "127.0.0.1:0", IngressAddr: "127.0.0.1:0",
		EndpointSocket: filepath.Join(t.TempDir(), "unused.sock"),
		Matrix:         store, ProbeInterval: 20 * time.Millisecond,
		ServerTLS: p3Server, ClientTLS: p3Client,
	})
	go func() { _ = pR.Run(ctx) }()
	waitFor(t, "proxy R listen", func() bool { return pR.Addr() != "" })

	pP := proxy.New(proxy.Config{
		NodeID: 4, Passive: true, EndpointSocket: sockP,
		Peers:  map[uint32]string{3: pR.Addr()},
		Matrix: store, ProbeInterval: 20 * time.Millisecond,
		ServerTLS: p4Server, ClientTLS: p4Client,
	})
	go func() { _ = pP.Run(ctx) }()

	waitFor(t, "R learns P via Hello", func() bool { return pR.PeerReadyFor(4) })
	waitFor(t, "R->P matrix edge", func() bool { return store.Has(3, 4) })

	epA := endpoint.New(endpoint.Config{
		ListenAddr: "127.0.0.1:0", ForwardNode: 4, ForwardPort: backendPort,
		ProxyIngress: pR.IngressAddr(),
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
}
