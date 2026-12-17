package embed

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/probe"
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

// Listen 要求 endpoint 按 capabilityID 绑定端口，并返回 embed 侧监听器。
// 外部连接由 endpoint 接受后，经 FlagIngress 流送到这里。
func (n *Node) Listen(ctx context.Context, capabilityID string, port uint16) (net.Listener, error) {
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

// Accept 等待 endpoint 送来的一条外部连接。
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

// Addr 返回监听端口；host 由 endpoint 决定，embed 侧不重复解析。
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
	n.mu.Lock()
	if n.closing {
		n.mu.Unlock()
		return net.ErrClosed
	}
	if n.link != nil {
		n.mu.Unlock()
		return nil
	}
	addr := n.cfg.ProxyIngress
	tlsConf := n.cfg.TLSClient
	n.mu.Unlock()
	if tlsConf == nil {
		return fmt.Errorf("embed Listen requires TLSClient")
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var link transport.Multiplexed
	var err error
	switch n.cfg.ProxyTransport {
	case "", types.TransportQUIC:
		link, err = transport.Dial(dctx, addr, tlsConf)
	case types.TransportTCP:
		link, err = transport.DialMuxTCP(dctx, addr, tlsConf)
	case types.TransportWS:
		link, err = transport.DialMuxWS(dctx, addr, tlsConf)
	default:
		return fmt.Errorf("unsupported embed proxy transport %q", n.cfg.ProxyTransport)
	}
	if err != nil {
		return fmt.Errorf("embed edge link: %w", err)
	}
	stream, err := link.Open(dctx)
	if err != nil {
		_ = link.Close()
		return err
	}
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeHello,
		SrcNode: n.cfg.SelfNodeID,
		Payload: []byte(types.NodeTypeEmbed),
	}); err != nil {
		_ = stream.Close()
		_ = link.Close()
		return err
	}
	ack, err := tunnel.ReadFrame(stream)
	_ = stream.Close()
	if err != nil || ack.Type != tunnel.TypeHelloAck || ack.SrcNode == 0 {
		_ = link.Close()
		return fmt.Errorf("embed hello: %w", err)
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
	go n.acceptLoop(link, linkCancel)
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

func (n *Node) acceptLoop(link transport.Multiplexed, cancel context.CancelFunc) {
	for {
		stream, err := link.AcceptStream(context.Background())
		if err != nil {
			if cancel != nil {
				cancel()
			}
			n.mu.Lock()
			if n.link == link {
				n.link = nil
				n.linkCancel = nil
			}
			n.mu.Unlock()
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
		pl.addPacketStream(meta.Remote, stream)
		return
	}
	n.mu.Lock()
	l := n.listeners[meta.LeaseID]
	n.mu.Unlock()
	if l == nil {
		_ = stream.Close()
		return
	}
	conn := &ingressConn{stream: stream, remote: meta.Remote}
	select {
	case l.accept <- conn:
	case <-l.done:
		_ = conn.Close()
	default:
		_ = conn.Close()
	}
}

// control 在 EdgeLink 上打开一条控制流并等待 endpoint 响应。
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
		return tunnel.ControlResponse{}, err
	}
	defer stream.Close()
	payload, err := tunnel.EncodeControl(req)
	if err != nil {
		return tunnel.ControlResponse{}, err
	}
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeControl,
		SrcNode: n.cfg.SelfNodeID,
		DstNode: n.cfg.EndpointNodeID,
		Flags:   tunnel.FlagHopByHop,
		TTL:     topology.MaxHops,
		Session: 1,
		Payload: payload,
	}); err != nil {
		return tunnel.ControlResponse{}, err
	}
	f, err := tunnel.ReadFrame(stream)
	if err != nil {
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
	stream transport.Stream
	remote string
}

func (c *ingressConn) Read(p []byte) (int, error)  { return c.stream.Read(p) }
func (c *ingressConn) Write(p []byte) (int, error) { return c.stream.Write(p) }
func (c *ingressConn) Close() error                { return c.stream.Close() }
func (c *ingressConn) LocalAddr() net.Addr         { return &listenAddr{} }
func (c *ingressConn) RemoteAddr() net.Addr        { return stringAddr(c.remote) }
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

// DialVia 通过 endpoint 的出口能力连接 embed 指定目标（TCP/HTTP）。
func (n *Node) DialVia(ctx context.Context, capabilityID, target string, sourcePort uint16) (net.Conn, error) {
	return n.dialVia(ctx, capabilityID, target, sourcePort, types.TransportTCP)
}

// DialPacketVia 通过 endpoint 的 UDP 出口能力连接固定目标。
// 返回的 net.Conn 每次 Read/Write 对应一个 UDP 数据报。
func (n *Node) DialPacketVia(ctx context.Context, capabilityID, target string, sourcePort uint16) (net.Conn, error) {
	return n.dialVia(ctx, capabilityID, target, sourcePort, types.NetworkUDP)
}

func (n *Node) dialVia(ctx context.Context, capabilityID, target string, sourcePort uint16, protocol string) (net.Conn, error) {
	if n.cfg.EndpointNodeID == 0 {
		return nil, fmt.Errorf("endpoint node id is required")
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
		DstNode: n.cfg.EndpointNodeID,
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
