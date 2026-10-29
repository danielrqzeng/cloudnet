package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yourorg/cloudnet/internal/matrix"
	"github.com/yourorg/cloudnet/internal/probe"
	"github.com/yourorg/cloudnet/internal/topology"
	"github.com/yourorg/cloudnet/internal/tunnel"
)

type Config struct {
	NodeID         uint32
	ListenAddr     string
	PeerAddr       string            // M0 single peer
	Peers          map[uint32]string // M1 multi-link: node id -> QUIC addr
	Graph          *topology.Graph
	Matrix         *matrix.Store
	ProbeInterval  time.Duration
	IngressAddr    string
	EndpointSocket string
	ServerTLS      *tls.Config
	ClientTLS      *tls.Config
	Passive        bool
}

// Proxy is the data plane. It accepts local ingress streams, computes a
// source route, and forwards frames hop by hop.
type Proxy struct {
	cfg Config

	mu      sync.Mutex
	ln      *tunnel.Listener
	ingress net.Listener
	peer    *tunnel.Link
	links   map[uint32]*tunnel.Link
	relayed atomic.Uint64
}

func New(cfg Config) *Proxy {
	return &Proxy{cfg: cfg, links: make(map[uint32]*tunnel.Link)}
}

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

func (p *Proxy) Relayed() uint64 { return p.relayed.Load() }

func (p *Proxy) Run(ctx context.Context) error {
	var ln *tunnel.Listener
	if !p.cfg.Passive {
		var err error
		ln, err = tunnel.Listen(p.cfg.ListenAddr, p.cfg.ServerTLS)
		if err != nil {
			return fmt.Errorf("listen: %w", err)
		}
		p.mu.Lock()
		p.ln = ln
		p.mu.Unlock()
		defer ln.Close()
	}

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

	for id, addr := range p.cfg.Peers {
		go p.connectPeerID(ctx, id, addr)
	}
	if p.cfg.PeerAddr != "" {
		go p.connectPeer(ctx)
	}

	if ln == nil {
		<-ctx.Done()
		return ctx.Err()
	}

	for {
		link, err := ln.Accept(ctx)
		if err != nil {
			return err
		}
		go p.acceptLink(ctx, link)
	}
}

// acceptLink consumes the Hello stream, learns the peer node id, then serves
// streams on the link.
func (p *Proxy) acceptLink(ctx context.Context, link *tunnel.Link) {
	stream, err := link.AcceptStream(ctx)
	if err != nil {
		return
	}
	f, err := tunnel.ReadFrame(stream)
	_ = stream.Close()
	if err != nil || f.Type != tunnel.TypeHello || f.SrcNode == 0 {
		return
	}
	p.mu.Lock()
	p.links[f.SrcNode] = link
	p.mu.Unlock()
	p.handleLink(ctx, link)
}

func (p *Proxy) sendHello(ctx context.Context, link *tunnel.Link) {
	stream, err := link.OpenStream(ctx)
	if err != nil {
		return
	}
	_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeHello, SrcNode: p.cfg.NodeID})
	_ = stream.Close()
}

func (p *Proxy) connectPeer(ctx context.Context) {
	for {
		link, err := tunnel.Dial(ctx, p.cfg.PeerAddr, p.cfg.ClientTLS)
		if err == nil {
			p.mu.Lock()
			p.peer = link
			p.mu.Unlock()
			p.sendHello(ctx, link)
			go p.handleLink(ctx, link)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (p *Proxy) connectPeerID(ctx context.Context, id uint32, addr string) {
	for {
		link, err := tunnel.Dial(ctx, addr, p.cfg.ClientTLS)
		if err == nil {
			p.mu.Lock()
			p.links[id] = link
			p.mu.Unlock()
			p.sendHello(ctx, link)
			if p.cfg.Matrix != nil {
				go probe.New(link, p.cfg.NodeID, id, p.cfg.Matrix, p.cfg.ProbeInterval).Run(ctx)
			}
			go p.handleLink(ctx, link)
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

func (p *Proxy) PeerReadyFor(id uint32) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.links[id]
	return ok
}

func (p *Proxy) peerLink() *tunnel.Link {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peer
}

func (p *Proxy) linkFor(id uint32) *tunnel.Link {
	p.mu.Lock()
	defer p.mu.Unlock()
	if l, ok := p.links[id]; ok {
		return l
	}
	return nil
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

	graph := p.cfg.Graph
	if graph == nil && p.cfg.Matrix != nil {
		graph = p.cfg.Matrix.Graph()
	}
	if graph != nil {
		path, _, err := graph.ShortestPath(p.cfg.NodeID, open.DstNode)
		if err != nil || len(path) < 2 {
			_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
			return
		}
		open.HopList = append([]uint32(nil), path[1:]...)
		open.Hops = 0
		open.TTL = topology.MaxHops
		link := p.linkFor(open.HopList[0])
		if link == nil {
			_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
			return
		}
		stream, err := link.OpenStream(ctx)
		if err != nil {
			return
		}
		if err := tunnel.WriteFrame(stream, open); err != nil {
			_ = stream.Close()
			return
		}
		bridge(conn, stream)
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
			if err != nil {
				_ = stream.Close()
				return
			}
			if open.Type == tunnel.TypePing {
				_ = tunnel.WriteFrame(stream, tunnel.Frame{
					Type: tunnel.TypePong, Session: open.Session, Payload: open.Payload,
				})
				_ = stream.Close()
				return
			}
			if open.Type != tunnel.TypeOpen {
				_ = stream.Close()
				return
			}
			if open.DstNode == p.cfg.NodeID {
				p.serveLocal(ctx, stream, open)
				return
			}
			if len(open.HopList) == 0 || int(open.Hops)+1 >= len(open.HopList) {
				_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
				_ = stream.Close()
				return
			}
			if open.TTL == 0 {
				_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
				_ = stream.Close()
				return
			}
			open.Hops++
			open.TTL--
			next := open.HopList[open.Hops]
			outLink := p.linkFor(next)
			if outLink == nil {
				_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
				_ = stream.Close()
				return
			}
			out, err := outLink.OpenStream(ctx)
			if err != nil {
				_ = stream.Close()
				return
			}
			if err := tunnel.WriteFrame(out, open); err != nil {
				_ = out.Close()
				_ = stream.Close()
				return
			}
			p.relayed.Add(1)
			bridge(stream, out)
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
