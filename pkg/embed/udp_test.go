package embed

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"net"
	"os"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/traffic"
)

func startUDPEcho(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenUDP("udp", &net.UDPAddr{
		IP:   net.ParseIP("127.0.0.1"),
		Port: 0,
	})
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
	return certPEM, pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: keyDER,
	})
}

func TestDialPacketThroughOverlay(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-udp")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := testPair(t, ca, "proxy-1")
	p2Cert, p2Key := testPair(t, ca, "proxy-2")
	p1Server, _ := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	backendPort := startUDPEcho(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pB := proxy.New(proxy.Config{
		NodeID: 2,
		Listeners: []traffic.Listener{{
			Protocol: "quic",
			Addr:     "127.0.0.1:0",
		}},
		ListenConfigured: true,
		ServerTLS:        p2Server,
		ClientTLS:        p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitAddr(t, pB.Addr)
	epB := endpoint.New(endpoint.Config{
		NodeID:    100,
		TLSClient: p2Client,
	})
	epB.AddProxyTarget(pB.Addr(), 2)
	go func() { _ = epB.Run(ctx) }()
	for !pB.PeerReadyFor(100) {
		time.Sleep(10 * time.Millisecond)
	}

	pA := proxy.New(proxy.Config{
		NodeID: 1,
		Listeners: []traffic.Listener{{
			Protocol: "quic",
			Addr:     "127.0.0.1:0",
		}, {
			Protocol: "tcp",
			Addr:     "127.0.0.1:0",
		}},
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitAddr(t, pA.TCPAddr)
	for !pA.PeerReady() {
		time.Sleep(10 * time.Millisecond)
	}

	n, err := New(Config{
		NodeID:       1,
		ProxyIngress: pA.TCPAddr(),
		TLSClient:    p1Client,
	})
	if err != nil {
		t.Fatal(err)
	}
	pc, err := n.DialPacketMulti(ctx, 100, uint16(backendPort), []string{"127.0.0.1:1", pA.TCPAddr()})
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

	dual, err := n.DialPacketDual(ctx, 100, uint16(backendPort), []string{pA.TCPAddr(), pA.TCPAddr()})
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
