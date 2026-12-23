package e2e

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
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

func TestUDPThroughOverlay(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-udp")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, _ := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	backendPort := startUDPEcho(t)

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

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A ingress", func() bool { return pA.TCPAddr() != "" && pA.PeerReady() })

	conn := openOverlay(t, pA.TCPAddr(), 100, uint16(backendPort), tunnel.FlagUDP|tunnel.FlagHopByHop, p1Client)
	if err := tunnel.WriteFrame(conn, tunnel.Frame{
		Type:    tunnel.TypeDatagram,
		Session: 1,
		Payload: []byte("udp"),
	}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	f, err := tunnel.ReadFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != tunnel.TypeDatagram || string(f.Payload) != "udp" {
		t.Fatalf("frame %+v", f)
	}
}
