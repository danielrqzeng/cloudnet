package e2e

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestPassiveNodeDialedOut(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-passive")
	if err != nil {
		t.Fatal(err)
	}
	p3Cert, p3Key := certFor(t, ca, "proxy-3")
	p4Cert, p4Key := certFor(t, ca, "proxy-4")
	p3Server, _ := transport.ServerTLS(p3Cert, p3Key, ca.CertPEM)
	p3Client, _ := transport.ClientTLS(p3Cert, p3Key, ca.CertPEM)
	p4Server, _ := transport.ServerTLS(p4Cert, p4Key, ca.CertPEM)
	p4Client, _ := transport.ClientTLS(p4Cert, p4Key, ca.CertPEM)

	store := matrix.New()
	backendPort := startEcho(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// R 可达；P 是被动节点，只向 R 拨号。
	pR := proxy.New(proxy.Config{
		NodeID:           3,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Matrix:           store,
		ProbeInterval:    20 * time.Millisecond,
		ServerTLS:        p3Server,
		ClientTLS:        p3Client,
	})
	go func() { _ = pR.Run(ctx) }()
	waitFor(t, "proxy R listen", func() bool { return pR.Addr() != "" })
	startEndpointLeaf(t, ctx, pR, 3, 100, p3Client)

	pP := proxy.New(proxy.Config{
		NodeID:        4,
		Passive:       true,
		Peers:         map[uint32]string{3: pR.Addr()},
		Matrix:        store,
		ProbeInterval: 20 * time.Millisecond,
		ServerTLS:     p4Server,
		ClientTLS:     p4Client,
	})
	go func() { _ = pP.Run(ctx) }()

	waitFor(t, "R learns P via Hello", func() bool { return pR.PeerReadyFor(4) })
	waitFor(t, "R->P matrix edge", func() bool { return store.Has(3, 4) })

	conn := openOverlay(t, pR.TCPAddr(), 100, backendPort, tunnel.FlagHopByHop, p3Client)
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
