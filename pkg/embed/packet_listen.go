package embed

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// packetListener 是 embed 侧的一个 UDP 入口租约。
type packetListener struct {
	node       *Node
	id         string
	capability string
	port       uint16
	renewAfter time.Duration

	mu       sync.Mutex
	closed   bool
	done     chan struct{}
	streams  map[string]transport.Stream
	packets  chan packet
	deadline time.Time
}

type packet struct {
	data   []byte
	remote net.Addr
}

// ListenPacket 要求 endpoint 绑定一个 UDP 端口，并返回 embed 侧 PacketConn。
func (n *Node) ListenPacket(ctx context.Context, capabilityID string, port uint16) (net.PacketConn, error) {
	if n.cfg.EndpointNodeID == 0 {
		return nil, fmt.Errorf("endpoint node id is required")
	}
	if n.cfg.SelfNodeID == 0 {
		return nil, fmt.Errorf("embed self node id is required")
	}
	if err := n.ensureLink(ctx); err != nil {
		return nil, err
	}
	resp, err := n.control(ctx, tunnel.ControlRequest{
		Version:      1,
		Op:           tunnel.ControlListen,
		RequestID:    requestID(),
		CapabilityID: capabilityID,
		Protocol:     types.NetworkUDP,
		Port:         port,
	})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("listen packet %s: %s: %s", capabilityID, resp.Code, resp.Error)
	}
	renewAfter := time.Duration(resp.RenewAfter) * time.Second
	if renewAfter <= 0 {
		renewAfter = 20 * time.Second
	}
	pl := &packetListener{
		node:       n,
		id:         resp.LeaseID,
		capability: capabilityID,
		port:       resp.Port,
		renewAfter: renewAfter,
		done:       make(chan struct{}),
		streams:    make(map[string]transport.Stream),
		packets:    make(chan packet, 256),
	}
	n.mu.Lock()
	n.packets[resp.LeaseID] = pl
	n.mu.Unlock()
	go pl.renewLoop()
	return pl, nil
}

func (l *packetListener) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		select {
		case pkt := <-l.packets:
			return copy(p, pkt.data), pkt.remote, nil
		case <-l.done:
			return 0, nil, net.ErrClosed
		}
	}
}

func (l *packetListener) WriteTo(p []byte, addr net.Addr) (int, error) {
	l.mu.Lock()
	stream := l.streams[addr.String()]
	l.mu.Unlock()
	if stream == nil {
		return 0, fmt.Errorf("unknown remote %s", addr)
	}
	if err := tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: append([]byte(nil), p...)}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (l *packetListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	close(l.done)
	streams := l.streams
	l.streams = make(map[string]transport.Stream)
	l.mu.Unlock()
	for _, s := range streams {
		_ = s.Close()
	}
	l.node.mu.Lock()
	delete(l.node.packets, l.id)
	l.node.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = l.node.control(ctx, tunnel.ControlRequest{
		Version:   1,
		Op:        tunnel.ControlRelease,
		RequestID: requestID(),
		LeaseID:   l.id,
	})
	return nil
}

func (l *packetListener) LocalAddr() net.Addr { return &listenAddr{port: l.port} }

func (l *packetListener) SetDeadline(t time.Time) error {
	l.mu.Lock()
	l.deadline = t
	l.mu.Unlock()
	return nil
}

func (l *packetListener) SetReadDeadline(t time.Time) error  { return l.SetDeadline(t) }
func (l *packetListener) SetWriteDeadline(t time.Time) error { return l.SetDeadline(t) }

func (l *packetListener) renewLoop() {
	ticker := time.NewTicker(l.renewAfter)
	defer ticker.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			resp, err := l.node.control(ctx, tunnel.ControlRequest{
				Version:   1,
				Op:        tunnel.ControlRenew,
				RequestID: requestID(),
				LeaseID:   l.id,
			})
			cancel()
			if err != nil || !resp.OK {
				_ = l.Close()
				return
			}
		}
	}
}

// addPacketStream 登记一个远端客户端的流，并启动该流的读取循环。
func (l *packetListener) addPacketStream(remote string, stream transport.Stream) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = stream.Close()
		return
	}
	l.streams[remote] = stream
	l.mu.Unlock()
	go l.readPacketStream(remote, stream)
}

func (l *packetListener) readPacketStream(remote string, stream transport.Stream) {
	defer func() {
		_ = stream.Close()
		l.mu.Lock()
		delete(l.streams, remote)
		l.mu.Unlock()
	}()
	for {
		f, err := tunnel.ReadFrame(stream)
		if err != nil {
			return
		}
		if f.Type != tunnel.TypeDatagram {
			continue
		}
		select {
		case l.packets <- packet{data: append([]byte(nil), f.Payload...), remote: stringAddr(remote)}:
		case <-l.done:
			return
		}
	}
}
