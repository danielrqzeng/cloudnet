package embed

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/yourorg/cloudnet/internal/tunnel"
)

// DialPacket opens a UDP-like connection through the overlay.
func (n *Node) DialPacket(ctx context.Context, nodeID uint32, port uint16) (net.PacketConn, error) {
	return n.DialPacketMulti(ctx, nodeID, port, n.ingresses())
}

// DialPacketMulti tries multiple proxy ingresses, using the first reachable.
func (n *Node) DialPacketMulti(ctx context.Context, nodeID uint32, port uint16, ingresses []string) (net.PacketConn, error) {
	if len(ingresses) == 0 {
		return nil, fmt.Errorf("proxy ingress is not configured")
	}
	p := &packetConn{
		ctx: ctx, nodeID: nodeID, port: port, ingresses: ingresses,
		session: uint64(time.Now().UnixNano()),
		remote:  packetAddr(fmt.Sprintf("node-%d:%d", nodeID, port)),
	}
	p.mu.Lock()
	err := p.openLocked()
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (n *Node) ingresses() []string {
	out := make([]string, 0, len(n.cfg.ProxyIngresses)+1)
	seen := map[string]bool{}
	for _, addr := range append(n.cfg.ProxyIngresses, n.cfg.ProxyIngress) {
		if addr != "" && !seen[addr] {
			out = append(out, addr)
			seen[addr] = true
		}
	}
	return out
}

type packetAddr string

func (a packetAddr) Network() string { return "udp" }
func (a packetAddr) String() string  { return string(a) }

type packetConn struct {
	mu        sync.Mutex
	conn      net.Conn
	ctx       context.Context
	nodeID    uint32
	port      uint16
	ingresses []string
	idx       int
	session   uint64
	remote    net.Addr
	seq       uint32
	wmu       sync.Mutex
	rmu       sync.Mutex
	closed    bool
}

func (p *packetConn) openLocked() error {
	for p.idx < len(p.ingresses) {
		addr := p.ingresses[p.idx]
		var d net.Dialer
		conn, err := d.DialContext(p.ctx, "tcp", addr)
		if err != nil {
			p.idx++
			continue
		}
		open := tunnel.Frame{
			Type: tunnel.TypeOpen, Flags: tunnel.FlagUDP,
			Session: p.session, DstNode: p.nodeID,
			Payload: tunnel.PortPayload(p.port),
		}
		if err := tunnel.WriteFrame(conn, open); err != nil {
			_ = conn.Close()
			p.idx++
			continue
		}
		p.conn = conn
		return nil
	}
	return fmt.Errorf("no reachable proxy ingress")
}

func (p *packetConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return 0, fmt.Errorf("closed")
		}
		if p.conn == nil {
			if err := p.openLocked(); err != nil {
				p.mu.Unlock()
				return 0, err
			}
		}
		conn := p.conn
		p.seq++
		seq := p.seq
		p.mu.Unlock()

		if err := tunnel.WriteFrame(conn, tunnel.Frame{
			Type: tunnel.TypeDatagram, Session: p.session, Seq: seq, Payload: b,
		}); err == nil {
			return len(b), nil
		}
		p.mu.Lock()
		if p.conn == conn {
			_ = p.conn.Close()
			p.conn = nil
			p.idx++
		}
		p.mu.Unlock()
	}
	return 0, fmt.Errorf("write failed on all paths")
}

func (p *packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	p.rmu.Lock()
	defer p.rmu.Unlock()
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return 0, nil, fmt.Errorf("closed")
		}
		if p.conn == nil {
			if err := p.openLocked(); err != nil {
				p.mu.Unlock()
				return 0, nil, err
			}
		}
		conn := p.conn
		p.mu.Unlock()

		f, err := tunnel.ReadFrame(conn)
		if err != nil {
			p.mu.Lock()
			if p.conn == conn {
				_ = p.conn.Close()
				p.conn = nil
				p.idx++
			}
			done := p.idx >= len(p.ingresses)
			p.mu.Unlock()
			if done {
				return 0, nil, err
			}
			continue
		}
		switch f.Type {
		case tunnel.TypeDatagram:
			return copy(b, f.Payload), p.remote, nil
		case tunnel.TypeRst:
			return 0, nil, fmt.Errorf("overlay reset")
		case tunnel.TypeFin:
			return 0, nil, fmt.Errorf("overlay closed")
		}
	}
}

func (p *packetConn) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	if p.conn != nil {
		return p.conn.Close()
	}
	return nil
}

func (p *packetConn) LocalAddr() net.Addr { return p.remote }

func (p *packetConn) SetDeadline(t time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return nil
	}
	return p.conn.SetDeadline(t)
}

func (p *packetConn) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return nil
	}
	return p.conn.SetReadDeadline(t)
}

func (p *packetConn) SetWriteDeadline(t time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return nil
	}
	return p.conn.SetWriteDeadline(t)
}
