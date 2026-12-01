package embed

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sync"
	"time"
)

// ListenPacket asks the local endpoint to bind a public UDP port and delivers
// datagrams, including the original client address, to the app.
func (n *Node) ListenPacket(ctx context.Context, port uint16) (net.PacketConn, error) {
	if n.httpClient == nil {
		return nil, fmt.Errorf("control socket is not configured")
	}
	data, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Addr    string `json:"addr"`
		LeaseID string `json:"lease_id"`
	}
	if err := n.post(ctx, "/v1/listen", map[string]string{
		"scheme":    "udp",
		"addr":      fmt.Sprintf("127.0.0.1:%d", port),
		"data_addr": data.LocalAddr().String(),
	}, &resp); err != nil {
		_ = data.Close()
		return nil, err
	}
	pa, err := net.ResolveUDPAddr("udp", resp.Addr)
	if err != nil {
		_ = data.Close()
		return nil, err
	}
	release := func() error {
		return n.post(context.Background(), "/v1/release", map[string]string{"lease_id": resp.LeaseID}, nil)
	}
	return &leasePacketConn{data: data, addr: pa, release: release}, nil
}

type leasePacketConn struct {
	data      *net.UDPConn
	addr      *net.UDPAddr
	mu        sync.Mutex
	relay     *net.UDPAddr
	release   func() error
	closeOnce sync.Once
}

// ReadFrom receives one datagram from the lease socket.
func (p *leasePacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	buf := make([]byte, 65535)
	n, relay, err := p.data.ReadFromUDP(buf)
	if err != nil {
		return 0, nil, err
	}
	p.mu.Lock()
	p.relay = relay
	p.mu.Unlock()
	client, payload, ok := decodeLeasePacket(buf[:n])
	if !ok {
		return 0, nil, fmt.Errorf("invalid udp lease packet")
	}
	return copy(b, payload), client, nil
}

// WriteTo sends one datagram through the lease socket.
func (p *leasePacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	client, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, fmt.Errorf("expected *net.UDPAddr")
	}
	p.mu.Lock()
	relay := p.relay
	p.mu.Unlock()
	if relay == nil {
		return 0, fmt.Errorf("no client datagram received yet")
	}
	pkt := encodeLeasePacket(client, b)
	if pkt == nil {
		return 0, fmt.Errorf("only IPv4 clients are supported")
	}
	if _, err := p.data.WriteToUDP(pkt, relay); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Close releases the packet lease.
func (p *leasePacketConn) Close() error {
	var err error
	p.closeOnce.Do(func() {
		if p.release != nil {
			_ = p.release()
		}
		err = p.data.Close()
	})
	return err
}

// LocalAddr returns the bound address.
func (p *leasePacketConn) LocalAddr() net.Addr { return p.addr }

// SetDeadline sets the socket deadline.
func (p *leasePacketConn) SetDeadline(t time.Time) error { return p.data.SetDeadline(t) }

// SetReadDeadline sets the read deadline.
func (p *leasePacketConn) SetReadDeadline(t time.Time) error { return p.data.SetReadDeadline(t) }

// SetWriteDeadline sets the write deadline.
func (p *leasePacketConn) SetWriteDeadline(t time.Time) error { return p.data.SetWriteDeadline(t) }

func encodeLeasePacket(client *net.UDPAddr, payload []byte) []byte {
	ip := client.IP.To4()
	if ip == nil {
		return nil
	}
	buf := make([]byte, 7+len(payload))
	buf[0] = 1
	copy(buf[1:5], ip)
	binary.BigEndian.PutUint16(buf[5:7], uint16(client.Port))
	copy(buf[7:], payload)
	return buf
}

func decodeLeasePacket(b []byte) (*net.UDPAddr, []byte, bool) {
	if len(b) < 7 || b[0] != 1 {
		return nil, nil, false
	}
	return &net.UDPAddr{
		IP:   net.IPv4(b[1], b[2], b[3], b[4]),
		Port: int(binary.BigEndian.Uint16(b[5:7])),
	}, b[7:], true
}
