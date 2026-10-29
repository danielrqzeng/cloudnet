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
	if n.cfg.ProxyIngress == "" {
		return nil, fmt.Errorf("proxy ingress is not configured")
	}
	d := net.Dialer{}
	conn, err := d.DialContext(ctx, "tcp", n.cfg.ProxyIngress)
	if err != nil {
		return nil, err
	}
	open := tunnel.Frame{
		Type: tunnel.TypeOpen, Flags: tunnel.FlagUDP,
		Session: uint64(time.Now().UnixNano()), DstNode: nodeID,
		Payload: tunnel.PortPayload(port),
	}
	if err := tunnel.WriteFrame(conn, open); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &packetConn{conn: conn, remote: packetAddr(fmt.Sprintf("node-%d:%d", nodeID, port))}, nil
}

type packetAddr string

func (a packetAddr) Network() string { return "udp" }
func (a packetAddr) String() string  { return string(a) }

type packetConn struct {
	conn   net.Conn
	remote net.Addr
	wmu    sync.Mutex
	rmu    sync.Mutex
}

func (p *packetConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if err := tunnel.WriteFrame(p.conn, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: b}); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (p *packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	p.rmu.Lock()
	defer p.rmu.Unlock()
	for {
		f, err := tunnel.ReadFrame(p.conn)
		if err != nil {
			return 0, nil, err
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

func (p *packetConn) Close() error                       { return p.conn.Close() }
func (p *packetConn) LocalAddr() net.Addr                { return p.conn.LocalAddr() }
func (p *packetConn) SetDeadline(t time.Time) error      { return p.conn.SetDeadline(t) }
func (p *packetConn) SetReadDeadline(t time.Time) error  { return p.conn.SetReadDeadline(t) }
func (p *packetConn) SetWriteDeadline(t time.Time) error { return p.conn.SetWriteDeadline(t) }
