package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/transport"
)

func TestAllPairsPathProbes(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-pathprobe")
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
	for _, e := range []struct {
		from, to uint32
		cost     float64
	}{
		{1, 2, 100}, {2, 1, 100},
		{1, 3, 0}, {3, 1, 0},
		{3, 2, 0}, {2, 3, 0},
	} {
		store.Seed(e.from, e.to, topology.Metrics{Cost: e.cost})
	}
	paths := matrix.NewPathStore()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pB := proxy.New(proxy.Config{
		NodeID:            2,
		Listeners:         proxyListeners("quic"),
		ListenConfigured:  true,
		Matrix:            store,
		Paths:             paths,
		ProbeInterval:     20 * time.Millisecond,
		PathProbeInterval: 20 * time.Millisecond,
		ServerTLS:         p2Server,
		ClientTLS:         p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B listen", func() bool { return pB.Addr() != "" })

	pR := proxy.New(proxy.Config{
		NodeID:            3,
		Listeners:         proxyListeners("quic"),
		ListenConfigured:  true,
		Peers:             map[uint32]string{2: pB.Addr()},
		Matrix:            store,
		Paths:             paths,
		ProbeInterval:     20 * time.Millisecond,
		PathProbeInterval: 20 * time.Millisecond,
		ServerTLS:         p3Server,
		ClientTLS:         p3Client,
	})
	go func() { _ = pR.Run(ctx) }()
	waitFor(t, "proxy R listen", func() bool { return pR.Addr() != "" })
	waitFor(t, "R->B link", func() bool { return pR.PeerReadyFor(2) })

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		Peers: map[uint32]string{
			2: pB.Addr(),
			3: pR.Addr(),
		},
		Matrix:            store,
		Paths:             paths,
		ProbeInterval:     20 * time.Millisecond,
		PathProbeInterval: 20 * time.Millisecond,
		ServerTLS:         p1Server,
		ClientTLS:         p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A listen", func() bool { return pA.Addr() != "" })

	waitFor(t, "A->B path probe", func() bool {
		_, ok := paths.Get(1, 2)
		return ok
	})
	waitFor(t, "B->A path probe", func() bool {
		_, ok := paths.Get(2, 1)
		return ok
	})

	if pR.Relayed() == 0 {
		t.Fatal("path probes did not traverse R")
	}
}
