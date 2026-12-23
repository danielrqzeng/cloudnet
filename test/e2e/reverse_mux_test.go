package e2e

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/gateway"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func TestEmbedListenOverMuxTransports(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transport string
		addr      func(*proxy.Proxy) string
	}{
		{name: "tcp", transport: types.TransportTCP, addr: (*proxy.Proxy).TCPAddr},
		{name: "ws", transport: types.TransportWS, addr: (*proxy.Proxy).WSAddr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testEmbedListenOverMux(t, tc.transport, tc.addr)
		})
	}
}

func testEmbedListenOverMux(t *testing.T, protocol string, proxyAddr func(*proxy.Proxy) string) {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-reverse-mux")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-1")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	kv := matrix.NewMemoryKV()
	port := freePort(t)
	p := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp", "ws"),
		ListenConfigured: true,
		ServerTLS:        serverTLS,
		ClientTLS:        clientTLS,
		KV:               kv,
		Prefix:           types.DefaultPrefix,
		Matrix:           matrix.New(),
		Local:            matrix.New(),
		ProbeInterval:    50 * time.Millisecond,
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
		SelfNodeID:     200,
		GatewayNodeID:  100,
		ProxyIngress:   proxyAddr(p),
		ProxyTransport: protocol,
		TLSClient:      clientTLS,
		ProbeInterval:  50 * time.Millisecond,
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
	if _, err := external.Write([]byte("hello-mux\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("hello-mux\n"))
	if _, err := io.ReadFull(inbound, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello-mux\n" {
		t.Fatalf("got %q", buf)
	}
	if _, err := inbound.Write([]byte("ok\n")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 3)
	if _, err := io.ReadFull(external, reply); err != nil {
		t.Fatal(err)
	}
	if string(reply) != "ok\n" {
		t.Fatalf("reply %q", reply)
	}
}
