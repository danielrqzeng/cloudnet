package e2e

import (
	"context"
	"encoding/json"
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
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestSessionStats(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-session")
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
		NodeID: 2, ListenAddr: "127.0.0.1:0", EndpointSocket: sockB,
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B", func() bool { return pB.Addr() != "" })

	kv := matrix.NewMemoryKV()
	sink := session.NewMemorySink()
	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", PeerAddr: pB.Addr(),
		IngressAddr: "127.0.0.1:0", EndpointSocket: filepath.Join(t.TempDir(), "unused.sock"),
		KV: kv, Prefix: "/cn", SessionSink: sink,
		ServerTLS: p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.IngressAddr() != "" && pA.PeerReady() })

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
	if st.DstNode != 2 || st.Port != backendPort || st.Scheme != "tcp" {
		t.Fatalf("bad session %+v", st)
	}
	if st.BytesIn < 5 || st.BytesOut < 5 {
		t.Fatalf("bytes in/out = %d/%d", st.BytesIn, st.BytesOut)
	}

	select {
	case batch := <-sink.Batches:
		if len(batch.Stats) != 1 || len(batch.Buckets) < 2 {
			t.Fatalf("batch stats=%d buckets=%d", len(batch.Stats), len(batch.Buckets))
		}
		if batch.Stats[0].BytesIn < 5 || batch.Stats[0].BytesOut < 5 {
			t.Fatalf("batch stats %+v", batch.Stats[0])
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no bucket batch")
	}
}
