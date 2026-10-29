package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/yourorg/cloudnet/internal/tunnel"
)

type Config struct {
	NodeID         uint32
	ListenAddr     string
	PeerAddr       string
	IngressAddr    string
	EndpointSocket string
	ServerTLS      *tls.Config
	ClientTLS      *tls.Config
}

// Proxy is the M0 data plane: it accepts local ingress connections, opens a
// QUIC stream to its peer, and delivers frames to the local endpoint.
type Proxy struct {
	cfg Config

	mu      sync.Mutex
	ln      *tunnel.Listener
	ingress net.Listener
	peer    *tunnel.Link
}

func New(cfg Config) *Proxy { return &Proxy{cfg: cfg} }

func (p *Proxy) Addr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln == nil {
		return ""
	}
	return p.ln.Addr().String()
}

func (p *Proxy) IngressAddr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ingress == nil {
		return ""
	}
	return p.ingress.Addr().String()
}

func (p *Proxy) Run(ctx context.Context) error {
	ln, err := tunnel.Listen(p.cfg.ListenAddr, p.cfg.ServerTLS)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	p.mu.Lock()
	p.ln = ln
	p.mu.Unlock()
	defer ln.Close()

	if p.cfg.IngressAddr != "" {
		il, err := net.Listen("tcp", p.cfg.IngressAddr)
		if err != nil {
			return fmt.Errorf("ingress listen: %w", err)
		}
		p.mu.Lock()
		p.ingress = il
		p.mu.Unlock()
		defer il.Close()
		go p.acceptIngress(ctx, il)
	}

	if p.cfg.PeerAddr != "" {
		go p.connectPeer(ctx)
	}

	for {
		link, err := ln.Accept(ctx)
		if err != nil {
			return err
		}
		go p.handleLink(ctx, link)
	}
}

func (p *Proxy) connectPeer(ctx context.Context) {
	for {
		link, err := tunnel.Dial(ctx, p.cfg.PeerAddr, p.cfg.ClientTLS)
		if err == nil {
			p.mu.Lock()
			p.peer = link
			p.mu.Unlock()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (p *Proxy) PeerReady() bool { return p.peerLink() != nil }

func (p *Proxy) peerLink() *tunnel.Link {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peer
}

func (p *Proxy) acceptIngress(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go p.handleIngress(ctx, conn)
	}
}

func (p *Proxy) handleIngress(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	open, err := tunnel.ReadFrame(conn)
	if err != nil || open.Type != tunnel.TypeOpen {
		return
	}
	if open.DstNode == p.cfg.NodeID {
		p.serveLocal(ctx, conn, open)
		return
	}
	peer := p.peerLink()
	if peer == nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		return
	}
	stream, err := peer.OpenStream(ctx)
	if err != nil {
		return
	}
	if err := tunnel.WriteFrame(stream, open); err != nil {
		_ = stream.Close()
		return
	}
	bridge(conn, stream)
}

func (p *Proxy) handleLink(ctx context.Context, link *tunnel.Link) {
	for {
		stream, err := link.AcceptStream(ctx)
		if err != nil {
			return
		}
		go func() {
			open, err := tunnel.ReadFrame(stream)
			if err != nil || open.Type != tunnel.TypeOpen {
				_ = stream.Close()
				return
			}
			if open.DstNode != p.cfg.NodeID {
				_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
				_ = stream.Close()
				return
			}
			p.serveLocal(ctx, stream, open)
		}()
	}
}

func (p *Proxy) serveLocal(_ context.Context, conn io.ReadWriteCloser, open tunnel.Frame) {
	uds, err := net.Dial("unix", p.cfg.EndpointSocket)
	if err != nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		_ = conn.Close()
		return
	}
	if err := tunnel.WriteFrame(uds, open); err != nil {
		_ = uds.Close()
		_ = conn.Close()
		return
	}
	bridge(conn, uds)
}

func bridge(a, b io.ReadWriteCloser) {
	go func() {
		_, _ = io.Copy(a, b)
		_ = a.Close()
		_ = b.Close()
	}()
	_, _ = io.Copy(b, a)
	_ = a.Close()
	_ = b.Close()
}
