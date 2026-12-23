package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
)

// Two proxies that dial each other replace their outbound link with the
// peer's inbound link. The old probe must stop: otherwise its closed-link
// loss=1 samples keep overwriting the healthy edge.
func TestMutualPeerProbeKeepsLatestLink(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-mutual-probe")
	if err != nil {
		t.Fatal(err)
	}
	c1, k1 := certFor(t, ca, "proxy-1")
	c2, k2 := certFor(t, ca, "proxy-2")
	s1, _ := transport.ServerTLS(c1, k1, ca.CertPEM)
	c1tls, _ := transport.ClientTLS(c1, k1, ca.CertPEM)
	s2, _ := transport.ServerTLS(c2, k2, ca.CertPEM)
	c2tls, _ := transport.ClientTLS(c2, k2, ca.CertPEM)

	store := matrix.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p2 := proxy.New(proxy.Config{
		NodeID:           2,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		Matrix:           store,
		ProbeInterval:    20 * time.Millisecond,
		ServerTLS:        s2,
		ClientTLS:        c2tls,
	})
	go func() { _ = p2.Run(ctx) }()
	waitFor(t, "proxy 2 listen", func() bool { return p2.Addr() != "" })

	p1 := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: p2.Addr()},
		Matrix:           store,
		ProbeInterval:    20 * time.Millisecond,
		ServerTLS:        s1,
		ClientTLS:        c1tls,
	})
	go func() { _ = p1.Run(ctx) }()
	waitFor(t, "proxy 1 listen", func() bool { return p1.Addr() != "" })
	p2.AddPeer(1, p1.Addr())

	waitFor(t, "mutual links", func() bool {
		return p1.PeerReadyFor(2) && p2.PeerReadyFor(1)
	})
	waitFor(t, "mutual matrix edges", func() bool {
		return store.Has(1, 2) && store.Has(2, 1)
	})

	time.Sleep(200 * time.Millisecond)
	for _, pair := range [][2]uint32{{1, 2}, {2, 1}} {
		m, ok := store.Get(pair[0], pair[1])
		if !ok {
			t.Fatalf("edge %d->%d missing", pair[0], pair[1])
		}
		if m.Loss != 0 {
			t.Fatalf("edge %d->%d loss=%v, want 0", pair[0], pair[1], m.Loss)
		}
	}
}
