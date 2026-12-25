package e2e

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func TestEmbedNodeStreamWithoutExternalTraffic(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-node")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-node")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := proxy.New(proxy.Config{
		NodeID: 300, Listeners: proxyListeners("quic"), ListenConfigured: true,
		ServerTLS: serverTLS, ClientTLS: clientTLS,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "node stream proxy", func() bool { return p.Addr() != "" })

	target, err := embed.New(embed.Config{
		Name: "target", SelfNodeID: 201, ProxyIngress: p.Addr(), TLSClient: clientTLS,
		Description: "target embed", TagList: []string{"rtp", "sip"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	source, err := embed.New(embed.Config{
		Name: "source", SelfNodeID: 200, ProxyIngress: p.Addr(), TLSClient: clientTLS,
		Description: "source embed", TagList: []string{"asr"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	ln, err := target.ListenNode()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	waitFor(t, "target embed link", func() bool { return p.PeerReadyFor(201) })
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()

	ctx2, cancel2 := context.WithTimeout(ctx, 10*time.Second)
	defer cancel2()
	conn, err := source.DialNode(ctx2, 201)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var remote net.Conn
	select {
	case remote = <-accepted:
	case <-ctx2.Done():
		t.Fatal("target did not accept node stream")
	}
	defer remote.Close()
	if _, err := conn.Write([]byte("node-bytes")); err != nil {
		t.Fatal(err)
	}
	_ = remote.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, len("node-bytes"))
	if _, err := io.ReadFull(remote, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "node-bytes" {
		t.Fatalf("node stream = %q", buf)
	}
}

func TestEmbedNodeStreamToGatewayEmbed(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-node-gw")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-node-gw")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := proxy.New(proxy.Config{
		NodeID: 301, Listeners: proxyListeners("quic"), ListenConfigured: true,
		ServerTLS: serverTLS, ClientTLS: clientTLS,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "gateway node proxy", func() bool { return p.Addr() != "" })
	target, err := embed.New(embed.Config{
		Name: "gateway-target", SelfNodeID: 203, ProxyIngress: p.Addr(), TLSClient: clientTLS,
		ExternalTraffic: []types.ServiceCapability{{ID: "in-tcp", Protocol: types.TransportTCP,
			Direction: types.AccessIn, BindIP: "127.0.0.1", Ports: []types.PortRange{{Start: 0, End: 0}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	source, err := embed.New(embed.Config{Name: "gateway-source", SelfNodeID: 202, ProxyIngress: p.Addr(), TLSClient: clientTLS})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	waitFor(t, "gateway target link", func() bool { return p.PeerReadyFor(203) })
	ln, err := target.ListenNode()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	ctx2, cancel2 := context.WithTimeout(ctx, 10*time.Second)
	defer cancel2()
	conn, err := source.DialNode(ctx2, 203)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("gateway-node")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, len("gateway-node"))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "gateway-node" {
		t.Fatalf("gateway node stream = %q", buf)
	}
}
