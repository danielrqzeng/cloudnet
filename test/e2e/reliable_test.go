package e2e

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"

	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func TestReliableSession(t *testing.T) {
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
	dir, err := os.MkdirTemp("", "cn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockB := filepath.Join(dir, "b.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	endpointKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signPub, signPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	embedPub, embedPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongEndpointPub, _, _ := ed25519.GenerateKey(rand.Reader)
	wrongEmbedPub, _, _ := ed25519.GenerateKey(rand.Reader)
	epB := endpoint.New(endpoint.Config{
		Socket: sockB, SessionPrivateKey: endpointKey.Bytes(), SessionSigningKey: signPriv,
		EmbedPublicKeys: [][]byte{wrongEmbedPub, embedPub},
	})
	go func() { _ = epB.Run(ctx) }()
	waitFor(t, "endpoint B", func() bool { _, err := os.Stat(sockB); return err == nil })

	pB := proxy.New(proxy.Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0", EndpointSocket: sockB,
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B", func() bool { return pB.Addr() != "" })

	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", PeerAddr: pB.Addr(),
		IngressAddr: "127.0.0.1:0", EndpointSocket: filepath.Join(dir, "unused.sock"),
		ServerTLS: p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A", func() bool { return pA.IngressAddr() != "" && pA.PeerReady() })

	sink := session.NewMemorySink()
	node, err := embed.New(embed.Config{
		NodeID: 1, ProxyIngress: pA.IngressAddr(), SessionSink: sink,
		EndpointPublicKey:   endpointKey.PublicKey().Bytes(),
		EndpointSigningKeys: [][]byte{wrongEndpointPub, signPub},
		EmbedSigningKey:     embedPriv,
	})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := node.DialSession(ctx, 2, backendPort, []string{pA.IngressAddr()})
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

	fake, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	go func() {
		c, err := fake.Accept()
		if err != nil {
			return
		}
		_, _ = tunnel.ReadFrame(c)
		_ = c.Close()
	}()

	resumed, err := node.DialSession(ctx, 2, backendPort, []string{fake.Addr().String(), pA.IngressAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if _, err := resumed.Write([]byte("resume")); err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 6)
	if _, err := io.ReadFull(resumed, out); err != nil {
		t.Fatal(err)
	}
	if string(out) != "resume" {
		t.Fatalf("got %q", out)
	}

	dual, err := node.DialSession(ctx, 2, backendPort, []string{pA.IngressAddr(), pA.IngressAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer dual.Close()
	if _, err := dual.Write([]byte("dual")); err != nil {
		t.Fatal(err)
	}
	dualOut := make([]byte, 4)
	if _, err := io.ReadFull(dual, dualOut); err != nil {
		t.Fatal(err)
	}
	if string(dualOut) != "dual" {
		t.Fatalf("got %q", dualOut)
	}
	paths := dual.(interface{ PathStats() []embed.PathStat }).PathStats()
	if len(paths) != 2 {
		t.Fatalf("paths %+v", paths)
	}
	primary := 0
	for _, p := range paths {
		if p.Primary {
			primary++
		}
	}
	if primary != 1 {
		t.Fatalf("primary count %d: %+v", primary, paths)
	}
	select {
	case batch := <-sink.Batches:
		if len(batch.Paths) == 0 {
			t.Fatalf("empty path batch")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no path stats")
	}

	half, err := node.DialSession(ctx, 2, backendPort, []string{pA.IngressAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer half.Close()
	if _, err := half.Write([]byte("half")); err != nil {
		t.Fatal(err)
	}
	if err := half.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	halfOut := make([]byte, 4)
	if _, err := io.ReadFull(half, halfOut); err != nil {
		t.Fatal(err)
	}
	if string(halfOut) != "half" {
		t.Fatalf("got %q", halfOut)
	}
}
