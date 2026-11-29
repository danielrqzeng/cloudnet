package embed

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func startUDPEcho(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteToUDP(buf[:n], addr)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

func testPair(t *testing.T, ca *pki.CA, id string) ([]byte, []byte) {
	t.Helper()
	key, csr, err := pki.NewCSR(id)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.Issue(csr, id, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func TestDialPacketThroughOverlay(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-udp")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := testPair(t, ca, "proxy-1")
	p2Cert, p2Key := testPair(t, ca, "proxy-2")
	p1Server, _ := tunnel.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := tunnel.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := tunnel.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := tunnel.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	backendPort := startUDPEcho(t)
	sockB := filepath.Join(t.TempDir(), "ep-b.sock")

	endpointKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	endpointSignPub, endpointSignPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	embedPub, embedPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	epB := endpoint.New(endpoint.Config{
		Socket: sockB, SessionPrivateKey: endpointKey.Bytes(),
		SessionSigningKey: endpointSignPriv, EmbedPublicKey: embedPub,
	})
	go func() { _ = epB.Run(ctx) }()
	waitFile(t, sockB)

	pB := proxy.New(proxy.Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0", EndpointSocket: sockB,
		ServerTLS: p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitAddr(t, pB.Addr)

	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", PeerAddr: pB.Addr(),
		IngressAddr: "127.0.0.1:0", EndpointSocket: filepath.Join(t.TempDir(), "unused.sock"),
		ServerTLS: p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitAddr(t, pA.IngressAddr)
	for !pA.PeerReady() {
		time.Sleep(10 * time.Millisecond)
	}

	n, err := New(Config{
		NodeID: 1, ProxyIngress: pA.IngressAddr(),
		EndpointPublicKey:   endpointKey.PublicKey().Bytes(),
		EndpointSigningKeys: [][]byte{endpointSignPub},
		EmbedSigningKey:     embedPriv,
	})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := n.DialPacketMulti(ctx, 2, uint16(backendPort), []string{"127.0.0.1:1", pA.IngressAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err := pc.WriteTo([]byte("udp"), nil); err != nil {
		t.Fatal(err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 16)
	nn, _, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:nn]) != "udp" {
		t.Fatalf("got %q", buf[:nn])
	}

	dual, err := n.DialPacketDual(ctx, 2, uint16(backendPort), []string{pA.IngressAddr(), pA.IngressAddr()})
	if err != nil {
		t.Fatal(err)
	}
	defer dual.Close()
	if got := dual.(*packetConn).PathCount(); got != 2 {
		t.Fatalf("paths %d", got)
	}
	if _, err := dual.WriteTo([]byte("dual"), nil); err != nil {
		t.Fatal(err)
	}
	_ = dual.SetReadDeadline(time.Now().Add(3 * time.Second))
	nn, _, err = dual.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:nn]) != "dual" {
		t.Fatalf("dual got %q", buf[:nn])
	}
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("file not ready: " + path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitAddr(t *testing.T, fn func() string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if fn() != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("address not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
