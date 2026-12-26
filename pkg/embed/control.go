package embed

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
	"github.com/danielrqzeng/cloudnet/internal/sessionwire"
	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// listener 是 embed 侧的一个外部入口租约。
type listener struct {
	node       *Node
	id         string
	capability string
	protocol   string
	port       uint16
	renewAfter time.Duration

	mu     sync.Mutex
	closed bool
	done   chan struct{}
	accept chan net.Conn
}

// SessionConn is implemented by TCP ingress connections returned by Accept.
// The application may read SessionID and assign a business ID (for example a
// Call-ID mapping) before the session is closed.
type SessionConn interface {
	net.Conn
	SessionID() uint64
	SetSessionID(uint64) error
}

// PacketSessionConn is implemented by UDP ingress listeners. Remote is the
// address passed to ReadFrom or WriteTo.
type PacketSessionConn interface {
	net.PacketConn
	SessionID(remote net.Addr) (uint64, bool)
	SetSessionID(remote net.Addr, id uint64) error
}

// Listen 要求 网关按 capabilityID 绑定端口，并返回 embed 侧监听器。
// 外部连接由网关接受后，经 FlagIngress 流送到这里。
func (n *Node) Listen(ctx context.Context, capabilityID string, port uint16) (net.Listener, error) {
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
		Port:         port,
	})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("listen %s: %s: %s", capabilityID, resp.Code, resp.Error)
	}
	renewAfter := time.Duration(resp.RenewAfter) * time.Second
	if renewAfter <= 0 {
		renewAfter = 20 * time.Second
	}
	l := &listener{
		node:       n,
		id:         resp.LeaseID,
		capability: capabilityID,
		port:       resp.Port,
		renewAfter: renewAfter,
		done:       make(chan struct{}),
		accept:     make(chan net.Conn, 128),
	}
	n.mu.Lock()
	n.listeners[resp.LeaseID] = l
	n.mu.Unlock()
	go l.renewLoop()
	return l, nil
}

// Accept 等待网关送来的一条外部连接。
func (l *listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.accept:
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close 释放租约；已经接受的外部连接不受影响。
func (l *listener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	close(l.done)
	l.mu.Unlock()
	l.node.mu.Lock()
	delete(l.node.listeners, l.id)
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

// Addr 返回监听端口；host 由网关决定，embed 侧不重复解析。
func (l *listener) Addr() net.Addr { return &listenAddr{port: l.port} }

func (l *listener) renewLoop() {
	ticker := time.NewTicker(l.renewAfter)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := l.node.ensureLink(ctx); err != nil {
				cancel()
				failures++
				if failures >= 3 {
					_ = l.Close()
					return
				}
				continue
			}
			resp, err := l.node.control(ctx, tunnel.ControlRequest{
				Version:   1,
				Op:        tunnel.ControlRenew,
				RequestID: requestID(),
				LeaseID:   l.id,
			})
			cancel()
			if err == nil && resp.OK {
				failures = 0
				continue
			}
			failures++
			// lease 已经不存在时没有重试意义；链路瞬断则保留 listener，
			// 下一轮 ensureLink 会重建 EdgeLink 并继续续租。
			if failures >= 3 || resp.Code == "lease_not_found" {
				_ = l.Close()
				return
			}
		}
	}
}

// ensureLink 建立 embed 到 proxy 的常驻 QUIC 链路，并注册为 embed 节点。
func (n *Node) ensureLink(ctx context.Context) error {
	n.connectMu.Lock()
	defer n.connectMu.Unlock()
	n.mu.Lock()
	if n.closing {
		n.mu.Unlock()
		return net.ErrClosed
	}
	if n.link != nil {
		n.mu.Unlock()
		return nil
	}
	tlsConf := n.cfg.TLSClient
	n.mu.Unlock()
	if tlsConf == nil {
		return fmt.Errorf("embed Listen requires TLSClient")
	}
	if n.cfg.ProxyTransport != "" && n.cfg.ProxyTransport != types.TransportQUIC &&
		n.cfg.ProxyTransport != types.TransportTCP && n.cfg.ProxyTransport != types.TransportWS {
		return fmt.Errorf("unsupported embed proxy transport %q", n.cfg.ProxyTransport)
	}
	endpoints := n.proxyLinkEndpoints(ctx)
	if len(endpoints) == 0 {
		return fmt.Errorf("embed edge link: no proxy candidate available")
	}
	var (
		link    transport.Multiplexed
		ack     tunnel.Frame
		addr    string
		lastErr error
	)
	for _, ep := range endpoints {
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		candidate, err := dialEmbedProxy(dctx, ep, tlsConf)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		stream, err := candidate.Open(dctx)
		if err != nil {
			cancel()
			_ = candidate.Close()
			lastErr = err
			continue
		}
		if err := tunnel.WriteFrame(stream, tunnel.Frame{
			Type:    tunnel.TypeHello,
			SrcNode: n.cfg.SelfNodeID,
			Payload: []byte(types.NodeTypeEmbed),
		}); err != nil {
			_ = stream.Close()
			cancel()
			_ = candidate.Close()
			lastErr = err
			continue
		}
		got, err := tunnel.ReadFrame(stream)
		_ = stream.Close()
		cancel()
		if err != nil {
			_ = candidate.Close()
			lastErr = err
			continue
		}
		if got.Type != tunnel.TypeHelloAck || got.SrcNode == 0 {
			_ = candidate.Close()
			lastErr = fmt.Errorf("embed hello: unexpected reply type %d from node %d", got.Type, got.SrcNode)
			continue
		}
		link, ack, addr = candidate, got, ep.Addr
		break
	}
	if link == nil {
		if lastErr == nil {
			lastErr = fmt.Errorf("no proxy candidate reachable")
		}
		return fmt.Errorf("embed edge link: %w", lastErr)
	}
	n.mu.Lock()
	if n.closing {
		n.mu.Unlock()
		_ = link.Close()
		return net.ErrClosed
	}
	if n.link != nil {
		n.mu.Unlock()
		_ = link.Close()
		return nil
	}
	linkCtx, linkCancel := context.WithCancel(n.runCtx)
	n.link = link
	n.proxyID = ack.SrcNode
	n.linkCancel = linkCancel
	if n.cfg.SelfNodeID != 0 {
		n.runWG.Add(1)
	}
	n.mu.Unlock()
	if n.gatewayEnabled() {
		n.attachGateway(link, ack.SrcNode, addr)
	} else {
		go n.acceptLoop(link, linkCancel)
	}
	// embed 也是拓扑节点：在本条已建立的链路上探测 proxy。探测只是
	// 在链路上开逻辑流，不需要 proxy 反向连接 embed；reporter 是 Node
	// 级单例，断链重连不会重复创建租约。
	if n.cfg.SelfNodeID != 0 {
		go func() {
			defer n.runWG.Done()
			probe.NewDynamic(link, n.cfg.SelfNodeID, ack.SrcNode, n.matrix, n.probeInt).Run(linkCtx)
		}()
	}
	return nil
}

// clearLink 清理当前的 EdgeLink 并取消该链路上的探测。只有仍然
// 指向该链路的调用者才能真正断开，避免旧协程误清新链路。
func (n *Node) clearLink(link transport.Multiplexed) {
	n.mu.Lock()
	if n.link != link {
		n.mu.Unlock()
		return
	}
	n.link = nil
	n.proxyID = 0
	cancel := n.linkCancel
	n.linkCancel = nil
	n.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	_ = link.Close()
}

func (n *Node) acceptLoop(link transport.Multiplexed, cancel context.CancelFunc) {
	for {
		stream, err := link.AcceptStream(context.Background())
		if err != nil {
			if cancel != nil {
				cancel()
			}
			n.clearLink(link)
			return
		}
		go n.dispatch(stream)
	}
}

func (n *Node) dispatch(stream transport.Stream) {
	f, err := tunnel.ReadFrame(stream)
	if err != nil {
		_ = stream.Close()
		return
	}
	n.dispatchFrame(stream, f)
}

// dispatchFrame 处理一条已经被读出的入站流帧。网关接管
// EdgeLink 时会直接调用它，避免在同一链路上再启动一轮 AcceptStream。
func (n *Node) dispatchFrame(stream transport.Stream, f tunnel.Frame) {
	if f.Type == tunnel.TypeNodeNotice {
		if (f.DstNode == 0 || f.DstNode == n.cfg.SelfNodeID) && n.controlClient != nil {
			n.controlClient.Notify()
		}
		_ = stream.Close()
		return
	}
	// proxy 也会在 embed 发起的同一条链路上反向探测；这里回 Pong，
	// 不要求 embed 额外监听端口，也不新建连接。
	if f.Type == tunnel.TypePing {
		_ = tunnel.WriteFrame(stream, tunnel.Frame{
			Type:    tunnel.TypePong,
			Session: f.Session,
			Payload: f.Payload,
		})
		_ = stream.Close()
		return
	}
	if f.Type == tunnel.TypeOpen && f.Flags&tunnel.FlagNodeCall != 0 {
		if f.DstNode != n.cfg.SelfNodeID {
			_ = stream.Close()
			return
		}
		n.handleNodeCall(stream, f)
		return
	}
	if f.Type != tunnel.TypeOpen || f.Flags&tunnel.FlagIngress == 0 {
		_ = stream.Close()
		return
	}
	var meta tunnel.IngressMeta
	if err := tunnel.DecodeControl(f.Payload, &meta); err != nil {
		_ = stream.Close()
		return
	}
	if meta.Protocol == types.NetworkUDP {
		n.mu.Lock()
		pl := n.packets[meta.LeaseID]
		n.mu.Unlock()
		if pl == nil {
			_ = stream.Close()
			return
		}
		pl.addPacketStream(meta.Remote, stream, f.Session, meta.Telemetry || n.cfg.Telemetry != nil, frameRouteNodes(f), f.SrcNode, meta.CreatedAt, meta.CapabilityID)
		return
	}
	n.mu.Lock()
	l := n.listeners[meta.LeaseID]
	n.mu.Unlock()
	if l == nil {
		_ = stream.Close()
		return
	}
	conn := &ingressConn{stream: stream, remote: meta.Remote, node: n, sessionID: f.Session}
	if (meta.Telemetry || n.cfg.Telemetry != nil) && meta.Protocol != types.NetworkUDP {
		hist := sessiontelemetry.NewHistogram()
		cc := sessionwire.New(stream, n.nowTime, func(sent int64, _ int) {
			ms := float64(n.nowTime().UnixNano()-sent) / 1e6
			hist.Add(ms)
			if n.cfg.Telemetry != nil {
				n.cfg.Telemetry.AddLatency(conn.SessionID(), sessiontelemetry.DirectionIn, ms)
			}
		})
		report := func() { n.reportTelemetry(conn.SessionID(), frameRouteNodes(f), hist) }
		conn = &ingressConn{stream: cc, remote: meta.Remote, node: n, sessionID: f.Session, onClose: report}
		if n.cfg.Telemetry != nil {
			start := meta.CreatedAt
			if start == 0 {
				start = n.nowTime().Unix()
			}
			sessionID := f.Session
			n.cfg.Telemetry.Begin(sessiontelemetry.Record{
				SessionID:     sessionID,
				NodeID:        n.cfg.SelfNodeID,
				Direction:     sessiontelemetry.DirectionIn,
				GatewayNodeID: f.SrcNode,
				TargetNodeID:  n.cfg.SelfNodeID,
				Protocol:      meta.Protocol,
				CapabilityID:  l.capability,
				Port:          l.port,
				Remote:        meta.Remote,
				Start:         start,
				Nodes:         frameRouteNodes(f),
			})
			conn.telemetry = n.cfg.Telemetry
			conn.onClose = func() {
				n.cfg.Telemetry.Finish(conn.SessionID(), sessiontelemetry.DirectionIn, n.nowTime().Unix(), nil, 0, 0)
				report()
			}
		}
	}
	select {
	case l.accept <- conn:
	case <-l.done:
		_ = conn.Close()
	default:
		_ = conn.Close()
	}
}

// reportTelemetry sends a target-side measurement to the gateway gateway.
// The gateway owns the durable detail record; the target contributes the
// latency bucket counts and the observed node path.
func (n *Node) reportTelemetry(sessionID uint64, nodes []uint32, hist sessiontelemetry.Histogram) {
	if sessionID == 0 {
		return
	}
	counts := append([]uint64(nil), hist.Counts...)
	if n.cfg.GatewayNodeID == n.cfg.SelfNodeID && n.cfg.Telemetry != nil {
		n.handleTelemetryReport(&tunnel.TelemetryReport{
			SessionID:       sessionID,
			Nodes:           append([]uint32(nil), nodes...),
			ExternalLatency: counts,
		})
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = n.control(ctx, tunnel.ControlRequest{
			Version: 1, Op: tunnel.ControlTelemetry, RequestID: requestID(),
			Report: &tunnel.TelemetryReport{
				SessionID:       sessionID,
				Nodes:           append([]uint32(nil), nodes...),
				ExternalLatency: counts,
			},
		})
	}()
}

// control 在 EdgeLink 上打开一条控制流并等待网关响应。
func (n *Node) control(ctx context.Context, req tunnel.ControlRequest) (tunnel.ControlResponse, error) {
	n.mu.Lock()
	link := n.link
	n.mu.Unlock()
	if link == nil {
		return tunnel.ControlResponse{}, fmt.Errorf("embed edge link is not connected")
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stream, err := link.Open(cctx)
	if err != nil {
		n.clearLink(link)
		return tunnel.ControlResponse{}, err
	}
	defer stream.Close()
	// tunnel.ReadFrame cannot observe a context deadline by itself. If the
	// gateway (or a proxy on the way to it) stops answering, close the stream
	// when the call times out so the lease renewal loop cannot block forever.
	stopClose := context.AfterFunc(cctx, func() { _ = stream.Close() })
	defer stopClose()
	payload, err := tunnel.EncodeControl(req)
	if err != nil {
		return tunnel.ControlResponse{}, err
	}
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeControl,
		SrcNode: n.cfg.SelfNodeID,
		DstNode: n.cfg.GatewayNodeID,
		Flags:   tunnel.FlagHopByHop,
		TTL:     topology.MaxHops,
		Session: 1,
		Payload: payload,
	}); err != nil {
		n.clearLink(link)
		return tunnel.ControlResponse{}, err
	}
	f, err := tunnel.ReadFrame(stream)
	if err != nil {
		n.clearLink(link)
		return tunnel.ControlResponse{}, err
	}
	if f.Type != tunnel.TypeControl {
		return tunnel.ControlResponse{}, fmt.Errorf("unexpected control response type %d", f.Type)
	}
	var resp tunnel.ControlResponse
	if err := tunnel.DecodeControl(f.Payload, &resp); err != nil {
		return tunnel.ControlResponse{}, err
	}
	return resp, nil
}

type listenAddr struct{ port uint16 }

func (a *listenAddr) Network() string { return "cloudnet-ingress" }
func (a *listenAddr) String() string  { return "0.0.0.0:" + strconv.Itoa(int(a.port)) }

type ingressConn struct {
	stream    transport.Stream
	remote    string
	onClose   func()
	node      *Node
	sessionID uint64
	telemetry *sessiontelemetry.Recorder
	mu        sync.Mutex
	closeOnce sync.Once
}

func (c *ingressConn) Read(p []byte) (int, error) {
	n, err := c.stream.Read(p)
	if n > 0 && c.telemetry != nil {
		c.telemetry.AddTraffic(c.SessionID(), sessiontelemetry.DirectionIn, 1, uint64(n))
	}
	if err != nil && n == 0 && c.onClose != nil {
		c.closeOnce.Do(c.onClose)
	}
	return n, err
}
func (c *ingressConn) Write(p []byte) (int, error) { return c.stream.Write(p) }
func (c *ingressConn) SessionID() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionID
}
func (c *ingressConn) SetSessionID(id uint64) error {
	if id == 0 {
		return fmt.Errorf("session id must be non-zero")
	}
	c.mu.Lock()
	old := c.sessionID
	if old == id {
		c.mu.Unlock()
		return nil
	}
	if c.node != nil && c.node.cfg.Telemetry != nil {
		if err := c.node.cfg.Telemetry.Rename(old, id); err != nil {
			c.mu.Unlock()
			return err
		}
	}
	c.sessionID = id
	c.mu.Unlock()
	return nil
}
func (c *ingressConn) Close() error {
	if c.onClose != nil {
		c.closeOnce.Do(c.onClose)
	}
	return c.stream.Close()
}
func (c *ingressConn) LocalAddr() net.Addr  { return &listenAddr{} }
func (c *ingressConn) RemoteAddr() net.Addr { return stringAddr(c.remote) }
func (c *ingressConn) SetDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		return d.SetDeadline(t)
	}
	return nil
}
func (c *ingressConn) SetReadDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetReadDeadline(time.Time) error }); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}
func (c *ingressConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}

func frameRouteNodes(f tunnel.Frame) []uint32 {
	out := make([]uint32, 0, len(f.Path)+len(f.HopList)+2)
	add := func(id uint32) {
		if id != 0 && (len(out) == 0 || out[len(out)-1] != id) {
			out = append(out, id)
		}
	}
	add(f.SrcNode)
	if len(f.Path) > 0 {
		for _, id := range f.Path {
			add(id)
		}
	} else {
		for _, id := range f.HopList {
			add(id)
		}
	}
	add(f.DstNode)
	return out
}

type stringAddr string

func (a stringAddr) Network() string { return "tcp" }
func (a stringAddr) String() string  { return string(a) }

func requestID() string { return strconv.FormatInt(time.Now().UnixNano(), 36) }

func (n *Node) nowTime() time.Time {
	if n.cfg.Now != nil {
		return n.cfg.Now()
	}
	return time.Now()
}

// DialVia 通过 网关的出口能力连接 embed 指定目标（TCP/HTTP）。
func (n *Node) DialVia(ctx context.Context, capabilityID, target string, sourcePort uint16) (net.Conn, error) {
	return n.dialVia(ctx, capabilityID, target, sourcePort, types.TransportTCP)
}

// DialPacketVia 通过网关的 UDP 出口能力连接固定目标。
// 返回的 net.Conn 每次 Read/Write 对应一个 UDP 数据报。
func (n *Node) DialPacketVia(ctx context.Context, capabilityID, target string, sourcePort uint16) (net.Conn, error) {
	return n.dialVia(ctx, capabilityID, target, sourcePort, types.NetworkUDP)
}

func (n *Node) dialVia(ctx context.Context, capabilityID, target string, sourcePort uint16, protocol string) (net.Conn, error) {
	if n.cfg.GatewayNodeID == 0 {
		return nil, fmt.Errorf("gateway node id is required")
	}
	if err := n.ensureLink(ctx); err != nil {
		return nil, err
	}
	n.mu.Lock()
	link := n.link
	n.mu.Unlock()
	if link == nil {
		return nil, fmt.Errorf("embed edge link is not connected")
	}
	stream, err := link.Open(ctx)
	if err != nil {
		return nil, err
	}
	payload, err := tunnel.EncodeControl(tunnel.ControlRequest{
		Version:      1,
		Op:           tunnel.ControlConnect,
		RequestID:    requestID(),
		CapabilityID: capabilityID,
		Protocol:     protocol,
		Target:       target,
		SourcePort:   sourcePort,
		CreatedAt:    n.nowTime().Unix(),
	})
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeControl,
		SrcNode: n.cfg.SelfNodeID,
		DstNode: n.cfg.GatewayNodeID,
		Flags:   tunnel.FlagHopByHop,
		TTL:     topology.MaxHops,
		Payload: payload,
	}); err != nil {
		_ = stream.Close()
		return nil, err
	}
	f, err := tunnel.ReadFrame(stream)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	var resp tunnel.ControlResponse
	if err := tunnel.DecodeControl(f.Payload, &resp); err != nil {
		_ = stream.Close()
		return nil, err
	}
	if !resp.OK {
		_ = stream.Close()
		return nil, fmt.Errorf("connect %s: %s: %s", capabilityID, resp.Code, resp.Error)
	}
	if protocol == types.NetworkUDP {
		return &datagramConn{stream: stream, remote: stringAddr(target)}, nil
	}
	return &controlConn{stream: stream}, nil
}

type controlConn struct {
	stream transport.Stream
}

func (c *controlConn) Read(p []byte) (int, error)  { return c.stream.Read(p) }
func (c *controlConn) Write(p []byte) (int, error) { return c.stream.Write(p) }
func (c *controlConn) Close() error                { return c.stream.Close() }
func (c *controlConn) LocalAddr() net.Addr         { return stringAddr("cloudnet-egress") }
func (c *controlConn) RemoteAddr() net.Addr        { return stringAddr("cloudnet-target") }
func (c *controlConn) SetDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		return d.SetDeadline(t)
	}
	return nil
}
func (c *controlConn) SetReadDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetReadDeadline(time.Time) error }); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}
func (c *controlConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}

// datagramConn 把 overlay 流适配成面向固定目标的 UDP 数据报连接。
type datagramConn struct {
	stream transport.Stream
	remote net.Addr
}

func (c *datagramConn) Read(p []byte) (int, error) {
	f, err := tunnel.ReadFrame(c.stream)
	if err != nil {
		return 0, err
	}
	if f.Type != tunnel.TypeDatagram {
		return 0, fmt.Errorf("unexpected datagram frame type %d", f.Type)
	}
	return copy(p, f.Payload), nil
}

func (c *datagramConn) Write(p []byte) (int, error) {
	payload := append([]byte(nil), p...)
	if err := tunnel.WriteFrame(c.stream, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: payload}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *datagramConn) Close() error         { return c.stream.Close() }
func (c *datagramConn) LocalAddr() net.Addr  { return stringAddr("cloudnet-egress-udp") }
func (c *datagramConn) RemoteAddr() net.Addr { return c.remote }
func (c *datagramConn) SetDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		return d.SetDeadline(t)
	}
	return nil
}
func (c *datagramConn) SetReadDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetReadDeadline(time.Time) error }); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}
func (c *datagramConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}
