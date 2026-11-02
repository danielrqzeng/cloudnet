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

// DialPacketMulti opens the first reachable ingress as primary with the rest
// as standby.
func (n *Node) DialPacketMulti(ctx context.Context, nodeID uint32, port uint16, ingresses []string) (net.PacketConn, error) {
	return newPacketConn(ctx, nodeID, port, ingresses, false)
}

// DialPacketDual opens every reachable ingress and duplicates datagrams.
func (n *Node) DialPacketDual(ctx context.Context, nodeID uint32, port uint16, ingresses []string) (net.PacketConn, error) {
	return newPacketConn(ctx, nodeID, port, ingresses, true)
}

func newPacketConn(ctx context.Context, nodeID uint32, port uint16, ingresses []string, dual bool) (*packetConn, error) {
	if len(ingresses) == 0 {
		return nil, fmt.Errorf("proxy ingress is not configured")
	}
	p := &packetConn{
		ctx: ctx, nodeID: nodeID, port: port, ingresses: ingresses, dual: dual,
		session:   uint64(time.Now().UnixNano()),
		remote:    packetAddr(fmt.Sprintf("node-%d:%d", nodeID, port)),
		datagrams: make(chan []byte, 512),
		done:      make(chan struct{}),
		wake:      make(chan struct{}, 1),
		opened:    make(map[int]bool),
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

type packetPath struct {
	idx      int
	conn     net.Conn
	lastSeen atomic.Int64
}

type packetConn struct {
	mu        sync.Mutex
	ctx       context.Context
	nodeID    uint32
	port      uint16
	ingresses []string
	opened    map[int]bool
	paths     []*packetPath
	dual      bool
	session   uint64
	remote    net.Addr
	seq       uint32
	wmu       sync.Mutex
	rmu       sync.Mutex
	closed    bool

	datagrams chan []byte
	done      chan struct{}
	wake      chan struct{}
	readDL    time.Time
}

func (p *packetConn) openLocked() error {
	for i := 0; i < len(p.ingresses); i++ {
		if p.opened[i] {
			continue
		}
		p.opened[i] = true
		addr := p.ingresses[i]
		var d net.Dialer
		conn, err := d.DialContext(p.ctx, "tcp", addr)
		if err != nil {
			continue
		}
		open := tunnel.Frame{
			Type: tunnel.TypeOpen, Flags: tunnel.FlagUDP,
			Session: p.session, DstNode: p.nodeID,
			Payload: tunnel.PortPayload(p.port),
		}
		if err := tunnel.WriteFrame(conn, open); err != nil {
			_ = conn.Close()
			continue
		}
		path := &packetPath{idx: i, conn: conn}
		path.lastSeen.Store(time.Now().UnixNano())
		p.paths = append(p.paths, path)
		go p.readLoop(path)
		if !p.dual {
			return nil
		}
	}
	if len(p.paths) == 0 {
		return fmt.Errorf("no reachable proxy ingress")
	}
	return nil
}

func (p *packetConn) readLoop(path *packetPath) {
	for {
		f, err := tunnel.ReadFrame(path.conn)
		if err != nil {
			p.dropPath(path)
			return
		}
		path.lastSeen.Store(time.Now().UnixNano())
		switch f.Type {
		case tunnel.TypeDatagram:
			cp := append([]byte(nil), f.Payload...)
			select {
			case p.datagrams <- cp:
			case <-p.done:
				return
			}
		case tunnel.TypePong:
		case tunnel.TypeRst, tunnel.TypeFin:
			p.dropPath(path)
			return
		}
	}
}

func (p *packetConn) dropPath(path *packetPath) {
	p.mu.Lock()
	found := false
	for i, pp := range p.paths {
		if pp == path {
			p.paths = append(p.paths[:i], p.paths[i+1:]...)
			found = true
			break
		}
	}
	if !found || p.closed {
		p.mu.Unlock()
		return
	}
	_ = path.conn.Close()
	empty := len(p.paths) == 0
	if empty {
		if p.dual {
			p.closed = true
			close(p.done)
		} else if err := p.openLocked(); err != nil {
			p.closed = true
			close(p.done)
		}
	}
	p.mu.Unlock()
}

func (p *packetConn) heartbeat() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			p.mu.Lock()
			paths := append([]*packetPath(nil), p.paths...)
			p.mu.Unlock()
			for _, path := range paths {
				if time.Since(time.Unix(0, path.lastSeen.Load())) > 3*time.Second {
					p.dropPath(path)
					continue
				}
				p.wmu.Lock()
				_ = tunnel.WriteFrame(path.conn, tunnel.Frame{
					Type: tunnel.TypePing, Session: p.session,
					Payload: []byte(time.Now().Format(time.RFC3339Nano)),
				})
				p.wmu.Unlock()
			}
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
	if len(p.paths) == 0 && !p.dual {
		if err := p.openLocked(); err != nil {
			p.mu.Unlock()
			return 0, err
		}
	}
	paths := append([]*packetPath(nil), p.paths...)
	p.seq++
	seq := p.seq
	p.mu.Unlock()

	if len(paths) == 0 {
		return 0, fmt.Errorf("no active path")
	}
	ok := false
	for _, path := range paths {
		if err := tunnel.WriteFrame(path.conn, tunnel.Frame{
			Type: tunnel.TypeDatagram, Session: p.session, Seq: seq,
			Stream: uint32(time.Now().UnixMilli()), Payload: b,
		}); err != nil {
			p.dropPath(path)
			continue
		}
		ok = true
	}
	if !ok {
		return 0, fmt.Errorf("write failed on all paths")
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
	var err error
	for _, path := range p.paths {
		if e := path.conn.Close(); e != nil {
			err = e
		}
	}
	p.paths = nil
	return err
}

func (p *packetConn) LocalAddr() net.Addr { return p.remote }

func (p *packetConn) SetDeadline(t time.Time) error {
	p.mu.Lock()
	p.readDL = t
	for _, path := range p.paths {
		_ = path.conn.SetDeadline(t)
	}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

func (p *packetConn) SetReadDeadline(t time.Time) error { return p.SetDeadline(t) }
func (p *packetConn) SetWriteDeadline(time.Time) error  { return nil }

func (p *packetConn) PathCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.paths)
}
