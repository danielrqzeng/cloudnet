package proxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// errNoRoute 表示未找到可用的下一跳。
var errNoRoute = errors.New("no route")

// Candidate 是某个对端的一个地址选项。
type Candidate struct {
	// Addr 是可拨号地址。
	Addr string
	// Scope 为 private 或 public，决定候选地址的优先顺序。
	Scope string
	// Transport 为 quic、tcp 或 ws；为空时使用代理默认值。
	Transport string
	// Cost 是本地偏好代价，值越小越优先。
	Cost float64
}

// Config 包含代理的全部启动选项。
type Config struct {
	// NodeID 是用于路由和 etcd 的数字 ID。
	NodeID uint32
	// ListenAddr 是 QUIC/TCP 监听地址。
	ListenAddr string
	// PeerAddr 是简单的两节点静态对端地址。
	PeerAddr string
	// Peers 在静态多链路模式下把节点 ID 映射到地址。
	Peers map[uint32]string
	// Graph 和 Matrix 提供拓扑与实测链路代价。
	Graph  *topology.Graph
	Matrix *matrix.Store
	// Local 记录本地测得的链路统计。
	Local *matrix.Store
	// KV 存储矩阵与路径数据。
	KV matrix.KV
	// Prefix 是 etcd 键前缀。
	Prefix string
	// ConfigStore 提供可热加载的间隔配置。
	ConfigStore *config.Store
	// SessionSink 接收会话摘要与分桶数据。
	SessionSink session.Sink
	// Clock 提供同步的墙钟时间戳。
	Clock clock.Clock
	// Paths 存储各路径的测量数据。
	Paths *matrix.PathStore
	// ProbeInterval 是链路探测间隔。
	ProbeInterval time.Duration
	// PathProbeInterval 是端到端路径探测间隔。
	PathProbeInterval time.Duration
	// WSListenAddr 是可选的 WebSocket 监听地址。
	WSListenAddr string
	// IngressAddr 是本地端点入站地址。
	IngressAddr string
	// EndpointSocket 是本地端点的 UDS。
	EndpointSocket string
	// ServerTLS 和 ClientTLS 配置 mesh 证书。
	ServerTLS *tls.Config
	ClientTLS *tls.Config
	// Passive 禁用监听，仅主动拨号对端。
	Passive bool
	// Transport 选择 quic、tcp、both、ws 或 all。
	Transport string
	// 当 Transport 为 both 时，PreferTransport 选择 quic 或 tcp。
	PreferTransport string
	// RouteTTL 是目的路由的缓存有效期。
	RouteTTL time.Duration
}

// Proxy 是数据平面。它接受本地入站流，计算源路由，
// 并逐跳转发帧。
type Proxy struct {
	cfg Config

	mu       sync.Mutex
	ln       *tunnel.Listener
	tcpLn    *tunnel.TCPListener
	wsLn     *tunnel.WSListener
	ingress  net.Listener
	peer     tunnel.Linker
	links    map[uint32]tunnel.Linker
	linkMeta map[uint32]Candidate
	pending  map[uint32]bool
	ctx      context.Context
	probeInt *probe.Interval
	pathInt  *probe.Interval
	relayed  atomic.Uint64
	clock    clock.Clock

	routeMu sync.Mutex
	routes  map[uint32]routeEntry
}

// routeEntry 是缓存的源路由及其过期时间。
type routeEntry struct {
	path    []uint32
	expires time.Time
}

// New 创建 Proxy 并填充可选配置的安全默认值。
func New(cfg Config) *Proxy {
	if cfg.Transport == "" {
		cfg.Transport = types.TransportQUIC
	}
	if cfg.Prefix == "" {
		cfg.Prefix = types.DefaultPrefix
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.System{}
	}
	if cfg.RouteTTL <= 0 {
		cfg.RouteTTL = 10 * time.Second
	}
	return &Proxy{
		cfg: cfg, clock: cfg.Clock, links: make(map[uint32]tunnel.Linker), linkMeta: make(map[uint32]Candidate),
		routes:   make(map[uint32]routeEntry),
		pending:  make(map[uint32]bool),
		probeInt: probe.NewInterval(cfg.ProbeInterval), pathInt: probe.NewInterval(cfg.PathProbeInterval),
	}
}

// Addr 返回主监听地址。
func (p *Proxy) Addr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		return p.ln.Addr().String()
	}
	if p.tcpLn != nil {
		return p.tcpLn.Addr().String()
	}
	if p.wsLn != nil {
		return p.wsLn.Addr().String()
	}
	return ""
}

// WSAddr 返回 WebSocket 监听地址。
func (p *Proxy) WSAddr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wsLn == nil {
		return ""
	}
	return p.wsLn.Addr().String()
}

// IngressAddr 返回本地端点入站地址。
func (p *Proxy) IngressAddr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ingress == nil {
		return ""
	}
	return p.ingress.Addr().String()
}

// Relayed 返回已转发的帧数量。
func (p *Proxy) Relayed() uint64 { return p.relayed.Load() }

// ProbeInterval 返回当前的链路探测间隔。
func (p *Proxy) ProbeInterval() time.Duration { return p.probeInt.Duration() }

// SetContext 保存后台循环使用的生命周期上下文。
func (p *Proxy) SetContext(ctx context.Context) {
	p.mu.Lock()
	p.ctx = ctx
	p.mu.Unlock()
}

// AddPeer 开始拨号已发现的对端。该方法是幂等的。
func (p *Proxy) AddPeer(id uint32, addr string) {
	p.AddPeerCandidates(id, []Candidate{{Addr: addr, Scope: "public", Cost: 1}})
}

// AddPeerCandidates 先尝试私有候选地址再尝试公有地址，
// 并为对端挑选最佳传输方式和代价。
func (p *Proxy) AddPeerCandidates(id uint32, cands []Candidate) {
	p.routeMu.Lock()
	p.routes = make(map[uint32]routeEntry)
	p.routeMu.Unlock()
	if id == 0 || id == p.cfg.NodeID || len(cands) == 0 {
		return
	}
	p.mu.Lock()
	if _, ok := p.links[id]; ok {
		p.mu.Unlock()
		return
	}
	if p.pending[id] {
		p.mu.Unlock()
		return
	}
	p.pending[id] = true
	ctx := p.ctx
	p.mu.Unlock()
	if ctx == nil {
		return
	}
	go func() {
		p.connectCandidates(ctx, id, cands)
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
	}()
}

func (p *Proxy) connectCandidates(ctx context.Context, id uint32, cands []Candidate) {
	sort.SliceStable(cands, func(i, j int) bool {
		pi := cands[i].Scope == "private"
		pj := cands[j].Scope == "private"
		if pi != pj {
			return pi
		}
		if p.cfg.PreferTransport != "" {
			pi = p.transportOf(cands[i]) == p.cfg.PreferTransport
			pj = p.transportOf(cands[j]) == p.cfg.PreferTransport
			if pi != pj {
				return pi
			}
		}
		return cands[i].Cost < cands[j].Cost
	})
	for {
		for _, c := range cands {
			dialCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			var link tunnel.Linker
			var err error
			switch p.transportOf(c) {
			case types.TransportTCP:
				link, err = tunnel.DialTCP(c.Addr, p.cfg.ClientTLS)
			case types.TransportWS:
				link, err = tunnel.DialWS(c.Addr, p.cfg.ClientTLS), nil
			default:
				link, err = tunnel.Dial(dialCtx, c.Addr, p.cfg.ClientTLS)
			}
			cancel()
			if err != nil {
				continue
			}
			p.mu.Lock()
			p.links[id] = link
			p.linkMeta[id] = c
			p.mu.Unlock()
			if p.cfg.Transport == types.TransportQUIC {
				p.sendHello(ctx, link.(*tunnel.Link))
				go p.handleLink(ctx, link.(*tunnel.Link))
			}
			p.seedCost(id, c)
			probeStore := p.cfg.Matrix
			if p.cfg.Local != nil {
				probeStore = p.cfg.Local
			}
			if probeStore != nil {
				go probe.NewDynamic(link, p.cfg.NodeID, id, probeStore, p.probeInt).Run(ctx)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (p *Proxy) seedCost(id uint32, c Candidate) {
	store := p.cfg.Local
	if store == nil {
		store = p.cfg.Matrix
	}
	if store != nil && !store.Has(p.cfg.NodeID, id) {
		store.Seed(p.cfg.NodeID, id, topology.Metrics{Cost: c.Cost})
	}
}

// PeerScope 返回所选候选地址的 scope。
func (p *Proxy) PeerScope(id uint32) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.linkMeta[id].Scope
}

// PeerTransport 返回所选候选地址的传输方式。
func (p *Proxy) PeerTransport(id uint32) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.transportOf(p.linkMeta[id])
}

func (p *Proxy) transportOf(c Candidate) string {
	switch p.cfg.Transport {
	case types.TransportTCP, types.TransportQUIC, types.TransportWS:
		return p.cfg.Transport
	}
	if c.Transport != "" {
		return c.Transport
	}
	return types.TransportQUIC
}

// Run 启动监听器、对端链路、探测和入站处理。
func (p *Proxy) Run(ctx context.Context) error {
	p.SetContext(ctx)
	if p.cfg.Passive && p.cfg.Transport != types.TransportQUIC {
		return fmt.Errorf("passive mode requires QUIC")
	}
	switch p.cfg.Transport {
	case types.TransportQUIC, types.TransportTCP, types.TransportBoth, types.TransportWS, types.TransportAll:
	default:
		return fmt.Errorf("invalid transport %q", p.cfg.Transport)
	}
	needsWS := p.cfg.Transport == types.TransportWS || p.cfg.Transport == types.TransportAll || p.cfg.WSListenAddr != ""
	if p.cfg.Transport == types.TransportBoth {
		tcpLn, quicLn, err := listenBoth(p.cfg.ListenAddr, p.cfg.ServerTLS)
		if err != nil {
			return err
		}
		p.mu.Lock()
		p.tcpLn = tcpLn
		p.ln = quicLn
		p.mu.Unlock()
		defer tcpLn.Close()
		defer quicLn.Close()
		go p.acceptTCP(ctx, tcpLn)
		go p.acceptQUIC(ctx, quicLn)
	} else if p.cfg.Transport == types.TransportAll {
		tcpLn, quicLn, err := listenBoth(p.cfg.ListenAddr, p.cfg.ServerTLS)
		if err != nil {
			return err
		}
		p.mu.Lock()
		p.tcpLn = tcpLn
		p.ln = quicLn
		p.mu.Unlock()
		defer tcpLn.Close()
		defer quicLn.Close()
		go p.acceptTCP(ctx, tcpLn)
		go p.acceptQUIC(ctx, quicLn)
	} else if p.cfg.Transport == types.TransportTCP {
		tl, err := tunnel.ListenTCP(p.cfg.ListenAddr, p.cfg.ServerTLS)
		if err != nil {
			return fmt.Errorf("tcp listen: %w", err)
		}
		p.mu.Lock()
		p.tcpLn = tl
		p.mu.Unlock()
		defer tl.Close()
		go p.acceptTCP(ctx, tl)
	} else if p.cfg.Transport == types.TransportWS {
		// 稍后处理
	} else if !p.cfg.Passive {
		ln, err := tunnel.Listen(p.cfg.ListenAddr, p.cfg.ServerTLS)
		if err != nil {
			return fmt.Errorf("listen: %w", err)
		}
		p.mu.Lock()
		p.ln = ln
		p.mu.Unlock()
		defer ln.Close()
	}

	if needsWS {
		if p.cfg.WSListenAddr == "" {
			return fmt.Errorf("ws transport requires --ws-listen")
		}
		wl, err := tunnel.ListenWS(p.cfg.WSListenAddr, p.cfg.ServerTLS)
		if err != nil {
			return fmt.Errorf("ws listen: %w", err)
		}
		p.mu.Lock()
		p.wsLn = wl
		p.mu.Unlock()
		defer wl.Close()
		go p.acceptWS(ctx, wl)
	}

	if p.cfg.IngressAddr != "" {
		il, err := net.Listen("tcp", p.cfg.IngressAddr)
		if err != nil {
			return fmt.Errorf("ingress listen: %w", err)
		}
		p.mu.Lock()
		p.ingress = il
		p.mu.Unlock()
		defer il.Close()
		go p.acceptIngress(ctx, il)
	}

	for id, addr := range p.cfg.Peers {
		go p.AddPeerCandidates(id, []Candidate{{Addr: addr, Scope: "public", Cost: 1}})
	}
	if p.cfg.PeerAddr != "" {
		go p.connectPeer(ctx)
	}

	if p.cfg.ConfigStore != nil {
		go p.watchConfig(ctx)
	}

	if p.cfg.KV != nil {
		local := p.cfg.Local
		if local == nil {
			local = p.cfg.Matrix
		}
		if local != nil {
			go matrix.NewReporter(p.cfg.KV, p.cfg.Prefix, p.cfg.NodeID, local, p.cfg.ProbeInterval, p.cfg.Paths).Run(ctx)
		}
		if p.cfg.Matrix != nil {
			go matrix.NewWatcher(p.cfg.KV, p.cfg.Prefix, p.cfg.Matrix, p.cfg.Paths).Run(ctx)
		}
	}

	if p.cfg.Paths != nil {
		go p.runPathProbes(ctx)
	}

	if p.cfg.Transport == types.TransportQUIC && !p.cfg.Passive {
		p.acceptQUIC(ctx, p.ln)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (p *Proxy) acceptQUIC(ctx context.Context, ln *tunnel.Listener) {
	for {
		link, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		go p.acceptLink(ctx, link)
	}
}

func listenBoth(addr string, tlsConf *tls.Config) (*tunnel.TCPListener, *tunnel.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, nil, err
	}
	var tcpLn net.Listener
	if port == "0" {
		tcpLn, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			return nil, nil, err
		}
		port = fmt.Sprintf("%d", tcpLn.Addr().(*net.TCPAddr).Port)
	} else {
		tcpLn, err = net.Listen("tcp", addr)
		if err != nil {
			return nil, nil, err
		}
	}
	qaddr := net.JoinHostPort(host, port)
	quicLn, err := tunnel.Listen(qaddr, tlsConf)
	if err != nil {
		_ = tcpLn.Close()
		return nil, nil, err
	}
	return tunnel.WrapTCPListener(tls.NewListener(tcpLn, tlsConf)), quicLn, nil
}

func (p *Proxy) acceptWS(ctx context.Context, wl *tunnel.WSListener) {
	for {
		stream, err := wl.Accept(ctx)
		if err != nil {
			return
		}
		go p.handleStream(ctx, stream)
	}
}

func (p *Proxy) acceptTCP(ctx context.Context, tl *tunnel.TCPListener) {
	for {
		stream, err := tl.Accept(ctx)
		if err != nil {
			return
		}
		go p.handleStream(ctx, stream)
	}
}

func (p *Proxy) connectPeer(ctx context.Context) {
	for {
		if p.cfg.Transport == types.TransportTCP {
			link, err := tunnel.DialTCP(p.cfg.PeerAddr, p.cfg.ClientTLS)
			if err == nil {
				p.mu.Lock()
				p.peer = link
				p.mu.Unlock()
				return
			}
		} else {
			link, err := tunnel.Dial(ctx, p.cfg.PeerAddr, p.cfg.ClientTLS)
			if err == nil {
				p.mu.Lock()
				p.peer = link
				p.mu.Unlock()
				p.sendHello(ctx, link)
				go p.handleLink(ctx, link)
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// PeerReady 报告是否有任一对端链路可用。
func (p *Proxy) PeerReady() bool { return p.peerLink() != nil }

// PeerReadyFor 报告到 id 的链路是否就绪。
func (p *Proxy) PeerReadyFor(id uint32) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.links[id]
	return ok
}

func (p *Proxy) peerLink() tunnel.Linker {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peer
}

func (p *Proxy) linkFor(id uint32) tunnel.Linker {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.links[id]
}

// acceptLink 消费 Hello 流，获知对端节点 ID，然后在该链路上
// 提供服务流。
func (p *Proxy) acceptLink(ctx context.Context, link *tunnel.Link) {
	stream, err := link.AcceptStream(ctx)
	if err != nil {
		return
	}
	f, err := tunnel.ReadFrame(stream)
	if err != nil || f.Type != tunnel.TypeHello || f.SrcNode == 0 {
		_ = stream.Close()
		return
	}
	_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeHelloAck, SrcNode: p.cfg.NodeID})
	_ = stream.Close()
	p.mu.Lock()
	p.links[f.SrcNode] = link
	p.mu.Unlock()
	p.handleLink(ctx, link)
}

func (p *Proxy) sendHello(ctx context.Context, link *tunnel.Link) {
	hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stream, err := link.OpenStream(hctx)
	if err != nil {
		return
	}
	defer stream.Close()
	if err := tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeHello, SrcNode: p.cfg.NodeID}); err != nil {
		return
	}
	// 等待 ack：这保证对端在探测或数据流开始前已完成链路
	// 映射注册。
	_, _ = tunnel.ReadFrame(stream)
}

func (p *Proxy) acceptIngress(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go p.handleIngress(ctx, conn)
	}
}

func (p *Proxy) handleIngress(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	open, err := tunnel.ReadFrame(conn)
	if err != nil || open.Type != tunnel.TypeOpen {
		return
	}
	if open.Flags&tunnel.FlagHopByHop != 0 && open.TTL == 0 {
		open.TTL = topology.MaxHops
	}

	if open.DstNode == p.cfg.NodeID {
		p.serveLocal(ctx, conn, open)
		return
	}
	blocked := map[uint32]bool{}
	var stream tunnel.Stream
	for attempt := 0; attempt < 3; attempt++ {
		link, path, err := p.routeTo(&open, blocked)
		if err != nil || link == nil {
			if len(path) > 1 {
				blocked[path[1]] = true
				continue
			}
			break
		}
		s, err := link.Open(ctx)
		if err != nil {
			if len(path) > 1 {
				blocked[path[1]] = true
				continue
			}
			break
		}
		if err := tunnel.WriteFrame(s, open); err != nil {
			_ = s.Close()
			if len(path) > 1 {
				blocked[path[1]] = true
				continue
			}
			break
		}
		stream = s
		break
	}
	if stream == nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		return
	}
	start := p.clock.Now()
	startMono := time.Now()
	var tracker *session.Tracker
	if p.cfg.SessionSink != nil {
		port, _ := tunnel.ParsePort(open.Payload)
		scheme := types.NetworkTCP
		if open.Flags&tunnel.FlagUDP != 0 {
			scheme = types.NetworkUDP
		}
		st := session.Stats{
			Session: open.Session, NodeID: p.cfg.NodeID,
			SrcNode: p.cfg.NodeID, DstNode: open.DstNode, Port: port,
			Scheme: scheme, Scope: p.PeerScope(open.DstNode),
		}
		if p.cfg.Paths != nil {
			if m, ok := p.cfg.Paths.Get(p.cfg.NodeID, open.DstNode); ok {
				st.RTTms, st.Loss = m.RTTms, m.Loss
			}
		}
		tracker = session.NewTrackerWithClock(st, p.cfg.SessionSink, p.clock.Now)
		tracker.Start(ctx)
	}
	outBytes, inBytes, reason := bridgeStats(conn, stream,
		func(n int) {
			if tracker != nil {
				tracker.AddOut(uint64(n))
			}
		},
		func(n int) {
			if tracker != nil {
				tracker.AddIn(uint64(n))
			}
		},
	)
	if tracker != nil {
		tracker.Stop(reason)
	}
	p.recordSession(open, start, startMono, inBytes, outBytes, reason)
}

func (p *Proxy) recordSession(open tunnel.Frame, start, startMono time.Time, in, out uint64, reason string) {
	if p.cfg.KV == nil {
		return
	}
	port, _ := tunnel.ParsePort(open.Payload)
	scheme := types.NetworkTCP
	if open.Flags&tunnel.FlagUDP != 0 {
		scheme = types.NetworkUDP
	}
	st := session.Stats{
		Session: open.Session, NodeID: p.cfg.NodeID,
		SrcNode: p.cfg.NodeID, DstNode: open.DstNode, Port: port,
		Scheme: scheme, Start: start, End: p.clock.Now(),
		DurationMS: time.Since(startMono).Milliseconds(),
		BytesIn:    in, BytesOut: out, CloseReason: reason,
	}
	if p.cfg.Paths != nil {
		if m, ok := p.cfg.Paths.Get(p.cfg.NodeID, open.DstNode); ok {
			st.RTTms, st.Loss = m.RTTms, m.Loss
		}
	}
	p.mu.Lock()
	if c, ok := p.linkMeta[open.DstNode]; ok {
		st.Scope = c.Scope
	}
	p.mu.Unlock()
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.cfg.KV.Put(ctx, st.Key(p.cfg.Prefix), string(b))
}

func (p *Proxy) currentGraph() *topology.Graph {
	if p.cfg.Graph != nil {
		return p.cfg.Graph
	}
	if p.cfg.Matrix != nil {
		return p.cfg.Matrix.Graph()
	}
	return nil
}

// routeTo 应用矩阵图（或 M0 对端回退），返回通往目的地的下一条链路和
// 源路由。它对健康流量使用短 TTL 缓存，但在绕过失败的下一跳进行重试时
// 绕过该缓存。
func (p *Proxy) routeTo(open *tunnel.Frame, blocked map[uint32]bool) (tunnel.Linker, []uint32, error) {
	graph := p.currentGraph()
	if graph != nil {
		// 只有健康且未被阻塞的请求才能复用缓存路由。
		if len(blocked) == 0 {
			p.routeMu.Lock()
			entry, ok := p.routes[open.DstNode]
			p.routeMu.Unlock()
			if ok && p.clock.Now().Before(entry.expires) {
				path := append([]uint32(nil), entry.path...)
				open.HopList = append([]uint32(nil), path[1:]...)
				open.Hops = 0
				open.TTL = topology.MaxHops
				return p.linkFor(path[1]), path, nil
			}
		}
		path, _, err := graph.ShortestPathAvoiding(p.cfg.NodeID, open.DstNode, blocked)
		if err != nil || len(path) < 2 {
			return nil, nil, errNoRoute
		}
		// 仅缓存未经过阻塞跳重试而选出的路由。
		if len(blocked) == 0 {
			p.routeMu.Lock()
			p.routes[open.DstNode] = routeEntry{
				path: append([]uint32(nil), path...), expires: p.clock.Now().Add(p.cfg.RouteTTL),
			}
			p.routeMu.Unlock()
		}
		open.HopList = append([]uint32(nil), path[1:]...)
		open.Hops = 0
		open.TTL = topology.MaxHops
		return p.linkFor(path[1]), path, nil
	}
	if l := p.linkFor(open.DstNode); l != nil {
		return l, nil, nil
	}
	if peer := p.peerLink(); peer != nil {
		return peer, nil, nil
	}
	return nil, nil, errNoRoute
}

func (p *Proxy) handleLink(ctx context.Context, link *tunnel.Link) {
	for {
		stream, err := link.AcceptStream(ctx)
		if err != nil {
			return
		}
		go p.handleStream(ctx, stream)
	}
}

func (p *Proxy) handleStream(ctx context.Context, stream tunnel.Stream) {
	open, err := tunnel.ReadFrame(stream)
	if err != nil {
		_ = stream.Close()
		return
	}

	if open.Type == tunnel.TypePing {
		if open.DstNode == p.cfg.NodeID || open.DstNode == 0 {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{
				Type: tunnel.TypePong, Session: open.Session, Payload: open.Payload,
			})
			_ = stream.Close()
			return
		}
		p.forwardFrame(ctx, stream, open)
		return
	}
	if open.Type != tunnel.TypeOpen {
		_ = stream.Close()
		return
	}
	if open.DstNode == p.cfg.NodeID {
		p.serveLocal(ctx, stream, open)
		return
	}
	p.forwardFrame(ctx, stream, open)
}

func (p *Proxy) nextHopLink(dst uint32) (tunnel.Linker, error) {
	if graph := p.currentGraph(); graph != nil {
		path, _, err := graph.ShortestPath(p.cfg.NodeID, dst)
		if err == nil && len(path) >= 2 {
			if link := p.linkFor(path[1]); link != nil {
				return link, nil
			}
		}
	}
	if link := p.linkFor(dst); link != nil {
		return link, nil
	}
	if peer := p.peerLink(); peer != nil {
		return peer, nil
	}
	return nil, errNoRoute
}

func (p *Proxy) forwardFrame(ctx context.Context, stream tunnel.Stream, open tunnel.Frame) {
	if open.Flags&tunnel.FlagHopByHop != 0 {
		if open.TTL == 0 {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
			_ = stream.Close()
			return
		}
		link, err := p.nextHopLink(open.DstNode)
		if err != nil || link == nil {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
			_ = stream.Close()
			return
		}
		open.TTL--
		open.Hops++
		open.HopList = nil
		out, err := link.Open(ctx)
		if err != nil {
			_ = stream.Close()
			return
		}
		if err := tunnel.WriteFrame(out, open); err != nil {
			_ = out.Close()
			_ = stream.Close()
			return
		}
		p.relayed.Add(1)
		bridge(stream, out)
		return
	}
	if len(open.HopList) == 0 || int(open.Hops)+1 >= len(open.HopList) || open.TTL == 0 {
		_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		_ = stream.Close()
		return
	}
	open.Hops++
	open.TTL--
	next := open.HopList[open.Hops]
	link := p.linkFor(next)
	if link == nil {
		_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		_ = stream.Close()
		return
	}
	out, err := link.Open(ctx)
	if err != nil {
		_ = stream.Close()
		return
	}
	if err := tunnel.WriteFrame(out, open); err != nil {
		_ = out.Close()
		_ = stream.Close()
		return
	}
	p.relayed.Add(1)
	bridge(stream, out)
}

func (p *Proxy) watchConfig(ctx context.Context) {
	go p.watchSeconds(ctx, types.ConfigProbeIntervalSecond, p.probeInt)
	go p.watchSeconds(ctx, types.ConfigPathProbeIntervalSecond, p.pathInt)
}

func (p *Proxy) watchSeconds(ctx context.Context, key string, target *probe.Interval) {
	ch, err := p.cfg.ConfigStore.Watch(ctx, key)
	if err != nil {
		return
	}
	for raw := range ch {
		n, err := strconv.Atoi(raw)
		if err == nil && n > 0 {
			target.Set(time.Duration(n) * time.Second)
		}
	}
}

func (p *Proxy) runPathProbes(ctx context.Context) {
	for {
		raw := p.pathInt.Raw()
		if raw <= 0 {
			// 等待显式配置后再开始路径探测。
			select {
			case <-ctx.Done():
				return
			case <-p.pathInt.Wake():
				continue
			case <-time.After(500 * time.Millisecond):
				continue
			}
		}
		timer := time.NewTimer(raw)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.pathInt.Wake():
			timer.Stop()
		case <-timer.C:
			g := p.currentGraph()
			if g == nil {
				continue
			}
			for _, dst := range g.Nodes() {
				if dst != p.cfg.NodeID {
					p.probePath(ctx, dst)
				}
			}
		}
	}
}

func (p *Proxy) probePath(parent context.Context, dst uint32) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	f := tunnel.Frame{
		Type: tunnel.TypePing, Session: uint64(time.Now().UnixNano()),
		SrcNode: p.cfg.NodeID, DstNode: dst,
	}
	link, _, err := p.routeTo(&f, nil)
	if err != nil || link == nil {
		return
	}
	stream, err := link.Open(ctx)
	if err != nil {
		p.cfg.Paths.Observe(p.cfg.NodeID, dst, 0, 1)
		return
	}
	defer stream.Close()
	start := time.Now()
	if err := tunnel.WriteFrame(stream, f); err != nil {
		p.cfg.Paths.Observe(p.cfg.NodeID, dst, 0, 1)
		return
	}
	resp, err := tunnel.ReadFrame(stream)
	if err != nil || resp.Type != tunnel.TypePong {
		p.cfg.Paths.Observe(p.cfg.NodeID, dst, 0, 1)
		return
	}
	rtt := float64(time.Since(start).Microseconds()) / 1000.0
	p.cfg.Paths.Observe(p.cfg.NodeID, dst, rtt, 0)
}

func (p *Proxy) serveLocal(_ context.Context, conn io.ReadWriteCloser, open tunnel.Frame) {
	uds, err := net.Dial("unix", p.cfg.EndpointSocket)
	if err != nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		_ = conn.Close()
		return
	}
	if err := tunnel.WriteFrame(uds, open); err != nil {
		_ = uds.Close()
		_ = conn.Close()
		return
	}
	bridge(conn, uds)
}

func bridge(a, b io.ReadWriteCloser) {
	_, _, _ = bridgeStats(a, b, nil, nil)
}

// bridgeUDP 解析数据报帧，使入站代理能够测量下行方向的
// 丢包和抖动。
func bridgeUDP(a, b io.ReadWriteCloser, tracker *session.Tracker) (uint64, uint64, string) {
	var out, in atomic.Uint64
	reason := "eof"
	go func() {
		for {
			f, err := tunnel.ReadFrame(b)
			if err != nil {
				_ = a.Close()
				_ = b.Close()
				return
			}
			if f.Type == tunnel.TypeDatagramStats {
				if tracker != nil {
					if st, ok := tunnel.DecodeDatagramStats(f.Payload); ok {
						tracker.SetUpStats(st.Lost, st.Reordered, st.JitterMS)
					}
				}
				continue
			}
			if f.Type == tunnel.TypeDatagram {
				if tracker != nil {
					tracker.AddDownPacket(f.Seq, int64(f.Stream))
					tracker.AddOut(uint64(len(f.Payload)))
				}
				out.Add(uint64(len(f.Payload)))
			}
			if err := tunnel.WriteFrame(a, f); err != nil {
				_ = a.Close()
				_ = b.Close()
				return
			}
		}
	}()
	for {
		f, err := tunnel.ReadFrame(a)
		if err != nil {
			_ = a.Close()
			_ = b.Close()
			return out.Load(), in.Load(), reason
		}
		if f.Type == tunnel.TypeDatagram {
			if tracker != nil {
				tracker.AddUpPacket()
				tracker.AddIn(uint64(len(f.Payload)))
			}
			in.Add(uint64(len(f.Payload)))
		}
		if err := tunnel.WriteFrame(b, f); err != nil {
			_ = a.Close()
			_ = b.Close()
			return out.Load(), in.Load(), "error"
		}
	}
}

func bridgeStats(a, b io.ReadWriteCloser, onOut, onIn func(int)) (uint64, uint64, string) {
	ab := &countingWriter{w: a, onWrite: onOut}
	ba := &countingWriter{w: b, onWrite: onIn}
	go func() {
		_, _ = io.Copy(ab, b)
		_ = a.Close()
		_ = b.Close()
	}()
	_, err := io.Copy(ba, a)
	_ = a.Close()
	_ = b.Close()
	reason := "eof"
	if err != nil {
		reason = "error"
	}
	return ab.Load(), ba.Load(), reason
}

type countingWriter struct {
	w       io.Writer
	n       atomic.Uint64
	onWrite func(int)
}

// Write 统计并转发字节。
func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(uint64(n))
	if c.onWrite != nil {
		c.onWrite(n)
	}
	return n, err
}

// Load 返回已统计的字节数。
func (c *countingWriter) Load() uint64 { return c.n.Load() }

// RemovePeer 关闭对端链路并丢弃缓存路由。
func (p *Proxy) RemovePeer(id uint32) {
	p.routeMu.Lock()
	p.routes = make(map[uint32]routeEntry)
	p.routeMu.Unlock()
	p.mu.Lock()
	link := p.links[id]
	delete(p.links, id)
	delete(p.linkMeta, id)
	delete(p.pending, id)
	p.mu.Unlock()
	if link != nil {
		_ = link.Close()
	}
}
