package e2e

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func nodeStreamProxy(t *testing.T, id uint32) (*proxy.Proxy, *tls.Config) {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-node-failure")
	if err != nil {
		t.Fatal(err)
	}
	cert, key := certFor(t, ca, "proxy-node")
	serverTLS, _ := transport.ServerTLS(cert, key, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(cert, key, ca.CertPEM)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	p := proxy.New(proxy.Config{
		NodeID: id, Listeners: proxyListeners("quic"), ListenConfigured: true,
		ServerTLS: serverTLS, ClientTLS: clientTLS,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "node failure proxy", func() bool { return p.Addr() != "" })
	return p, clientTLS
}

func readOneWithTimeout(stream transport.Stream, timeout time.Duration) (byte, error) {
	type result struct {
		b   byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		buf := make([]byte, 1)
		_, err := io.ReadFull(stream, buf)
		ch <- result{buf[0], err}
	}()
	select {
	case r := <-ch:
		return r.b, r.err
	case <-time.After(timeout):
		return 0, context.DeadlineExceeded
	}
}

func TestEmbedNodeStreamFailsWithoutListenerOrRoute(t *testing.T) {
	p, clientTLS := nodeStreamProxy(t, 302)
	target, err := embed.New(embed.Config{Name: "no-listener", SelfNodeID: 204, ProxyIngress: p.Addr(), TLSClient: clientTLS})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	source, err := embed.New(embed.Config{Name: "node-source", SelfNodeID: 205, ProxyIngress: p.Addr(), TLSClient: clientTLS})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	ln, err := target.ListenNode()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "no-listener target link", func() bool { return p.PeerReadyFor(204) })
	_ = ln.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := source.DialNode(ctx, 204); err == nil {
		t.Fatal("DialNode to embed without ListenNode succeeded")
	}
	if ctx.Err() != nil {
		t.Fatal("DialNode without listener timed out instead of receiving rejection")
	}
	if _, err := source.DialNode(ctx, 206); err == nil {
		t.Fatal("DialNode to unknown embed succeeded")
	}
}

func TestEmbedNodeStreamBoundedQueueAndImmediateData(t *testing.T) {
	p, clientTLS := nodeStreamProxy(t, 303)
	target, err := embed.New(embed.Config{Name: "queue-target", SelfNodeID: 207, ProxyIngress: p.Addr(), TLSClient: clientTLS})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	source, err := embed.New(embed.Config{Name: "queue-source", SelfNodeID: 208, ProxyIngress: p.Addr(), TLSClient: clientTLS})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	ln, err := target.ListenNode()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	waitFor(t, "queue target link", func() bool { return p.PeerReadyFor(207) })

	var conns []net.Conn
	var accepted net.Conn
	for i := 0; i < 65; i++ {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		conn, err := source.DialNode(ctx, 207)
		cancel()
		if i < 64 {
			if err != nil {
				t.Fatalf("DialNode %d failed: %v", i, err)
			}
			conns = append(conns, conn)
			continue
		}
		if err == nil {
			_ = conn.Close()
			t.Fatal("DialNode succeeded after bounded accept queue was full")
		}
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	// A target that writes immediately after Accept must not race the 0x00
	// handshake byte; the first bytes the caller sees are application bytes.
	bannerCh := make(chan struct{})
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		accepted = c
		_, _ = c.Write([]byte("banner"))
		close(bannerCh)
	}()
	defer func() {
		if accepted != nil {
			_ = accepted.Close()
		}
	}()
	// conns[0] is the first queued connection taken by Accept.
	_ = conns[0].SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, len("banner"))
	if _, err := io.ReadFull(conns[0], buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "banner" {
		t.Fatalf("node stream banner = %q", buf)
	}
	select {
	case <-bannerCh:
	default:
	}
}

func TestEmbedNodeStreamRejectsForgedSource(t *testing.T) {
	p, clientTLS := nodeStreamProxy(t, 304)
	target, err := embed.New(embed.Config{Name: "forged-target", SelfNodeID: 210, ProxyIngress: p.Addr(), TLSClient: clientTLS})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	ln, err := target.ListenNode()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	waitFor(t, "forged target link", func() bool { return p.PeerReadyFor(210) })

	raw, err := transport.Dial(t.Context(), p.Addr(), clientTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	hello, err := raw.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := tunnel.WriteFrame(hello, tunnel.Frame{Type: tunnel.TypeHello, SrcNode: 211, Payload: []byte(types.NodeTypeEmbed)}); err != nil {
		t.Fatal(err)
	}
	ack, err := tunnel.ReadFrame(hello)
	if err != nil || ack.Type != tunnel.TypeHelloAck {
		t.Fatalf("hello ack = %+v, err %v", ack, err)
	}
	_ = hello.Close()

	openCall := func(src uint32) (transport.Stream, error) {
		s, err := raw.Open(t.Context())
		if err != nil {
			return nil, err
		}
		if err := tunnel.WriteFrame(s, tunnel.Frame{
			Type: tunnel.TypeOpen, Session: uint64(time.Now().UnixNano()), SrcNode: src,
			DstNode: 210, Flags: tunnel.FlagNodeCall,
		}); err != nil {
			_ = s.Close()
			return nil, err
		}
		return s, nil
	}
	// The same Hello identity is accepted.
	okStream, err := openCall(211)
	if err != nil {
		t.Fatal(err)
	}
	status, err := readOneWithTimeout(okStream, 3*time.Second)
	if err != nil || status != 0 {
		_ = okStream.Close()
		t.Fatalf("matching source status = %v, err %v", status, err)
	}
	_ = okStream.Close()

	badStream, err := openCall(212)
	if err != nil {
		t.Fatal(err)
	}
	defer badStream.Close()
	if b, err := readOneWithTimeout(badStream, 3*time.Second); err == nil {
		t.Fatalf("forged source stream was forwarded: data=%v", b)
	}
}
