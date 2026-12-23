package embed

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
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
	streams  map[string]*packetStream
	packets  chan packet
	deadline time.Time
}

type packetStream struct {
	stream            transport.Stream
	telemetry         bool
	telemetryRecorder *sessiontelemetry.Recorder
	nodes             []uint32
	hist              sessiontelemetry.Histogram
	mu                sync.Mutex
	sessionID         uint64
	idleMu            sync.Mutex
	idle              *time.Timer
}

func (p *packetStream) SessionID() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessionID
}

func (p *packetStream) touchIdle() {
	p.idleMu.Lock()
	if p.idle != nil {
		p.idle.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(60*time.Second, func() {
		p.idleMu.Lock()
		same := p.idle == timer
		p.idleMu.Unlock()
		if same {
			_ = p.stream.Close()
		}
	})
	p.idle = timer
	p.idleMu.Unlock()
}

type packet struct {
	data   []byte
	remote net.Addr
}

// ListenPacket 要求网关绑定一个 UDP 端口，并返回 embed 侧 PacketConn。
func (n *Node) ListenPacket(ctx context.Context, capabilityID string, port uint16) (net.PacketConn, error) {
	if n.cfg.GatewayNodeID == 0 {
		return nil, fmt.Errorf("gateway node id is required")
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
		streams:    make(map[string]*packetStream),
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
	ps := l.streams[addr.String()]
	l.mu.Unlock()
	if ps == nil {
		return 0, fmt.Errorf("unknown remote %s", addr)
	}
	if err := tunnel.WriteFrame(ps.stream, tunnel.Frame{
		Type:    tunnel.TypeDatagram,
		Stream:  uint32(l.node.nowTime().UnixMilli()),
		Payload: append([]byte(nil), p...),
	}); err != nil {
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
	l.streams = make(map[string]*packetStream)
	l.mu.Unlock()
	for _, s := range streams {
		_ = s.stream.Close()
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
func (l *packetListener) addPacketStream(remote string, stream transport.Stream, sessionID uint64, telemetry bool, nodes []uint32, gatewayNode uint32, createdAt int64, capabilityID string) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = stream.Close()
		return
	}
	ps := &packetStream{stream: stream, sessionID: sessionID, telemetry: telemetry, nodes: append([]uint32(nil), nodes...)}
	if telemetry {
		ps.hist = sessiontelemetry.NewHistogram()
		if l.node.cfg.Telemetry != nil {
			ps.telemetryRecorder = l.node.cfg.Telemetry
			start := createdAt
			if start == 0 {
				start = l.node.nowTime().Unix()
			}
			capID := capabilityID
			if capID == "" {
				capID = l.capability
			}
			ps.telemetryRecorder.Begin(sessiontelemetry.Record{
				SessionID:     sessionID,
				NodeID:        l.node.cfg.SelfNodeID,
				Direction:     sessiontelemetry.DirectionIn,
				GatewayNodeID: gatewayNode,
				TargetNodeID:  l.node.cfg.SelfNodeID,
				Protocol:      types.NetworkUDP,
				CapabilityID:  capID,
				Port:          l.port,
				Remote:        remote,
				Start:         start,
				Nodes:         append([]uint32(nil), nodes...),
			})
		}
	}
	l.streams[remote] = ps
	l.mu.Unlock()
	ps.touchIdle()
	go l.readPacketStream(remote, ps)
}

func (l *packetListener) readPacketStream(remote string, ps *packetStream) {
	defer func() {
		ps.idleMu.Lock()
		if ps.idle != nil {
			ps.idle.Stop()
		}
		ps.idleMu.Unlock()
		if ps.telemetryRecorder != nil {
			ps.telemetryRecorder.Finish(ps.SessionID(), sessiontelemetry.DirectionIn, l.node.nowTime().Unix(), nil, 0, 0)
		}
		_ = ps.stream.Close()
		l.mu.Lock()
		delete(l.streams, remote)
		l.mu.Unlock()
		if ps.telemetry {
			l.node.reportTelemetry(ps.SessionID(), ps.nodes, ps.hist)
		}
	}()
	for {
		f, err := tunnel.ReadFrame(ps.stream)
		if err != nil {
			return
		}
		if f.Type != tunnel.TypeDatagram {
			continue
		}
		ps.touchIdle()
		if ps.telemetry && f.Stream != 0 {
			ms := float64(l.node.nowTime().UnixMilli() - int64(f.Stream))
			if ms >= 0 {
				ps.hist.Add(ms)
				if ps.telemetryRecorder != nil {
					ps.telemetryRecorder.AddLatency(ps.SessionID(), sessiontelemetry.DirectionIn, ms)
				}
			}
		}
		if ps.telemetryRecorder != nil {
			ps.telemetryRecorder.AddTraffic(ps.SessionID(), sessiontelemetry.DirectionIn, 1, uint64(len(f.Payload)))
		}
		select {
		case l.packets <- packet{data: append([]byte(nil), f.Payload...), remote: stringAddr(remote)}:
		case <-l.done:
			return
		}
	}
}

// SessionID returns the transport session id for a remote UDP sender.
func (l *packetListener) SessionID(remote net.Addr) (uint64, bool) {
	if remote == nil {
		return 0, false
	}
	l.mu.Lock()
	ps := l.streams[remote.String()]
	l.mu.Unlock()
	if ps == nil {
		return 0, false
	}
	return ps.SessionID(), true
}

// SetSessionID lets the application replace the provisional session id for
// this remote sender with a business id.
func (l *packetListener) SetSessionID(remote net.Addr, id uint64) error {
	if remote == nil || id == 0 {
		return fmt.Errorf("invalid remote or session id")
	}
	l.mu.Lock()
	ps := l.streams[remote.String()]
	l.mu.Unlock()
	if ps == nil {
		return fmt.Errorf("unknown remote %s", remote)
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	old := ps.sessionID
	if old == id {
		return nil
	}
	if ps.telemetry && l.node.cfg.Telemetry != nil {
		if err := l.node.cfg.Telemetry.Rename(old, id); err != nil {
			return err
		}
	}
	ps.sessionID = id
	return nil
}
