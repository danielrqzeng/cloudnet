package e2e

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func TestEmbedGatewayListen(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-gateway")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-gateway")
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
	waitFor(t, "proxy gate gateway listen", func() bool { return p.Addr() != "" })

	port := freePort(t)
	node, err := embed.New(embed.Config{
		Name:         "gateway",
		SelfNodeID:   200,
		ProxyIngress: p.Addr(),
		TLSClient:    clientTLS,
		ExternalTraffic: []types.ServiceCapability{{
			ID:        "in-tcp",
			Protocol:  types.TransportTCP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: port, End: port}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	ln, err := node.Listen(ctx, "in-tcp", port)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	waitFor(t, "embed gateway link", func() bool { return p.PeerReadyFor(200) })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	var conn net.Conn
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		conn, err = net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), time.Second)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("hello-gateway")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, len("hello-gateway"))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello-gateway" {
		t.Fatalf("echo = %q", buf)
	}
}

func TestEmbedGatewayRemoteService(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-gateway-remote")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-gateway-remote")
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
	waitFor(t, "proxy gateway remote listen", func() bool { return p.Addr() != "" })

	port := freePort(t)
	telemetryStore, err := sessiontelemetry.OpenStore(t.TempDir() + "/gateway.db")
	if err != nil {
		t.Fatal(err)
	}
	defer telemetryStore.Close()
	telemetry := sessiontelemetry.NewRecorder(telemetryStore, nil)
	gateway, err := embed.New(embed.Config{
		Name:         "gateway",
		SelfNodeID:   200,
		ProxyIngress: p.Addr(),
		TLSClient:    clientTLS,
		Telemetry:    telemetry,
		ExternalTraffic: []types.ServiceCapability{{
			ID:        "in-tcp",
			Protocol:  types.TransportTCP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: port, End: port}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Close()

	service, err := embed.New(embed.Config{
		Name:          "service",
		SelfNodeID:    201,
		GatewayNodeID: 200,
		ProxyIngress:  p.Addr(),
		TLSClient:     clientTLS,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	ln, err := service.Listen(ctx, "in-tcp", port)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	var conn net.Conn
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		conn, err = net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), time.Second)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("hello-remote-gateway")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, len("hello-remote-gateway"))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello-remote-gateway" {
		t.Fatalf("echo = %q", buf)
	}
	_ = conn.Close()
	waitFor(t, "remote gateway telemetry path", func() bool {
		for _, rec := range telemetry.List() {
			if rec.Direction == sessiontelemetry.DirectionOut && len(rec.Nodes) == 3 && rec.Nodes[0] == 201 && rec.Nodes[1] == 1 && rec.Nodes[2] == 200 {
				return true
			}
		}
		return false
	})
}

func TestEmbedGatewaySessionConnAssignsBusinessID(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-gateway-session")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-gateway-session")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := proxy.New(proxy.Config{NodeID: 1, Listeners: proxyListeners("quic"), ListenConfigured: true, ServerTLS: serverTLS, ClientTLS: clientTLS})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "proxy gateway session", func() bool { return p.Addr() != "" })

	st, err := sessiontelemetry.OpenStore(t.TempDir() + "/sessions.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := sessiontelemetry.NewRecorder(st, nil)
	port := freePort(t)
	node, err := embed.New(embed.Config{
		Name: "gateway-session", SelfNodeID: 210, ProxyIngress: p.Addr(), TLSClient: clientTLS,
		ExternalTraffic: []types.ServiceCapability{{ID: "in-tcp", Protocol: types.TransportTCP, Direction: types.AccessIn, BindIP: "127.0.0.1", Ports: []types.PortRange{{Start: port, End: port}}}},
		Telemetry:       rec,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	ln, err := node.Listen(ctx, "in-tcp", port)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	waitFor(t, "embed gateway session link", func() bool { return p.PeerReadyFor(210) })
	var accepted chan net.Conn = make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	var external net.Conn
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		external, err = net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), time.Second)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer external.Close()
	var internal net.Conn
	select {
	case internal = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("accept timed out")
	}
	defer internal.Close()
	sc, ok := internal.(embed.SessionConn)
	if !ok {
		t.Fatalf("ingress conn does not implement SessionConn: %T", internal)
	}
	if err := sc.SetSessionID(9001); err != nil {
		t.Fatal(err)
	}
	if sc.SessionID() != 9001 {
		t.Fatalf("session id = %d", sc.SessionID())
	}
	if _, err := external.Write([]byte("hello-session-id")); err != nil {
		t.Fatal(err)
	}
	_ = internal.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, len("hello-session-id"))
	if _, err := io.ReadFull(internal, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello-session-id" {
		t.Fatalf("got %q", buf)
	}
	_ = internal.Close()
	_ = external.Close()
	waitFor(t, "renamed session telemetry", func() bool {
		in, okIn := rec.Get(9001, sessiontelemetry.DirectionIn)
		out, okOut := rec.Get(9001, sessiontelemetry.DirectionOut)
		return okIn && in.End != 0 && okOut && out.End != 0
	})
}

func TestEmbedGatewayUDPTelemetryAndSessionID(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-gateway-udp")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-gateway-udp")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := proxy.New(proxy.Config{NodeID: 1, Listeners: proxyListeners("quic"), ListenConfigured: true, ServerTLS: serverTLS, ClientTLS: clientTLS})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "proxy gateway udp", func() bool { return p.Addr() != "" })
	st, err := sessiontelemetry.OpenStore(t.TempDir() + "/sessions.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := sessiontelemetry.NewRecorder(st, nil)
	port := freeUDPPort(t)
	node, err := embed.New(embed.Config{
		Name: "gateway-udp", SelfNodeID: 220, ProxyIngress: p.Addr(), TLSClient: clientTLS,
		ExternalTraffic: []types.ServiceCapability{{ID: "udp-in", Protocol: types.NetworkUDP, Direction: types.AccessIn, BindIP: "127.0.0.1", Ports: []types.PortRange{{Start: port, End: port}}}},
		Telemetry:       rec,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	pc, err := node.ListenPacket(ctx, "udp-in", port)
	if err != nil {
		t.Fatal(err)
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
	buf := make([]byte, 16)
	_ = pc.SetDeadline(time.Now().Add(3 * time.Second))
	n, remote, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "ping" {
		t.Fatalf("got %q", buf[:n])
	}
	psc, ok := pc.(embed.PacketSessionConn)
	if !ok {
		t.Fatalf("packet listener does not implement PacketSessionConn: %T", pc)
	}
	oldID, ok := psc.SessionID(remote)
	if !ok || oldID == 0 {
		t.Fatalf("missing UDP session id: %d", oldID)
	}
	if err := psc.SetSessionID(remote, 9002); err != nil {
		t.Fatal(err)
	}
	if got, ok := psc.SessionID(remote); !ok || got != 9002 {
		t.Fatalf("UDP session id = %d", got)
	}
	if _, err := pc.WriteTo([]byte("pong"), remote); err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 16)
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	nn, err := client.Read(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(out[:nn]) != "pong" {
		t.Fatalf("got %q", out[:nn])
	}
	_ = pc.Close()
	_ = client.Close()
	waitFor(t, "renamed UDP session telemetry", func() bool {
		in, okIn := rec.Get(9002, sessiontelemetry.DirectionIn)
		out, okOut := rec.Get(9002, sessiontelemetry.DirectionOut)
		return okIn && in.End != 0 && in.Packets >= 1 && in.Bytes >= 1 && in.Latency.Total() >= 1 &&
			okOut && out.End != 0 && out.Packets >= 1 && out.Bytes >= 1 && out.Latency.Total() >= 1
	})
}
