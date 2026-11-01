package embed

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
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
		session:   uint64(time.Now().UnixNano()),
		remote:    packetAddr(fmt.Sprintf("node-%d:%d", nodeID, port)),
		datagrams: make(chan []byte, 256),
		done:      make(chan struct{}),
		wake:      make(chan struct{}, 1),
	}
	p.mu.Lock()
	err := p.openLocked()
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	go p.heartbeat()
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
	gen       uint64
	ctx       context.Context
	nodeID    uint32
	port      uint16
	ingresses []string
	idx       int
	session   uint64
	remote    net.Addr
	seq       uint32
	wmu       sync.Mutex
	closed    bool

	datagrams chan []byte
	done      chan struct{}
	wake      chan struct{}
	lastSeen  atomic.Int64
	readDL    time.Time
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
		p.gen++
		p.lastSeen.Store(time.Now().UnixNano())
		go p.readLoop(p.gen, conn)
		return nil
	}
	return fmt.Errorf("no reachable proxy ingress")
}

func (p *packetConn) readLoop(gen uint64, conn net.Conn) {
	for {
		f, err := tunnel.ReadFrame(conn)
		if err != nil {
			p.fail(gen)
			return
		}
		p.lastSeen.Store(time.Now().UnixNano())
		switch f.Type {
		case tunnel.TypeDatagram:
			cp := append([]byte(nil), f.Payload...)
			select {
			case p.datagrams <- cp:
			case <-p.done:
				return
			}
		case tunnel.TypePong:
			// heartbeat ack
		case tunnel.TypeRst, tunnel.TypeFin:
			p.fail(gen)
			return
		}
	}
}

func (p *packetConn) fail(gen uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || gen != p.gen {
		return
	}
	if p.conn != nil {
		_ = p.conn.Close()
		p.conn = nil
	}
	p.idx++
	if err := p.openLocked(); err != nil {
		p.closed = true
		close(p.done)
	}
}

func (p *packetConn) heartbeat() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			if time.Since(time.Unix(0, p.lastSeen.Load())) > 3*time.Second {
				p.mu.Lock()
				gen := p.gen
				p.mu.Unlock()
				p.fail(gen)
				continue
			}
			p.wmu.Lock()
			p.mu.Lock()
			conn := p.conn
			p.mu.Unlock()
			if conn != nil {
				_ = tunnel.WriteFrame(conn, tunnel.Frame{
					Type: tunnel.TypePing, Session: p.session,
					Payload: []byte(time.Now().Format(time.RFC3339Nano)),
				})
			}
			p.wmu.Unlock()
		}
	}
}

func (p *packetConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, fmt.Errorf("closed")
	}
	conn := p.conn
	if conn == nil {
		if err := p.openLocked(); err != nil {
			p.mu.Unlock()
			return 0, err
		}
		conn = p.conn
	}
	p.seq++
	seq := p.seq
	p.mu.Unlock()

	if err := tunnel.WriteFrame(conn, tunnel.Frame{
		Type: tunnel.TypeDatagram, Session: p.session, Seq: seq,
		Stream: uint32(time.Now().UnixMilli()), Payload: b,
	}); err != nil {
		p.mu.Lock()
		gen := p.gen
		p.mu.Unlock()
		p.fail(gen)
		return 0, err
	}
	return len(b), nil
}

func (p *packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		select {
		case data := <-p.datagrams:
			return copy(b, data), p.remote, nil
		case <-p.done:
			return 0, nil, fmt.Errorf("closed")
		case <-p.wake:
		case <-p.deadlineTimer():
			return 0, nil, timeoutError{}
		}
	}
}

func (p *packetConn) deadlineTimer() <-chan time.Time {
	p.mu.Lock()
	dl := p.readDL
	p.mu.Unlock()
	if dl.IsZero() {
		return nil
	}
	d := time.Until(dl)
	if d <= 0 {
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}
	return time.After(d)
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func (p *packetConn) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	close(p.done)
	if p.conn != nil {
		return p.conn.Close()
	}
	return nil
}

func (p *packetConn) LocalAddr() net.Addr { return p.remote }

func (p *packetConn) SetDeadline(t time.Time) error {
	p.mu.Lock()
	p.readDL = t
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

func (p *packetConn) SetReadDeadline(t time.Time) error { return p.SetDeadline(t) }
func (p *packetConn) SetWriteDeadline(time.Time) error  { return nil }
