package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestDynamicProbeConfig(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-config")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, _ := tunnel.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := tunnel.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := tunnel.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := tunnel.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	kv := matrix.NewMemoryKV()
	cs := config.New(kv, "/cn")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pB := proxy.New(proxy.Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0",
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B", func() bool { return pB.Addr() != "" })

	local := matrix.New()
	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", Peers: map[uint32]string{2: pB.Addr()},
		Matrix: local, ConfigStore: cs,
		ServerTLS: p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.Addr() != "" && pA.PeerReadyFor(2) })

	if err := cs.Put(ctx, types.ConfigProbeIntervalSecond, "1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "hot probe interval", func() bool { return pA.ProbeInterval() == time.Second })
	waitFor(t, "probe after config", func() bool { return local.Has(1, 2) })
}
