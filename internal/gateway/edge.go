package gateway

import (
	"context"
	"net"
	"sort"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/trafficstats"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// edgeLink 是 embed/网关 到某个代理的一条常驻 QUIC 链路。
// 与按需的 TCP 入口连接不同，它通过反向流把流量从代理送回本节点。
type edgeLink struct {
	addr string
	id   uint32
	link transport.Multiplexed
	rtt  time.Duration
}

// edgeConn 把 QUIC 流适配成 net.Conn，供现有的投递与会话代码复用。
type edgeConn struct {
	stream transport.Stream
}

type edgeAddr string

// Network 实现 net.Addr。
func (a edgeAddr) Network() string { return "cloudnet-edge" }

// String 实现 net.Addr。
func (a edgeAddr) String() string { return string(a) }

// Read 从底层流读取数据。
func (c *edgeConn) Read(p []byte) (int, error) { return c.stream.Read(p) }

// Write 向底层流写入数据。
func (c *edgeConn) Write(p []byte) (int, error) { return c.stream.Write(p) }

// Close 关闭底层流。
func (c *edgeConn) Close() error { return c.stream.Close() }

// LocalAddr 返回逻辑本地地址。
func (c *edgeConn) LocalAddr() net.Addr { return edgeAddr("edge-local") }

// RemoteAddr 返回逻辑远端地址。
func (c *edgeConn) RemoteAddr() net.Addr { return edgeAddr("edge-remote") }

type deadlineStream interface {
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

// SetDeadline 同时设置读写超时。
func (c *edgeConn) SetDeadline(t time.Time) error {
	if d, ok := c.stream.(deadlineStream); ok {
		if err := d.SetReadDeadline(t); err != nil {
			return err
		}
		return d.SetWriteDeadline(t)
	}
	return nil
}

// SetReadDeadline 设置读超时。
func (c *edgeConn) SetReadDeadline(t time.Time) error {
	if d, ok := c.stream.(deadlineStream); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}

// SetWriteDeadline 设置写超时。
func (c *edgeConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.stream.(deadlineStream); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}

// AddProxyTarget 增加一个代理地址及其预期节点 ID。
// 已知 ID 时，只有对端在 HelloAck 中返回相同 ID 才建立链路。
func (e *Engine) AddProxyTarget(addr string, id uint32) {
	if addr == "" {
		return
	}
	e.edgeMu.Lock()
	if old, ok := e.edgeTarget[addr]; !ok || old == 0 || id != 0 {
		e.edgeTarget[addr] = id
	}
	e.edgeMu.Unlock()
}

// ProxyLinkCount 返回当前已建立的 EdgeLink 数量。
func (e *Engine) ProxyLinkCount() int {
	e.edgeMu.Lock()
	defer e.edgeMu.Unlock()
	return len(e.edges)
}

// AttachEdge 接管一条已经完成 Hello 的 EdgeLink。embed 网关复用
// SDK 与 proxy 之间的那条链路，避免同一节点创建第二条链路。
func (e *Engine) AttachEdge(ctx context.Context, addr string, id uint32, link transport.Multiplexed) {
	if link == nil {
		return
	}
	select {
	case <-e.started:
	case <-ctx.Done():
		return
	}
	el := &edgeLink{addr: addr, id: id, link: link}
	e.edgeMu.Lock()
	if old, ok := e.edges[addr]; ok && old.link != link {
		_ = old.link.Close()
	}
	e.edges[addr] = el
	e.edgeMu.Unlock()
	go e.acceptEdgeStreams(ctx, el)
}

// runEdges 维护 网关到所有代理的常驻链路。
func (e *Engine) runEdges(ctx context.Context) {
	if e.cfg.NodeID == 0 || e.cfg.TLSClient == nil {
		return
	}
	if e.probeInt == nil {
		e.probeInt = probe.NewInterval(e.cfg.ProbeInterval)
	}
	e.connectMissingEdges(ctx)
	timer := time.NewTimer(e.probeInt.Duration())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.probeInt.Wake():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(e.probeInt.Duration())
		case <-timer.C:
			e.connectMissingEdges(ctx)
			e.probeEdges(ctx)
			timer.Reset(e.probeInt.Duration())
		}
	}
}

// probeEdges 用 PING/PONG 更新每条 EdgeLink 的 RTT；这是控制流量，
// 不创建业务会话，也不占用 UDP/可靠会话表。
func (e *Engine) probeEdges(ctx context.Context) {
	for _, el := range e.edgeSnapshot() {
		go func(el *edgeLink) {
			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			stream, err := el.link.Open(pctx)
			if err != nil {
				e.observeEdge(el.id, 0, 1)
				e.dropEdge(el)
				return
			}
			start := time.Now()
			if err := tunnel.WriteFrame(stream, tunnel.Frame{
				Type:    tunnel.TypePing,
				SrcNode: e.cfg.NodeID,
				DstNode: el.id,
			}); err != nil {
				_ = stream.Close()
				e.observeEdge(el.id, 0, 1)
				return
			}
			f, err := tunnel.ReadFrame(stream)
			_ = stream.Close()
			if err != nil || f.Type != tunnel.TypePong {
				e.observeEdge(el.id, 0, 1)
				return
			}
			rtt := time.Since(start)
			e.observeEdge(el.id, float64(rtt.Microseconds())/1000.0, 0)
			e.edgeMu.Lock()
			if current := e.edges[el.addr]; current == el {
				el.rtt = rtt
			}
			e.edgeMu.Unlock()
		}(el)
	}
}

// observeEdge 记录本节点到目标节点的有向链路测量。
// 反向边由目标节点自己的探测器维护，本节点不代写。
func (e *Engine) observeEdge(peer uint32, rttMs, loss float64) {
	if e.cfg.Matrix != nil {
		e.cfg.Matrix.Observe(e.cfg.NodeID, peer, rttMs, loss)
	}
}

func (e *Engine) connectMissingEdges(ctx context.Context) {
	e.edgeMu.Lock()
	targets := make(map[string]uint32, len(e.edgeTarget))
	for addr, id := range e.edgeTarget {
		if _, ok := e.edges[addr]; ok {
			continue
		}
		if _, ok := e.pending[addr]; ok {
			continue
		}
		e.pending[addr] = struct{}{}
		targets[addr] = id
	}
	e.edgeMu.Unlock()
	for addr, id := range targets {
		go e.connectEdge(ctx, addr, id)
	}
}

func (e *Engine) connectEdge(ctx context.Context, addr string, expect uint32) {
	defer func() {
		e.edgeMu.Lock()
		delete(e.pending, addr)
		e.edgeMu.Unlock()
	}()
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	start := time.Now()
	link, err := transport.Dial(dctx, addr, e.cfg.TLSClient)
	if err != nil {
		return
	}
	stream, err := link.Open(dctx)
	if err != nil {
		_ = link.Close()
		return
	}
	hello := tunnel.Frame{
		Type:    tunnel.TypeHello,
		SrcNode: e.cfg.NodeID,
		Payload: []byte(types.NodeTypeEmbed),
	}
	if err := tunnel.WriteFrame(stream, hello); err != nil {
		_ = stream.Close()
		_ = link.Close()
		return
	}
	ack, err := tunnel.ReadFrame(stream)
	_ = stream.Close()
	if err != nil || ack.Type != tunnel.TypeHelloAck || ack.SrcNode == 0 {
		_ = link.Close()
		return
	}
	if expect != 0 && ack.SrcNode != expect {
		_ = link.Close()
		return
	}
	el := &edgeLink{
		addr: addr,
		id:   ack.SrcNode,
		link: link,
		rtt:  time.Since(start),
	}
	e.edgeMu.Lock()
	if _, exists := e.edges[addr]; exists {
		e.edgeMu.Unlock()
		_ = link.Close()
		return
	}
	e.edges[addr] = el
	e.edgeMu.Unlock()
	go e.acceptEdgeStreams(ctx, el)
}

func (e *Engine) dropEdge(el *edgeLink) {
	if el == nil {
		return
	}
	addr := el.addr
	e.edgeMu.Lock()
	current := e.edges[addr]
	if current != el {
		e.edgeMu.Unlock()
		return
	}
	delete(e.edges, addr)
	e.edgeMu.Unlock()
	_ = el.link.Close()
}

func (e *Engine) acceptEdgeStreams(ctx context.Context, el *edgeLink) {
	defer e.dropEdge(el)
	for {
		stream, err := el.link.AcceptStream(ctx)
		if err != nil {
			return
		}
		go e.handleEdgeStream(ctx, el, stream)
	}
}

func (e *Engine) handleEdgeStream(ctx context.Context, el *edgeLink, stream transport.Stream) {
	_ = ctx
	f, err := tunnel.ReadFrame(stream)
	if err != nil {
		_ = stream.Close()
		return
	}
	switch f.Type {
	case tunnel.TypeNodeNotice:
		if f.DstNode == 0 || f.DstNode == e.cfg.NodeID {
			if e.cfg.OnNodeNotice != nil {
				e.cfg.OnNodeNotice()
			}
		}
		_ = stream.Close()
	case tunnel.TypePing:
		if f.DstNode == 0 || f.DstNode == e.cfg.NodeID {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{
				Type:    tunnel.TypePong,
				SrcNode: e.cfg.NodeID,
				Session: f.Session,
			})
		}
		_ = stream.Close()
	case tunnel.TypeControl:
		defer stream.Close()
		e.handleControl(stream, f, el.id)
	case tunnel.TypeOpen:
		if f.DstNode != e.cfg.NodeID {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{
				Type:    tunnel.TypeRst,
				Session: f.Session,
			})
			_ = stream.Close()
			return
		}
		if f.Flags&tunnel.FlagNodeCall != 0 {
			if e.cfg.NodeCallHandler != nil {
				e.cfg.NodeCallHandler(stream, f)
				return
			}
			_ = stream.Close()
			return
		}
		if f.Flags&tunnel.FlagIngress != 0 && e.cfg.IngressHandler != nil {
			e.cfg.IngressHandler(stream, f)
			return
		}
		defer stream.Close()
		e.deliverFrame(&edgeConn{stream: stream}, f)
	default:
		_ = stream.Close()
	}
}

// edgeSnapshot 返回按 RTT 排序的链路快照，供探测定时刷新。
func (e *Engine) edgeSnapshot() []*edgeLink {
	e.edgeMu.Lock()
	out := make([]*edgeLink, 0, len(e.edges))
	for _, el := range e.edges {
		out = append(out, el)
	}
	e.edgeMu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].rtt < out[j].rtt })
	return out
}

// edgeCount 供测试断言。
func (e *Engine) edgeCount() int { return e.ProxyLinkCount() }

var _ net.Conn = (*edgeConn)(nil)

// handleControl 处理 embed 发来的 LISTEN/RENEW/RELEASE。
// 响应沿用 TypeControl，Session 与请求一致，便于 embed 匹配。
func (e *Engine) handleControl(stream transport.Stream, f tunnel.Frame, peer uint32) {
	var req tunnel.ControlRequest
	if err := tunnel.DecodeControl(f.Payload, &req); err != nil {
		e.writeControl(stream, f, tunnel.ControlResponse{
			Version: 1,
			OK:      false,
			Code:    tunnel.ControlErrInvalidRequest,
			Error:   "invalid control payload",
		})
		return
	}
	resp := tunnel.ControlResponse{Version: 1, RequestID: req.RequestID}
	if e.Draining() && (req.Op == tunnel.ControlListen || req.Op == tunnel.ControlConnect) {
		resp = tunnel.ControlResponse{Version: 1, RequestID: req.RequestID,
			Code: tunnel.ControlErrDraining, Error: "gateway is draining"}
		e.writeControl(stream, f, resp)
		return
	}
	switch req.Op {
	case tunnel.ControlListen:
		resp = e.leases.Listen(f.SrcNode, req)
		resp.RequestID = req.RequestID
	case tunnel.ControlRenew:
		resp = e.leases.Renew(f.SrcNode, req.LeaseID)
		resp.RequestID = req.RequestID
	case tunnel.ControlRelease:
		resp = e.leases.Release(f.SrcNode, req.LeaseID)
		resp.RequestID = req.RequestID
	case tunnel.ControlConnect:
		var conn net.Conn
		var packet bool
		resp, conn, packet = e.leases.Connect(f.SrcNode, req)
		resp.RequestID = req.RequestID
		if resp.OK && conn != nil {
			e.writeControl(stream, f, resp)
			var session *sessionstats.Session
			if e.cfg.SessionStats != nil {
				session = e.cfg.SessionStats.Start(req.CreatedAt)
				defer session.Close()
			}
			if packet {
				serveDatagramStream(stream, conn, session)
			} else if e.cfg.Traffic == nil && session == nil {
				bridge(stream, conn)
			} else {
				bridgeStats(stream, conn,
					func(n int) {
						if e.cfg.Traffic != nil {
							e.cfg.Traffic.Add(trafficstats.DirOut, e.cfg.NodeID, peer, 1, uint64(n))
						}
						if session != nil {
							session.AddExternal(1, uint64(n))
						}
					},
					func(n int) {
						if e.cfg.Traffic != nil {
							e.cfg.Traffic.Add(trafficstats.DirIn, peer, e.cfg.NodeID, 1, uint64(n))
						}
						if session != nil {
							session.AddSelf(1, uint64(n))
						}
					})
			}
			return
		}
	case tunnel.ControlTelemetry:
		if req.Report == nil {
			resp = controlFailure(tunnel.ControlErrInvalidRequest, "missing telemetry report")
			break
		}
		if e.cfg.TelemetryHandler != nil {
			e.cfg.TelemetryHandler(req.Report)
		}
		resp.OK = true
	default:
		resp = controlFailure(tunnel.ControlErrInvalidRequest, "unknown control operation")
	}
	e.writeControl(stream, f, resp)
}

func (e *Engine) writeControl(stream transport.Stream, req tunnel.Frame, resp tunnel.ControlResponse) {
	b, err := tunnel.EncodeControl(resp)
	if err != nil {
		return
	}
	_ = tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeControl,
		SrcNode: e.cfg.NodeID,
		DstNode: req.SrcNode,
		Session: req.Session,
		Payload: b,
	})
}
