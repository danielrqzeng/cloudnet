package proxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/traffic"
	"github.com/danielrqzeng/cloudnet/internal/trafficstats"
	"github.com/danielrqzeng/cloudnet/internal/transport"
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
	// NodeID 是用于路由和控制面拓扑的数字 ID。
	NodeID uint32
	// Listeners 是 cloudnet.internalTraffic 展开后的本机监听地址。
	Listeners []traffic.Listener
	// ListenConfigured 表示 Listeners 已由配置层接管；即使为空也不再使用旧监听字段。
	ListenConfigured bool
	// ListenAddr 是旧测试使用的单监听地址；配置层不再设置。
	ListenAddr string
	// Peers 仅用于测试/演示的静态引导；生产由控制面同步后调用 AddPeerCandidates。
	Peers map[uint32]string
	// Graph 和 Matrix 提供拓扑与实测链路代价。
	Graph  *topology.Graph
	Matrix *matrix.Store
	// Local 记录本地测得的链路统计。
	Local *matrix.Store
	// KV 存储矩阵与路径数据。
	KV configstore.KV
	// Prefix 是控制面键前缀。
	Prefix string
	// Traffic 累计本节点 5 分钟流量；为 nil 时不统计。
	Traffic *trafficstats.Collector
	// ConfigStore 提供可热加载的间隔配置。
	ConfigStore *config.Store
	// SessionSink is retained for source compatibility with older callers.
	// The proxy no longer creates session trackers or forwards bucket batches;
	// endpoint telemetry writes directly to /stat.
	SessionSink session.Sink
	// Clock 提供同步的墙钟时间戳。
	Clock clock.Clock
	// Paths 存储各路径的测量数据。
	Paths *matrix.PathStore
	// ProbeInterval 是链路探测间隔。
	ProbeInterval time.Duration
	// PathProbeInterval 是端到端路径探测间隔。
	PathProbeInterval time.Duration
	// WSListenAddr 是旧测试使用的 WebSocket 监听地址；配置层不再设置。
	WSListenAddr string
	// LocalDial 把 DstNode 为本节点的流量投递给本机服务；为空时拒绝。
	// 生产环境通常不设置，目标节点应由对应 endpoint 承载。
	LocalDial func(port uint16) (net.Conn, error)
	// ServerTLS 和 ClientTLS 配置 mesh 证书。
	ServerTLS *tls.Config
	ClientTLS *tls.Config
	// Passive 是旧测试使用的只拨号模式；配置层不再设置。
	Passive bool
	// Transport 是旧测试使用的单传输选择；配置层不再设置。
	Transport string
	// PreferTransport 是旧测试使用的传输偏好；配置层不再设置。
	PreferTransport string
	// RouteTTL 是目的路由的缓存有效期。
	RouteTTL time.Duration
	// OnNodeNotice wakes the control client when a notice is addressed to this
	// proxy. Notices for other nodes are forwarded over the mesh.
	OnNodeNotice func()
}

// Proxy 是数据平面。它接受本地入站流，计算源路由，
// 并逐跳转发帧。
type Proxy struct {
	cfg Config

	mu           sync.Mutex
	ln           *transport.QUICListener
	tcpLn        *transport.TCPListener
	wsLn         *transport.WSListener
	quicLns      []*transport.QUICListener
	tcpLns       []*transport.TCPListener
	wsLns        []*transport.WSListener
	bound        []boundListener
	peer         transport.Linker
	links        map[uint32]transport.Linker
	linkMeta     map[uint32]Candidate
	probeCancels map[uint32]context.CancelFunc
	edges        map[uint32]bool
	pending      map[uint32]bool
	sessionPeers map[transport.Session]sessionPeer
	ctx          context.Context
	probeInt     *probe.Interval
	pathInt      *probe.Interval
	reporter     *matrix.Reporter
	relayed      atomic.Uint64
	clock        clock.Clock

	drainedMu   sync.RWMutex
	drained     map[uint32]bool
	drainMu     sync.Mutex
	drainDone   chan struct{}
	drainCancel context.CancelFunc

	routeMu sync.Mutex
	routes  map[uint32]routeEntry
}

// boundListener 是一条由配置启动的监听器；协议用于按类型查询地址。
type boundListener struct {
	protocol string
	ln       transport.Listener
}

// routeEntry 是缓存的源路由及其过期时间。
type routeEntry struct {
	path    []uint32
	expires time.Time
}

// sessionPeer records the identity claimed by an inbound multiplexed session's
// Hello. It is used only to reject an embed-originated node call whose
// SrcNode does not match the link that carried it.
type sessionPeer struct {
	id    uint32
	embed bool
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
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = probe.DefaultInterval
	}
	if cfg.PathProbeInterval <= 0 {
		cfg.PathProbeInterval = probe.DefaultInterval
	}
	return &Proxy{
		cfg:          cfg,
		clock:        cfg.Clock,
		links:        make(map[uint32]transport.Linker),
		linkMeta:     make(map[uint32]Candidate),
		probeCancels: make(map[uint32]context.CancelFunc),
		edges:        make(map[uint32]bool),
		routes:       make(map[uint32]routeEntry),
		pending:      make(map[uint32]bool),
		sessionPeers: make(map[transport.Session]sessionPeer),
		drained:      make(map[uint32]bool),
		drainDone:    make(chan struct{}),
		probeInt:     probe.NewInterval(cfg.ProbeInterval),
		pathInt:      probe.NewInterval(cfg.PathProbeInterval),
	}
}

// Addr 返回主监听地址。
func (p *Proxy) Addr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		return p.ln.Addr().String()
	}
	if len(p.quicLns) > 0 {
		return p.quicLns[0].Addr().String()
	}
	if addr := p.boundAddr(types.TransportQUIC); addr != "" {
		return addr
	}
	if p.tcpLn != nil {
		return p.tcpLn.Addr().String()
	}
	if len(p.tcpLns) > 0 {
		return p.tcpLns[0].Addr().String()
	}
	if p.wsLn != nil {
		return p.wsLn.Addr().String()
	}
	if len(p.wsLns) > 0 {
		return p.wsLns[0].Addr().String()
	}
	return p.boundAddr(types.TransportWS)
}

// boundAddr 返回配置启动的首个指定协议监听地址。
func (p *Proxy) boundAddr(protocol string) string {
	for _, b := range p.bound {
		if b.protocol == protocol {
			return b.ln.Addr().String()
		}
	}
	return ""
}

// WSAddr 返回 WebSocket 监听地址。
func (p *Proxy) WSAddr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wsLn != nil {
		return p.wsLn.Addr().String()
	}
	if len(p.wsLns) > 0 {
		return p.wsLns[0].Addr().String()
	}
	return p.boundAddr(types.TransportWS)
}

// TCPAddr 返回第一个 TCP 监听地址。
func (p *Proxy) TCPAddr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tcpLn != nil {
		return p.tcpLn.Addr().String()
	}
	if len(p.tcpLns) > 0 {
		return p.tcpLns[0].Addr().String()
	}
	return p.boundAddr(types.NetworkTCP)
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
	p.AddPeerCandidates(id, []Candidate{{
		Addr:  addr,
		Scope: "public",
		Cost:  1,
	}})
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
			tr, err := transport.For(p.transportOf(c))
			if err != nil {
				cancel()
				continue
			}
			link, err := tr.Dial(dialCtx, c.Addr, p.cfg.ClientTLS)
			cancel()
			if err != nil {
				continue
			}
			// 只有对端在 HelloAck 中返回预期节点 ID，才把这条链路
			// 当作该节点的链路；地址可拨通不代表对端身份正确。
			if err := p.sendHello(ctx, link, id); err != nil {
				_ = link.Close()
				continue
			}
			// 这条出站链路也可能被对端主动拨入的同一条链路替换。
			// 把旧探测一起取消，避免旧链路关闭后仍周期性写 loss=1，
			// 覆盖新链路上的成功观测。
			probeCtx, probeCancel := context.WithCancel(ctx)
			p.mu.Lock()
			if oldCancel := p.probeCancels[id]; oldCancel != nil {
				oldCancel()
			}
			p.probeCancels[id] = probeCancel
			p.links[id] = link
			p.linkMeta[id] = c
			p.mu.Unlock()
			if mux, ok := link.(transport.Multiplexed); ok {
				go p.serveSession(ctx, mux)
			}
			p.seedCost(id, c)
			probeStore := p.cfg.Matrix
			if p.cfg.Local != nil {
				probeStore = p.cfg.Local
			}
			if probeStore != nil {
				go probe.NewDynamic(link, p.cfg.NodeID, id, probeStore, p.probeInt).Run(probeCtx)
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
	if c.Transport != "" {
		return c.Transport
	}
	switch p.cfg.Transport {
	case types.TransportTCP, types.TransportQUIC, types.TransportWS:
		return p.cfg.Transport
	}
	return types.TransportQUIC
}

// Run 启动监听器、对端链路、探测和入站处理。
func (p *Proxy) Run(ctx context.Context) error {
	p.SetContext(ctx)
	if p.cfg.ListenConfigured || len(p.cfg.Listeners) > 0 {
		if err := p.startListeners(ctx); err != nil {
			return err
		}
		defer p.closeBound()
	} else {
		if p.cfg.Passive && p.cfg.Transport != types.TransportQUIC {
			return fmt.Errorf("passive mode requires QUIC")
		}
		switch p.cfg.Transport {
		case types.TransportQUIC, types.TransportTCP, types.TransportBoth, types.TransportWS, types.TransportAll:
		default:
			return fmt.Errorf("invalid transport %q", p.cfg.Transport)
		}
		needsWS := p.cfg.Transport == types.TransportWS || p.cfg.Transport == types.TransportAll || p.cfg.WSListenAddr != ""
		if p.cfg.Transport == types.TransportBoth || p.cfg.Transport == types.TransportAll {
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
			tl, err := transport.ListenTCP(p.cfg.ListenAddr, p.cfg.ServerTLS)
			if err != nil {
				return fmt.Errorf("tcp listen: %w", err)
			}
			p.mu.Lock()
			p.tcpLn = tl
			p.mu.Unlock()
			defer tl.Close()
			go p.acceptTCP(ctx, tl)
		} else if p.cfg.Transport == types.TransportWS {
			// WS 只在下方 wsListen 上启动。
		} else if !p.cfg.Passive {
			ln, err := transport.Listen(p.cfg.ListenAddr, p.cfg.ServerTLS)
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
				return fmt.Errorf("ws transport requires wsListen")
			}
			wl, err := transport.ListenWS(p.cfg.WSListenAddr, p.cfg.ServerTLS)
			if err != nil {
				return fmt.Errorf("ws listen: %w", err)
			}
			p.mu.Lock()
			p.wsLn = wl
			p.mu.Unlock()
			defer wl.Close()
			go p.acceptWS(ctx, wl)
		}
	}

	for id, addr := range p.cfg.Peers {
		go p.AddPeerCandidates(id, []Candidate{{
			Addr:  addr,
			Scope: "public",
			Cost:  1,
		}})
	}
	if p.cfg.KV != nil {
		go drain.NewWatcher(p.cfg.KV, p.cfg.Prefix, time.Second, p.applyDrain).Run(ctx)
	}

	if p.cfg.KV != nil {
		local := p.cfg.Local
		if local == nil {
			local = p.cfg.Matrix
		}
		if local != nil {
			p.reporter = matrix.NewReporter(p.cfg.KV, p.cfg.Prefix, p.cfg.NodeID, local, p.probeInt.Duration(), p.cfg.Paths)
			go p.reporter.Run(ctx)
		}
		if p.cfg.Matrix != nil {
			go matrix.NewWatcher(p.cfg.KV, p.cfg.Prefix, p.cfg.Matrix, p.cfg.Paths).Run(ctx)
		}
	}
	if p.cfg.ConfigStore != nil {
		go p.watchConfig(ctx)
	}

	if p.cfg.Paths != nil {
		go p.runPathProbes(ctx)
	}

	if !p.cfg.ListenConfigured && p.cfg.Transport == types.TransportQUIC && !p.cfg.Passive {
		p.acceptQUIC(ctx, p.ln)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.drainDone:
		return nil
	}
}

// applyDrain updates the set of nodes other traffic must avoid and starts the
// local close/exit schedule when this node is the subject.
func (p *Proxy) applyDrain(states map[uint32]drain.State) {
	set := make(map[uint32]bool, len(states))
	for id := range states {
		set[id] = true
	}
	p.drainedMu.Lock()
	p.drained = set
	p.drainedMu.Unlock()
	p.routeMu.Lock()
	p.routes = make(map[uint32]routeEntry)
	p.routeMu.Unlock()

	state, self := states[p.cfg.NodeID]
	if !self {
		p.drainMu.Lock()
		cancel := p.drainCancel
		p.drainCancel = nil
		p.drainMu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	p.drainMu.Lock()
	if p.drainCancel != nil {
		p.drainMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(p.ctx)
	p.drainCancel = cancel
	p.drainMu.Unlock()
	runner := drain.NewRunner(state, func() {
		p.closeAllListeners()
		p.closeAllLinks()
	}, func() {
		p.closeAllListeners()
		p.closeAllLinks()
		if p.cfg.KV != nil {
			_ = drain.Delete(context.Background(), p.cfg.KV, p.cfg.Prefix, p.cfg.NodeID)
		}
		close(p.drainDone)
	})
	go runner.Run(ctx)
}

func (p *Proxy) drainedSnapshot() map[uint32]bool {
	p.drainedMu.RLock()
	defer p.drainedMu.RUnlock()
	out := make(map[uint32]bool, len(p.drained))
	for id := range p.drained {
		out[id] = true
	}
	return out
}

func (p *Proxy) isDrained(id uint32) bool {
	p.drainedMu.RLock()
	defer p.drainedMu.RUnlock()
	return p.drained[id]
}

func (p *Proxy) pathDrained(path []uint32) bool {
	for _, id := range path {
		if p.isDrained(id) {
			return true
		}
	}
	return false
}

func (p *Proxy) closeAllLinks() {
	p.mu.Lock()
	links := p.links
	p.links = make(map[uint32]transport.Linker)
	p.linkMeta = make(map[uint32]Candidate)
	p.edges = make(map[uint32]bool)
	for id, cancel := range p.probeCancels {
		cancel()
		delete(p.probeCancels, id)
	}
	p.mu.Unlock()
	for _, link := range links {
		_ = link.Close()
	}
	p.routeMu.Lock()
	p.routes = make(map[uint32]routeEntry)
	p.routeMu.Unlock()
}

func (p *Proxy) closeAllListeners() {
	p.closeBound()
	p.mu.Lock()
	quicLn, tcpLn, wsLn := p.ln, p.tcpLn, p.wsLn
	quicLns, tcpLns, wsLns := p.quicLns, p.tcpLns, p.wsLns
	p.ln, p.tcpLn, p.wsLn = nil, nil, nil
	p.quicLns, p.tcpLns, p.wsLns = nil, nil, nil
	p.mu.Unlock()
	for _, ln := range quicLns {
		_ = ln.Close()
	}
	for _, ln := range tcpLns {
		_ = ln.Close()
	}
	for _, ln := range wsLns {
		_ = ln.Close()
	}
	if quicLn != nil {
		_ = quicLn.Close()
	}
	if tcpLn != nil {
		_ = tcpLn.Close()
	}
	if wsLn != nil {
		_ = wsLn.Close()
	}
}

// startListeners 按 cloudnet.internalTraffic 展开后的协议和端口
// 分别启动监听器。所有协议都通过 transport.Transport 创建监听器，
// 上层只消费统一的 Session 接口。
func (p *Proxy) startListeners(ctx context.Context) error {
	for _, l := range p.cfg.Listeners {
		tr, err := transport.For(l.Protocol)
		if err != nil {
			return fmt.Errorf("internalTraffic protocol %q: %w", l.Protocol, err)
		}
		ln, err := tr.Listen(l.Addr, p.cfg.ServerTLS)
		if err != nil {
			return fmt.Errorf("%s listen %s: %w", l.Protocol, l.Addr, err)
		}
		p.mu.Lock()
		p.bound = append(p.bound, boundListener{protocol: l.Protocol, ln: ln})
		p.mu.Unlock()
		go p.acceptListener(ctx, ln)
	}
	return nil
}

// closeBound 关闭配置启动的全部监听器。
func (p *Proxy) closeBound() {
	p.mu.Lock()
	bound := p.bound
	p.bound = nil
	p.mu.Unlock()
	for _, b := range bound {
		_ = b.ln.Close()
	}
}

// acceptListener 接受入站会话并交给 serveSession。
func (p *Proxy) acceptListener(ctx context.Context, ln transport.Listener) {
	for {
		session, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		go p.serveSession(ctx, session)
	}
}

// serveSession 在一条会话上持续接受流；QUIC 会话可接受多条流，
// TCP/WS 会话只有一条流，AcceptStream 第二次返回 EOF。
func (p *Proxy) serveSession(ctx context.Context, session transport.Session) {
	var handlers sync.WaitGroup
	defer func() {
		handlers.Wait()
		_ = session.Close()
		p.forgetSession(session)
	}()
	for {
		stream, err := session.AcceptStream(ctx)
		if err != nil {
			return
		}
		handlers.Add(1)
		go func(stream transport.Stream) {
			defer handlers.Done()
			p.handleStream(ctx, stream, session)
		}(stream)
	}
}

// forgetSession 清理该会话注册的对端链路。
func (p *Proxy) forgetSession(session transport.Session) {
	p.mu.Lock()
	delete(p.sessionPeers, session)
	p.mu.Unlock()
	mux, ok := session.(transport.Multiplexed)
	if !ok {
		return
	}
	p.mu.Lock()
	for id, link := range p.links {
		if link == mux {
			if cancel := p.probeCancels[id]; cancel != nil {
				cancel()
				delete(p.probeCancels, id)
			}
			delete(p.links, id)
			delete(p.linkMeta, id)
			delete(p.edges, id)
		}
	}
	p.mu.Unlock()
	p.routeMu.Lock()
	p.routes = make(map[uint32]routeEntry)
	p.routeMu.Unlock()
}

func (p *Proxy) acceptQUIC(ctx context.Context, ln *transport.QUICListener) {
	p.acceptListener(ctx, ln)
}

func listenBoth(addr string, tlsConf *tls.Config) (*transport.TCPListener, *transport.QUICListener, error) {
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
	quicLn, err := transport.Listen(qaddr, tlsConf)
	if err != nil {
		_ = tcpLn.Close()
		return nil, nil, err
	}
	return transport.WrapTCPListener(tls.NewListener(tcpLn, tlsConf)), quicLn, nil
}

func (p *Proxy) acceptWS(ctx context.Context, wl *transport.WSListener) {
	p.acceptListener(ctx, wl)
}

func (p *Proxy) acceptTCP(ctx context.Context, tl *transport.TCPListener) {
	p.acceptListener(ctx, tl)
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

func (p *Proxy) peerLink() transport.Linker {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.peer != nil {
		return p.peer
	}
	for _, link := range p.links {
		return link
	}
	return nil
}

func (p *Proxy) linkFor(id uint32) transport.Linker {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.links[id]
}

func (p *Proxy) forgetLink(id uint32, link transport.Linker) {
	p.mu.Lock()
	if p.links[id] == link {
		if cancel := p.probeCancels[id]; cancel != nil {
			cancel()
			delete(p.probeCancels, id)
		}
		delete(p.links, id)
		delete(p.linkMeta, id)
		delete(p.edges, id)
	}
	p.mu.Unlock()
	p.routeMu.Lock()
	p.routes = make(map[uint32]routeEntry)
	p.routeMu.Unlock()
}

// sendHello 打开一条独立流做节点 ID 握手；只有对端返回预期
// ID 才算链路可用。expect 为 0 时只要求 ack 带回非零 ID。
func (p *Proxy) sendHello(ctx context.Context, link transport.Linker, expect uint32) error {
	hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stream, err := link.Open(hctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeHello,
		SrcNode: p.cfg.NodeID,
	}); err != nil {
		return err
	}
	ack, err := tunnel.ReadFrame(stream)
	if err != nil {
		return err
	}
	if ack.Type != tunnel.TypeHelloAck || ack.SrcNode == 0 {
		return fmt.Errorf("peer did not return a valid hello ack")
	}
	if expect != 0 && ack.SrcNode != expect {
		return fmt.Errorf("peer id mismatch: expected %d, got %d", expect, ack.SrcNode)
	}
	return nil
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
		Session:     open.Session,
		NodeID:      p.cfg.NodeID,
		SrcNode:     p.cfg.NodeID,
		DstNode:     open.DstNode,
		Port:        port,
		Scheme:      scheme,
		Start:       start,
		End:         p.clock.Now(),
		DurationMS:  time.Since(startMono).Milliseconds(),
		BytesIn:     in,
		BytesOut:    out,
		CloseReason: reason,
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

// routeTo 应用矩阵图（或对端回退），返回通往目的地的下一条链路和
// 源路由。边链路或直连链路在矩阵图不可达时作为回退。
func (p *Proxy) routeTo(open *tunnel.Frame, blocked map[uint32]bool) (transport.Linker, []uint32, error) {
	if blocked == nil {
		blocked = make(map[uint32]bool)
	}
	// 源路由中的中间跳优先按 HopList 继续转发，避免每个中间节点
	// 重新查图时因叶子节点或本地矩阵缺边而丢失路径。
	if len(open.HopList) >= 2 && open.HopList[0] == p.cfg.NodeID {
		next := open.HopList[1]
		if link := p.linkFor(next); link != nil && !p.isDrained(next) {
			open.HopList = append([]uint32(nil), open.HopList[1:]...)
			open.Hops = 0
			open.TTL = topology.MaxHops
			return link, []uint32{p.cfg.NodeID, next}, nil
		}
	}
	graph := p.currentGraph()
	if graph != nil {
		for id := range p.drainedSnapshot() {
			blocked[id] = true
		}
		if len(blocked) == 0 {
			p.routeMu.Lock()
			entry, ok := p.routes[open.DstNode]
			p.routeMu.Unlock()
			if ok && p.clock.Now().Before(entry.expires) && !p.pathDrained(entry.path) {
				path := append([]uint32(nil), entry.path...)
				open.HopList = append([]uint32(nil), path[1:]...)
				open.Hops = 0
				open.TTL = topology.MaxHops
				return p.linkFor(path[1]), path, nil
			}
		}
		path, _, err := graph.ShortestPathAvoiding(p.cfg.NodeID, open.DstNode, blocked)
		if open.DstNode == 100 {
		}
		if err != nil || len(path) < 2 {
			if l := p.linkFor(open.DstNode); l != nil && !p.isDrained(open.DstNode) {
				return l, nil, nil
			}
			return nil, nil, errNoRoute
		}
		if len(blocked) == 0 {
			p.routeMu.Lock()
			p.routes[open.DstNode] = routeEntry{
				path:    append([]uint32(nil), path...),
				expires: p.clock.Now().Add(p.cfg.RouteTTL),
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

func (p *Proxy) handleStream(ctx context.Context, stream transport.Stream, session transport.Session) {
	open, err := tunnel.ReadFrame(stream)
	if err != nil {
		_ = stream.Close()
		return
	}

	if open.Type == tunnel.TypeHello {
		if mux, ok := session.(transport.Multiplexed); ok && open.SrcNode != 0 {
			nodeType := string(open.Payload)
			p.mu.Lock()
			if nodeType == types.NodeTypeEmbed {
				p.sessionPeers[session] = sessionPeer{id: open.SrcNode, embed: true}
			} else {
				delete(p.sessionPeers, session)
			}
			p.mu.Unlock()
			_ = mux
		}
		_ = tunnel.WriteFrame(stream, tunnel.Frame{
			Type:    tunnel.TypeHelloAck,
			SrcNode: p.cfg.NodeID,
		})
		_ = stream.Close()
		if mux, ok := session.(transport.Multiplexed); ok && open.SrcNode != 0 {
			// The manager uses the mesh only for optional wake-up notices. It
			// must not become a routable peer, probe target, or topology node.
			if string(open.Payload) == types.NodeTypeMgr {
				p.mu.Lock()
				old := p.links[open.SrcNode]
				if cancel := p.probeCancels[open.SrcNode]; cancel != nil {
					cancel()
				}
				delete(p.links, open.SrcNode)
				delete(p.probeCancels, open.SrcNode)
				delete(p.edges, open.SrcNode)
				p.mu.Unlock()
				if old != nil && old != mux {
					_ = old.Close()
				}
				return
			}
			edge := string(open.Payload) == types.NodeTypeEmbed
			p.mu.Lock()
			old := p.links[open.SrcNode]
			if cancel := p.probeCancels[open.SrcNode]; cancel != nil {
				cancel()
			}
			probeCtx, probeCancel := context.WithCancel(ctx)
			p.probeCancels[open.SrcNode] = probeCancel
			p.links[open.SrcNode] = mux
			if edge {
				p.edges[open.SrcNode] = true
			}
			p.mu.Unlock()
			if old != nil && old != mux {
				_ = old.Close()
			}
			if edge {
				p.seedCost(open.SrcNode, Candidate{Cost: 1})
			}
			// 入站链路同样是双向可用的；本节点也要在这条链路上
			// 主动探测，维护 self -> peer 这个方向。
			probeStore := p.cfg.Matrix
			if p.cfg.Local != nil {
				probeStore = p.cfg.Local
			}
			if probeStore != nil {
				go probe.NewDynamic(mux, p.cfg.NodeID, open.SrcNode, probeStore, p.probeInt).Run(probeCtx)
			}
			p.routeMu.Lock()
			p.routes = make(map[uint32]routeEntry)
			p.routeMu.Unlock()
		}
		return
	}
	if open.Type == tunnel.TypePing {
		if open.DstNode == p.cfg.NodeID || open.DstNode == 0 {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{
				Type:    tunnel.TypePong,
				Session: open.Session,
				Payload: open.Payload,
			})
			_ = stream.Close()
			return
		}
		p.forwardFrame(ctx, stream, open)
		return
	}
	if open.Type == tunnel.TypeNodeNotice {
		if open.DstNode == p.cfg.NodeID || open.DstNode == 0 {
			if p.cfg.OnNodeNotice != nil {
				p.cfg.OnNodeNotice()
			}
			_ = stream.Close()
			return
		}
		p.forwardFrame(ctx, stream, open)
		return
	}
	if open.Type == tunnel.TypeControl {
		p.forwardFrame(ctx, stream, open)
		return
	}
	if open.Type != tunnel.TypeOpen {
		_ = stream.Close()
		return
	}
	if open.Flags&tunnel.FlagNodeCall != 0 {
		p.mu.Lock()
		peer, hasPeer := p.sessionPeers[session]
		p.mu.Unlock()
		if hasPeer && peer.embed && (open.SrcNode == 0 || open.SrcNode != peer.id) {
			_ = stream.Close()
			return
		}
	}
	p.handleClientOpen(ctx, stream, open)
}

func (p *Proxy) nextHopLink(dst uint32) (transport.Linker, error) {
	if graph := p.currentGraph(); graph != nil {
		path, _, err := graph.ShortestPathAvoiding(p.cfg.NodeID, dst, p.drainedSnapshot())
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

// handleClientOpen 处理客户端或上游 peer 送来的 OPEN 帧。
// TTL 为 0 的逐跳帧先补满，再按源路由转发或投递给本机服务。
func (p *Proxy) handleClientOpen(ctx context.Context, conn io.ReadWriteCloser, open tunnel.Frame) {
	nodeCall := open.Flags&tunnel.FlagNodeCall != 0
	if open.Flags&tunnel.FlagHopByHop != 0 && open.TTL == 0 {
		open.TTL = topology.MaxHops
	}

	if open.DstNode == p.cfg.NodeID {
		if nodeCall {
			// Embed node calls are delivered by the destination embed, never by
			// a proxy's external-service listener.
			_ = conn.Close()
			return
		}
		p.serveLocal(ctx, conn, open)
		return
	}
	if p.isDrained(open.DstNode) {
		if nodeCall {
			_ = conn.Close()
			return
		}
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		_ = conn.Close()
		return
	}
	// 进入本节点时，源路由首跳就是本节点，说明本节点是中间跳。
	isTransit := len(open.HopList) > 1 && open.HopList[0] == p.cfg.NodeID
	blocked := map[uint32]bool{}
	var stream transport.Stream
	var nextHop uint32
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
		// Record the actual proxy path as the OPEN traverses the overlay.
		// It is telemetry-only; forwarding still uses HopList.
		if len(open.Path) == 0 || open.Path[len(open.Path)-1] != p.cfg.NodeID {
			if len(open.Path) < 64 {
				open.Path = append(open.Path, p.cfg.NodeID)
			}
		}
		if err := tunnel.WriteFrame(s, open); err != nil {
			_ = s.Close()
			if len(path) > 1 {
				blocked[path[1]] = true
				continue
			}
			break
		}
		// 只有处于源路由中间跳的节点才计为转发；源节点直接
		// 发往目的节点属于直连，不算 relay。
		if isTransit {
			p.relayed.Add(1)
		}
		stream = s
		if len(path) > 1 {
			nextHop = path[1]
		} else {
			nextHop = open.DstNode
		}
		break
	}
	if stream == nil {
		if nodeCall {
			_ = conn.Close()
			return
		}
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type:    tunnel.TypeRst,
			Session: open.Session,
		})
		_ = conn.Close()
		return
	}
	defer stream.Close()
	defer conn.Close()
	start := p.clock.Now()
	startMono := time.Now()
	outBytes, inBytes, reason := bridgeStats(conn, stream,
		func(n int) {
			if p.cfg.Traffic != nil {
				if open.SrcNode != 0 {
					p.cfg.Traffic.Add(trafficstats.DirIn, open.SrcNode, p.cfg.NodeID, 1, uint64(n))
				}
				if nextHop != 0 {
					p.cfg.Traffic.Add(trafficstats.DirOut, p.cfg.NodeID, nextHop, 1, uint64(n))
				}
			}
		},
		func(n int) {
			if p.cfg.Traffic != nil {
				if nextHop != 0 {
					p.cfg.Traffic.Add(trafficstats.DirIn, nextHop, p.cfg.NodeID, 1, uint64(n))
				}
				if open.SrcNode != 0 {
					p.cfg.Traffic.Add(trafficstats.DirOut, p.cfg.NodeID, open.SrcNode, 1, uint64(n))
				}
			}
		},
	)
	if !nodeCall {
		p.recordSession(open, start, startMono, inBytes, outBytes, reason)
	}
}

func (p *Proxy) forwardFrame(ctx context.Context, stream transport.Stream, open tunnel.Frame) {
	if open.Flags&tunnel.FlagHopByHop != 0 {
		if open.TTL == 0 {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{
				Type:    tunnel.TypeRst,
				Session: open.Session,
			})
			_ = stream.Close()
			return
		}
		link, err := p.nextHopLink(open.DstNode)
		if err != nil || link == nil {
			_ = tunnel.WriteFrame(stream, tunnel.Frame{
				Type:    tunnel.TypeRst,
				Session: open.Session,
			})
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
		_ = tunnel.WriteFrame(stream, tunnel.Frame{
			Type:    tunnel.TypeRst,
			Session: open.Session,
		})
		_ = stream.Close()
		return
	}
	open.Hops++
	open.TTL--
	next := open.HopList[open.Hops]
	link := p.linkFor(next)
	if link == nil {
		_ = tunnel.WriteFrame(stream, tunnel.Frame{
			Type:    tunnel.TypeRst,
			Session: open.Session,
		})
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
	probeDefault := p.cfg.ProbeInterval
	if probeDefault <= 0 {
		probeDefault = p.probeInt.Duration()
	}
	pathDefault := p.cfg.PathProbeInterval
	logWarn := func(raw string, err error) {
		log.Printf("proxy config %q: %v", raw, err)
	}
	config.WatchSeconds(ctx, p.cfg.ConfigStore, types.ConfigProbeIntervalSecond, probeDefault, func(d time.Duration) {
		p.probeInt.Set(d)
		if p.reporter != nil {
			p.reporter.SetInterval(d)
		}
	}, logWarn)
	config.WatchSeconds(ctx, p.cfg.ConfigStore, types.ConfigPathProbeIntervalSecond, pathDefault, func(d time.Duration) {
		p.pathInt.Set(d)
	}, logWarn)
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
		Type:    tunnel.TypePing,
		Session: uint64(time.Now().UnixNano()),
		SrcNode: p.cfg.NodeID,
		DstNode: dst,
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
	port, err := tunnel.ParsePort(open.Payload)
	if err != nil || p.cfg.LocalDial == nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type:    tunnel.TypeRst,
			Session: open.Session,
		})
		_ = conn.Close()
		return
	}
	local, err := p.cfg.LocalDial(port)
	if err != nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type:    tunnel.TypeRst,
			Session: open.Session,
		})
		_ = conn.Close()
		return
	}
	if err := tunnel.WriteFrame(local, open); err != nil {
		_ = local.Close()
		_ = conn.Close()
		return
	}
	bridge(conn, local)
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
	ab := &countingWriter{
		w:       a,
		onWrite: onOut,
	}
	ba := &countingWriter{
		w:       b,
		onWrite: onIn,
	}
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
	if cancel := p.probeCancels[id]; cancel != nil {
		cancel()
		delete(p.probeCancels, id)
	}
	delete(p.links, id)
	delete(p.linkMeta, id)
	delete(p.edges, id)
	delete(p.pending, id)
	p.mu.Unlock()
	if link != nil {
		_ = link.Close()
	}
}
