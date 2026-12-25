package gateway

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
	"github.com/danielrqzeng/cloudnet/internal/trafficstats"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Config 包含端点的全部启动选项。
type Config struct {
	// InternalTCP 是 internalTraffic 中 tcp/in|both 展开后的监听地址。
	InternalTCP []string
	// InternalQUIC 是 internalTraffic 中 quic/in|both 展开后的监听地址。
	InternalQUIC []string
	// InternalWS 是 internalTraffic 中 ws/in|both 展开后的监听地址。
	InternalWS []string
	// MeshServerTLS 是网中监听器使用的 mTLS 配置。
	MeshServerTLS *tls.Config
	// NodeID 是 网关在代理拓扑中的节点 ID。
	// 启用 EdgeLink 时必填。
	NodeID uint32
	// Services 是 externalTraffic 声明的网外能力，供 embed 申请租约。
	Services []types.ServiceCapability
	// EgressPolicy 限制 out 方向 CONNECT 可访问的目标。
	EgressPolicy types.EgressPolicy
	// TLSClient 是向代理 QUIC 数据面拨号时使用的 mTLS 配置。
	TLSClient *tls.Config
	// Clock 提供同步的墙钟时间戳。
	Clock clock.Clock
	// KV 用于发布本节点的有向链路测量；为 nil 时不发布。
	KV matrix.KV
	// Prefix 是控制面键前缀。
	Prefix string
	// ProbeInterval 是 EdgeLink 探测与 stats 发布间隔；为 0 时使用 5 秒。
	ProbeInterval time.Duration
	// Matrix 保存本节点观测到的有向边。
	Matrix *matrix.Store
	// Traffic 累计本节点 5 分钟流量；为 nil 时不统计。
	Traffic *trafficstats.Collector
	// SessionStats 按会话创建桶统计本节点终端的会话流量；为 nil 时不统计。
	SessionStats *sessionstats.Collector
	// IngressHandler 接管带 FlagIngress 的 TypeOpen 流。embed 网关
	// 使用它把外部入口流直接交给本进程业务监听器；为 nil 时按本地
	// 后端端口投递。
	IngressHandler func(stream transport.Stream, open tunnel.Frame)
	// NodeCallHandler 接管带 FlagNodeCall 的 TypeOpen 流。它直接交给
	// embed SDK 的节点监听器，不经过外部服务监听器。
	NodeCallHandler func(stream transport.Stream, open tunnel.Frame)
	// Telemetry 记录本 网关入口会话的逐会话详情；为 nil 时不记录。
	Telemetry *sessiontelemetry.Recorder
	// TelemetryHandler 接收 embed 目标回报的对端延迟与路径。
	TelemetryHandler func(report *tunnel.TelemetryReport)
	// SessionIDGenerator optionally supplies the business session ID when an
	// external connection is accepted. Returning zero uses the default
	// nodeID+48-bit random generator.
	SessionIDGenerator func(SessionIDInfo) uint64
	// OnNodeNotice is called when the manager sends a fast sync hint through
	// the EdgeLink. Synchronization remains driven by polling, so dropping a
	// notice is safe.
	OnNodeNotice func()
}

// SessionIDInfo describes the external ingress that is creating a session.
type SessionIDInfo struct {
	NodeID       uint32
	Protocol     string
	CapabilityID string
	Port         uint16
	Remote       string
	Time         time.Time
}

// Engine 是本地接入代理。它通过 internalTraffic 监听器接收
// 代理反向打开的流，并把流投递到本机后端服务。
type Engine struct {
	cfg   Config
	clock clock.Clock

	deliveryMu sync.Mutex
	deliveries map[uint64]*udpDelivery

	reliableMu sync.Mutex
	reliable   map[uint64]*reliableSession

	edgeMu     sync.Mutex
	edges      map[string]*edgeLink
	edgeTarget map[string]uint32
	pending    map[string]struct{}

	// leases 管理 embed 通过 LISTEN 激活的外部监听器。
	leases *leaseManager
	// ingressSeq 为 FlagIngress 流生成会话 ID。
	ingressSeq uint64
	// ctx 是 Run 的生命周期上下文，UDP ingress 创建流时使用。
	ctx context.Context
	// probeInt 是 EdgeLink 探测和矩阵上报的可热更新间隔。
	probeInt *probe.Interval
	// udpMu/udpFlows 按「租约 + 客户端地址」维护 UDP 入口流。
	udpMu    sync.Mutex
	udpFlows map[string]*udpFlow

	drainMu     sync.RWMutex
	draining    bool
	drainDone   chan struct{}
	drainCancel context.CancelFunc
	started     chan struct{}
	startOnce   sync.Once

	// listenersMu 保护由 Run 启动的 mesh 监听器，drain 到点统一关闭。
	listenersMu sync.Mutex
	listeners   []transport.Listener
	sessionsMu  sync.Mutex
	sessions    map[transport.Session]struct{}
}

// meshListenerGroup 把同一协议的多个监听地址归为一组。
type meshListenerGroup struct {
	protocol string
	addrs    []string
}

// New 根据配置创建 Engine。
func New(cfg Config) *Engine {
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = probe.DefaultInterval
	}
	if cfg.Prefix == "" {
		cfg.Prefix = types.DefaultPrefix
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.System{}
	}
	e := &Engine{
		clock:      clk,
		cfg:        cfg,
		deliveries: make(map[uint64]*udpDelivery),
		reliable:   make(map[uint64]*reliableSession),
		edges:      make(map[string]*edgeLink),
		edgeTarget: make(map[string]uint32),
		pending:    make(map[string]struct{}),
		udpFlows:   make(map[string]*udpFlow),
		drainDone:  make(chan struct{}),
		started:    make(chan struct{}),
		sessions:   make(map[transport.Session]struct{}),
		probeInt:   probe.NewInterval(cfg.ProbeInterval),
	}
	e.leases = newLeaseManager(cfg.Services, cfg.EgressPolicy, 60*time.Second, 20*time.Second, clk)
	e.leases.onTCP = func(ls *lease, conn net.Conn) {
		e.forwardIngress(ls, conn)
	}
	e.leases.onUDP = func(ls *lease, pc net.PacketConn) {
		go e.readUDPLease(ls, pc)
	}
	return e
}

// ProbeInterval 返回当前探测和矩阵上报间隔。
func (e *Engine) ProbeInterval() time.Duration {
	if e.probeInt == nil {
		return probe.DefaultInterval
	}
	return e.probeInt.Duration()
}

// SetClock 替换端点的墙钟时间源。
func (e *Engine) SetClock(clk clock.Clock) {
	if clk != nil {
		e.clock = clk
	}
}

// newSessionID returns the business session ID for a new external ingress.
func (e *Engine) newSessionID(ls *lease, protocol, remote string, at time.Time) uint64 {
	if e.cfg.SessionIDGenerator != nil {
		if id := e.cfg.SessionIDGenerator(SessionIDInfo{
			NodeID: e.cfg.NodeID, Protocol: protocol, CapabilityID: ls.cap.ID,
			Port: ls.port, Remote: remote, Time: at,
		}); id != 0 {
			return id
		}
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		id := uint64(at.UnixNano()) & ((1 << 48) - 1)
		if id == 0 {
			id = 1
		}
		return (uint64(e.cfg.NodeID) << 48) | id
	}
	id := (uint64(e.cfg.NodeID) << 48) | (binary.BigEndian.Uint64(raw[:]) & ((1 << 48) - 1))
	if id == 0 {
		return 1
	}
	return id
}

// Run 只启动 internalTraffic 的网中监听器和 EdgeLink。
// externalTraffic 是网外能力声明；启动时不绑定，embed LISTEN 后由 leaseManager 绑定。
func (e *Engine) Run(ctx context.Context) error {
	e.ctx = ctx
	e.startOnce.Do(func() { close(e.started) })
	if e.cfg.KV != nil {
		go drain.NewWatcher(e.cfg.KV, e.cfg.Prefix, time.Second, e.applyDrain).Run(ctx)
	}
	if e.probeInt == nil {
		e.probeInt = probe.NewInterval(e.cfg.ProbeInterval)
	}
	var reporter *matrix.Reporter
	if e.cfg.KV != nil && e.cfg.Matrix != nil {
		reporter = matrix.NewReporter(e.cfg.KV, e.cfg.Prefix, e.cfg.NodeID, e.cfg.Matrix, e.probeInt.Duration())
		go reporter.Run(ctx)
	}
	if e.cfg.KV != nil {
		store := config.New(e.cfg.KV, e.cfg.Prefix)
		localDefault := e.cfg.ProbeInterval
		go config.WatchSeconds(ctx, store, types.ConfigProbeIntervalSecond, localDefault, func(d time.Duration) {
			e.probeInt.Set(d)
			if reporter != nil {
				reporter.SetInterval(d)
			}
		}, func(raw string, err error) {
			log.Printf("gateway probe config %q: %v", raw, err)
		})
	}
	go e.runEdges(ctx)
	go e.cleanupDeliveries(ctx)
	go e.cleanupReliable(ctx)
	go e.leases.cleanup(ctx)
	defer e.leases.Close()
	if (len(e.cfg.InternalTCP)+len(e.cfg.InternalQUIC)+len(e.cfg.InternalWS)) > 0 && e.cfg.MeshServerTLS == nil {
		return fmt.Errorf("internal listeners require MeshServerTLS")
	}
	groups := []meshListenerGroup{
		{protocol: types.TransportTCP, addrs: e.cfg.InternalTCP},
		{protocol: types.TransportQUIC, addrs: e.cfg.InternalQUIC},
		{protocol: types.TransportWS, addrs: e.cfg.InternalWS},
	}
	for _, group := range groups {
		tr, err := transport.For(group.protocol)
		if err != nil {
			return fmt.Errorf("gateway mesh transport %q: %w", group.protocol, err)
		}
		for _, addr := range group.addrs {
			ln, err := tr.Listen(addr, e.cfg.MeshServerTLS)
			if err != nil {
				return fmt.Errorf("gateway mesh %s %s: %w", group.protocol, addr, err)
			}
			e.listenersMu.Lock()
			e.listeners = append(e.listeners, ln)
			e.listenersMu.Unlock()
			go e.acceptMeshListener(ctx, ln)
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-e.drainDone:
		_ = ctx.Err()
		return nil
	}
}

// applyDrain updates the local drain flag and starts close/exit timers.
func (e *Engine) applyDrain(states map[uint32]drain.State) {
	state, self := states[e.cfg.NodeID]
	e.drainMu.Lock()
	if !self {
		cancel := e.drainCancel
		e.drainCancel = nil
		e.draining = false
		e.leases.SetDraining(false)
		e.drainMu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	if e.drainCancel != nil {
		e.drainMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(e.ctx)
	e.drainCancel = cancel
	e.draining = true
	e.leases.SetDraining(true)
	e.drainMu.Unlock()
	go drain.NewRunner(state, func() {
		e.closeListeners()
		e.leases.Close()
	}, func() {
		e.closeListeners()
		e.leases.Close()
		_ = drain.Delete(context.Background(), e.cfg.KV, e.cfg.Prefix, e.cfg.NodeID)
		close(e.drainDone)
	}).Run(ctx)
}

// Draining reports whether this gateway has stopped accepting new leases.
func (e *Engine) Draining() bool {
	e.drainMu.RLock()
	defer e.drainMu.RUnlock()
	return e.draining
}

func (e *Engine) closeListeners() {
	e.listenersMu.Lock()
	list := e.listeners
	e.listeners = nil
	e.listenersMu.Unlock()
	for _, ln := range list {
		_ = ln.Close()
	}
	e.sessionsMu.Lock()
	sessions := e.sessions
	e.sessions = make(map[transport.Session]struct{})
	e.sessionsMu.Unlock()
	for session := range sessions {
		_ = session.Close()
	}
}

// acceptMeshListener 接受一个网中会话，并在会话上持续接受流。
func (e *Engine) acceptMeshListener(ctx context.Context, ln transport.Listener) {
	for {
		session, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		go func(session transport.Session) {
			var handlers sync.WaitGroup
			defer func() {
				handlers.Wait()
				_ = session.Close()
			}()
			for {
				st, err := session.AcceptStream(ctx)
				if err != nil {
					return
				}
				handlers.Add(1)
				go func(st transport.Stream) {
					defer handlers.Done()
					e.handleMeshStream(st)
				}(st)
			}
		}(session)
	}
}

func (e *Engine) handleMeshStream(st transport.Stream) {
	defer st.Close()
	f, err := tunnel.ReadFrame(st)
	if err != nil {
		return
	}
	e.deliverFrame(&edgeConn{stream: st}, f)
}

func (e *Engine) deliverFrame(conn net.Conn, open tunnel.Frame) {
	port, err := tunnel.ParsePort(open.Payload)
	if err != nil {
		return
	}
	if open.Flags&tunnel.FlagSession != 0 {
		e.deliverSession(conn, port, open.Session)
		return
	}
	if open.Flags&tunnel.FlagUDP != 0 {
		e.deliverUDP(conn, port, open.Session)
		return
	}
	backend, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
	if err != nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type:    tunnel.TypeRst,
			Session: open.Session,
		})
		return
	}
	defer backend.Close()
	bridge(conn, backend)
}

type udpDelivery struct {
	// mu 保护可变的投递状态和序列统计。
	mu sync.Mutex
	// done 在投递停止时关闭。
	done chan struct{}
	// lastSeen 是最后活动时间。
	lastSeen time.Time
	// session 是 overlay 会话 ID。
	session uint64
	// port 是目的服务端口。
	port uint16
	// backend 是本地 UDP 后端套接字，通过 transport.PacketConn
	// 与具体操作系统套接字解耦。
	backend transport.PacketConn
	// active 是当前的入站代理流。
	active net.Conn
	// seen 跟踪最近收到的序列号，用于去重/重排统计。
	seen map[uint32]time.Time
	// outSeq 是下一个下行序列号。
	outSeq uint32
	// clock 提供报文时间戳和抖动到达时间。
	clock clock.Clock

	// 上行序列跟踪与抖动统计。
	upInit       bool
	upBase       uint32
	upHighest    uint32
	upReceived   uint64
	upLost       uint64
	upReordered  uint64
	upLastTS     int64
	upLastArrive int64
	upJitter     float64
}

func (d *udpDelivery) start(e *Engine, session uint64) {
	go func() {
		buf := make([]byte, 65535)
		for {
			_ = d.backend.SetReadDeadline(time.Now().Add(60 * time.Second))
			n, err := d.backend.Read(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
			d.mu.Lock()
			active := d.active
			seq := d.outSeq
			d.outSeq++
			d.mu.Unlock()
			if active == nil {
				continue
			}
			_ = tunnel.WriteFrame(active, tunnel.Frame{
				Type:    tunnel.TypeDatagram,
				Session: session,
				Seq:     seq,
				Stream:  uint32(d.clock.Now().UnixMilli()),
				Payload: buf[:n],
			})
		}
	}()
}

func (d *udpDelivery) attach(conn net.Conn) {
	d.mu.Lock()
	d.active = conn
	d.mu.Unlock()
}

func (d *udpDelivery) detach(conn net.Conn) {
	d.mu.Lock()
	if d.active == conn {
		d.active = nil
	}
	d.mu.Unlock()
}

func (d *udpDelivery) observe(seq uint32, sendMS int64) {
	now := d.clock.Now().UnixMilli()
	if !d.upInit {
		d.upInit = true
		d.upBase, d.upHighest = seq, seq
		d.upReceived = 1
	} else {
		d.upReceived++
		if seq < d.upHighest {
			d.upReordered++
		} else {
			d.upHighest = seq
		}
	}
	expected := uint64(d.upHighest-d.upBase) + 1
	if expected > d.upReceived {
		d.upLost = expected - d.upReceived
	}
	if sendMS != 0 && d.upLastTS != 0 {
		transit := now - sendMS
		prev := d.upLastArrive - d.upLastTS
		diff := transit - prev
		if diff < 0 {
			diff = -diff
		}
		d.upJitter += (float64(diff) - d.upJitter) / 16
	}
	d.upLastTS, d.upLastArrive = sendMS, now
}

func (d *udpDelivery) startStats(session uint64) {
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-d.done:
				return
			case <-ticker.C:
			}
			d.mu.Lock()
			active := d.active
			stats := tunnel.DatagramStats{
				Received:  d.upReceived,
				Lost:      d.upLost,
				Reordered: d.upReordered,
				JitterMS:  d.upJitter,
			}
			d.mu.Unlock()
			if active == nil {
				continue
			}
			_ = tunnel.WriteFrame(active, tunnel.Frame{
				Type:    tunnel.TypeDatagramStats,
				Session: session,
				Payload: tunnel.EncodeDatagramStats(stats),
			})
		}
	}()
}

func (d *udpDelivery) handle(conn net.Conn, f tunnel.Frame) {
	d.mu.Lock()
	d.lastSeen = time.Now()
	d.mu.Unlock()
	payload := f.Payload
	if f.Seq != 0 {
		d.mu.Lock()
		if d.seen == nil {
			d.seen = make(map[uint32]time.Time)
		}
		if _, ok := d.seen[f.Seq]; ok {
			d.mu.Unlock()
			return
		}
		if len(d.seen) > 4096 {
			d.seen = make(map[uint32]time.Time)
		}
		d.seen[f.Seq] = time.Now()
		d.active = conn
		d.observe(f.Seq, int64(f.Stream))
		d.mu.Unlock()
	} else {
		d.attach(conn)
	}
	_, _ = d.backend.Write(payload)
}

func (e *Engine) cleanupDeliveries(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.deliveryMu.Lock()
			for id, d := range e.deliveries {
				d.mu.Lock()
				idle := time.Since(d.lastSeen)
				d.mu.Unlock()
				if idle > 60*time.Second {
					delete(e.deliveries, id)
					close(d.done)
					_ = d.backend.Close()
				}
			}
			e.deliveryMu.Unlock()
		}
	}
}

func (e *Engine) delivery(session uint64, port uint16) *udpDelivery {
	e.deliveryMu.Lock()
	defer e.deliveryMu.Unlock()
	if d := e.deliveries[session]; d != nil {
		return d
	}
	packetTransport, err := transport.ForPacket(types.NetworkUDP)
	if err != nil {
		return nil
	}
	backend, err := packetTransport.DialPacket(context.Background(), fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil
	}
	d := &udpDelivery{
		session:  session,
		port:     port,
		backend:  backend,
		outSeq:   1,
		seen:     make(map[uint32]time.Time),
		done:     make(chan struct{}),
		lastSeen: time.Now(),
		clock:    e.clock,
	}
	e.deliveries[session] = d
	d.start(e, session)
	d.startStats(session)
	return d
}

func (e *Engine) deliverUDP(conn net.Conn, port uint16, session uint64) {
	d := e.delivery(session, port)
	if d == nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type:    tunnel.TypeRst,
			Session: session,
		})
		return
	}
	d.attach(conn)
	defer d.detach(conn)
	for {
		f, err := tunnel.ReadFrame(conn)
		if err != nil {
			return
		}
		switch f.Type {
		case tunnel.TypeDatagram:
			d.handle(conn, f)
		case tunnel.TypePing:
			_ = tunnel.WriteFrame(conn, tunnel.Frame{
				Type:    tunnel.TypePong,
				Session: session,
				Payload: f.Payload,
			})
		case tunnel.TypeRst, tunnel.TypeFin:
			return
		}
	}
}

func bridgeStats(a, b io.ReadWriteCloser, onOut, onIn func(int)) (uint64, uint64) {
	ab := &countingWriter{w: a, onWrite: onOut}
	ba := &countingWriter{w: b, onWrite: onIn}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(ab, b)
		_ = a.Close()
		_ = b.Close()
	}()
	_, _ = io.Copy(ba, a)
	_ = a.Close()
	_ = b.Close()
	<-done
	return ab.Load(), ba.Load()
}

type countingWriter struct {
	w       io.Writer
	n       atomic.Uint64
	onWrite func(int)
}

func (w *countingWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if n > 0 {
		w.n.Add(uint64(n))
		if w.onWrite != nil {
			w.onWrite(n)
		}
	}
	return n, err
}

func (w *countingWriter) Load() uint64 { return w.n.Load() }

func bridge(a, b io.ReadWriteCloser) {
	go func() {
		_, _ = io.Copy(a, b)
		_ = a.Close()
		_ = b.Close()
	}()
	_, _ = io.Copy(b, a)
	_ = a.Close()
	_ = b.Close()
}
