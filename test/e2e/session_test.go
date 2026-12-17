package e2e

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestSessionStats(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-session")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, _ := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)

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
	waitFor(t, "proxy B", func() bool { return pB.Addr() != "" })
	startEndpointLeaf(t, ctx, pB, 2, 100, p2Client)

	kv := matrix.NewMemoryKV()
	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		KV:               kv,
		Prefix:           "/cn",
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.TCPAddr() != "" && pA.PeerReady() })

	conn := openOverlay(t, pA.TCPAddr(), 100, backendPort, tunnel.FlagHopByHop, p1Client)
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()

	var stats []session.Stats
	deadline := time.Now().Add(5 * time.Second)
	for {
		all, err := kv.List(ctx, "/cn/sessions/")
		if err == nil {
			stats = stats[:0]
			for _, raw := range all {
				var st session.Stats
				if json.Unmarshal([]byte(raw), &st) == nil {
					stats = append(stats, st)
				}
			}
		}
		if len(stats) > 0 {
			break
		}
		if time.Now().After(deadline) {
			all, _ := kv.List(ctx, "/cn/sessions/")
			t.Fatalf("session stats not written; keys=%v", all)
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := stats[0]
	if st.DstNode != 100 || st.Port != backendPort || st.Scheme != "tcp" {
		t.Fatalf("bad session %+v", st)
	}
	if st.BytesIn < 5 || st.BytesOut < 5 {
		t.Fatalf("bytes in/out = %d/%d", st.BytesIn, st.BytesOut)
	}
	if keys, err := kv.List(ctx, "/cn/stat/"); err != nil || len(keys) != 0 {
		t.Fatalf("proxy wrote endpoint stat keys: %v, err=%v", keys, err)
	}
}
