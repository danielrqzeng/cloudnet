package e2e

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/gateway"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func TestEmbedListenThroughEndpoint(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-reverse")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-1")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	port := freePort(t)
	p := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		ServerTLS:        serverTLS,
		ClientTLS:        clientTLS,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "proxy listen", func() bool { return p.Addr() != "" })

	ep := gateway.New(gateway.Config{
		NodeID:    100,
		TLSClient: clientTLS,
		Services: []types.ServiceCapability{{
			ID:        "in-tcp",
			Protocol:  types.TransportTCP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: port, End: port}},
		}},
	})
	ep.AddProxyTarget(p.Addr(), 1)
	go func() { _ = ep.Run(ctx) }()
	waitFor(t, "endpoint edge", func() bool { return p.PeerReadyFor(100) })

	node, err := embed.New(embed.Config{
		SelfNodeID:    200,
		GatewayNodeID: 100,
		ProxyIngress:  p.Addr(),
		TLSClient:     clientTLS,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	ln, err := node.Listen(ctx, "in-tcp", port)
	if err != nil {
		t.Fatalf("embed listen: %v", err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	external, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer external.Close()
	var inbound net.Conn
	select {
	case inbound = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("embed did not accept ingress")
	}
	defer inbound.Close()
	if _, err := external.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(inbound, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello" {
		t.Fatalf("got %q", buf)
	}
}

func freePort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

func TestEmbedDialPacketViaThroughEndpoint(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-egress-udp")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-1")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		ServerTLS:        serverTLS,
		ClientTLS:        clientTLS,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "proxy listen", func() bool { return p.Addr() != "" })

	source := freeUDPPort(t)
	ep := gateway.New(gateway.Config{
		NodeID:    100,
		TLSClient: clientTLS,
		Services: []types.ServiceCapability{{
			ID:        "udp-egress",
			Protocol:  types.NetworkUDP,
			Direction: types.AccessOut,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: source, End: source}},
		}},
	})
	ep.AddProxyTarget(p.Addr(), 1)
	go func() { _ = ep.Run(ctx) }()
	waitFor(t, "endpoint edge", func() bool { return p.PeerReadyFor(100) })

	node, err := embed.New(embed.Config{
		SelfNodeID:    202,
		GatewayNodeID: 100,
		ProxyIngress:  p.Addr(),
		TLSClient:     clientTLS,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	echo := startUDPEcho(t)
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(echo))
	conn, err := node.DialPacketVia(ctx, "udp-egress", target, source)
	if err != nil {
		t.Fatalf("dial packet via: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}

func freeUDPPort(t *testing.T) uint16 {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	return uint16(pc.LocalAddr().(*net.UDPAddr).Port)
}

func TestEmbedListenPacketThroughEndpoint(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-ingress-udp")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-1")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		ServerTLS:        serverTLS,
		ClientTLS:        clientTLS,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "proxy listen", func() bool { return p.Addr() != "" })

	port := freeUDPPort(t)
	ep := gateway.New(gateway.Config{
		NodeID:    100,
		TLSClient: clientTLS,
		Services: []types.ServiceCapability{{
			ID:        "udp-in",
			Protocol:  types.NetworkUDP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: port, End: port}},
		}},
	})
	ep.AddProxyTarget(p.Addr(), 1)
	go func() { _ = ep.Run(ctx) }()
	waitFor(t, "endpoint edge", func() bool { return p.PeerReadyFor(100) })

	node, err := embed.New(embed.Config{
		SelfNodeID:    203,
		GatewayNodeID: 100,
		ProxyIngress:  p.Addr(),
		TLSClient:     clientTLS,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	pc, err := node.ListenPacket(ctx, "udp-in", port)
	if err != nil {
		t.Fatalf("listen packet: %v", err)
	}
	defer pc.Close()

	client, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: int(port)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	_ = pc.SetDeadline(time.Now().Add(3 * time.Second))
	n, remote, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "ping" {
		t.Fatalf("got %q", buf[:n])
	}
	if _, err := pc.WriteTo([]byte("pong"), remote); err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 4)
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(client, out); err != nil {
		t.Fatal(err)
	}
	if string(out) != "pong" {
		t.Fatalf("got %q", out)
	}
}
