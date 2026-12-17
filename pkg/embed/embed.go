package embed

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/backend"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Config 将 SDK 指向代理的 internalTraffic 入口。
type Config struct {
	// NodeID 是 Dial 调用的目的节点 ID。
	NodeID uint32
	// Name 是注册到节点列表的可读名称；为空时使用 embed-<SelfNodeID>。
	Name string
	// SelfNodeID 是 embed 自己的节点 ID；Listen 时用作 owner 和源节点。
	SelfNodeID uint32
	// EndpointNodeID 是 Listen/CONNECT 要访问的 endpoint 节点 ID。
	EndpointNodeID uint32
	// ProxyIngress 是本地代理入口地址。
	ProxyIngress string
	// ProxyIngresses 是额外的首跳候选地址。
	ProxyIngresses []string
	// ProxyTransport 是 embed 到 proxy 的常驻链路协议：quic（默认）、tcp 或 ws。
	// tcp/ws 会建立一条 CNMUX 多流会话，供 Listen 反向投递复用。
	ProxyTransport string
	// TLSClient 连接 proxy internalTraffic TCP 监听时使用的 mTLS 配置。
	TLSClient *tls.Config
	// SessionSink 可选地接收会话遥测数据。
	SessionSink session.Sink
	// Matrix 是 embed 自己的有向链路测量表。为 nil 时内部创建。
	Matrix *matrix.Store
	// KV 可选地让 embed 把本节点的 topology/matrix/{from}/{to} 发布到 etcd。
	// 为 nil 时只在内存中测量，不参与全局拓扑。
	KV matrix.KV
	// EtcdEndpoints 非空且 KV 为 nil 时，SDK 自己建立 etcd 连接并发布拓扑。
	// 调用方仍然可以用 KV 注入自定义后端；两者同时设置时 KV 优先。
	EtcdEndpoints []string
	// EtcdCAFile/EtcdCertFile/EtcdKeyFile/EtcdUsername/EtcdPassword 是
	// SDK 自建 etcd 连接时的认证参数。
	EtcdCAFile   string
	EtcdCertFile string
	EtcdKeyFile  string
	EtcdUsername string
	EtcdPassword string
	// Registry 可选地注入节点注册表。自有 etcd backend 打开后会自动使用它。
	Registry registry.Registry
	// Prefix 是 KV 的键前缀；为空时使用 types.DefaultPrefix。
	Prefix string
	// ProbeInterval 是 embed 对 proxy 的探测间隔；为 0 时用 5 秒。
	ProbeInterval time.Duration
	// Now 是报文时间戳的墙钟时间源。为 nil 时使用 time.Now。
	Now func() time.Time
}

// Node 是 embed SDK 客户端。
type Node struct {
	cfg Config

	mu        sync.Mutex
	link      transport.Multiplexed
	proxyID   uint32
	listeners map[string]*listener
	packets   map[string]*packetListener

	matrix     *matrix.Store
	probeInt   *probe.Interval
	reporter   *matrix.Reporter
	runCtx     context.Context
	runCancel  context.CancelFunc
	linkCancel context.CancelFunc
	runWG      sync.WaitGroup
	closing    bool

	ownedBackend backend.Backend
	registration registry.Registration
}

// New 创建 embed SDK 客户端。
func New(cfg Config) (*Node, error) {
	if cfg.ProxyIngress == "" {
		return nil, fmt.Errorf("proxy ingress is required")
	}
	if cfg.SelfNodeID != 0 {
		if err := types.ValidateNodeID(types.NodeTypeEmbed, cfg.SelfNodeID); err != nil {
			return nil, err
		}
	}
	if err := validateEmbedName(cfg.Name); err != nil {
		return nil, err
	}
	if cfg.Matrix == nil {
		cfg.Matrix = matrix.New()
	}
	if cfg.Prefix == "" {
		cfg.Prefix = types.DefaultPrefix
	}
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = 5 * time.Second
	}
	var owned backend.Backend
	if cfg.KV == nil && len(cfg.EtcdEndpoints) > 0 {
		be, err := backend.Open(context.Background(), backend.Config{
			Type:      "etcd",
			Endpoints: cfg.EtcdEndpoints,
			Prefix:    cfg.Prefix,
			CAFile:    cfg.EtcdCAFile,
			CertFile:  cfg.EtcdCertFile,
			KeyFile:   cfg.EtcdKeyFile,
			Username:  cfg.EtcdUsername,
			Password:  cfg.EtcdPassword,
		})
		if err != nil {
			return nil, fmt.Errorf("embed etcd: %w", err)
		}
		hctx, hcancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = be.Health(hctx)
		hcancel()
		if err != nil {
			_ = be.Close()
			return nil, fmt.Errorf("embed etcd health: %w", err)
		}
		cfg.KV = be.Config()
		owned = be
	}
	if cfg.Registry == nil && owned != nil {
		cfg.Registry = owned.Registry()
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{
		cfg:          cfg,
		listeners:    make(map[string]*listener),
		packets:      make(map[string]*packetListener),
		matrix:       cfg.Matrix,
		probeInt:     probe.NewInterval(cfg.ProbeInterval),
		runCtx:       ctx,
		runCancel:    cancel,
		ownedBackend: owned,
	}
	if err := n.register(ctx); err != nil {
		cancel()
		if owned != nil {
			_ = owned.Close()
		}
		return nil, err
	}
	n.startObservers()
	return n, nil
}

// startObservers 启动 Node 级矩阵上报和探测间隔配置监听。它们在多次
// EdgeLink 重连之间保持唯一，避免重复租约和 goroutine。
func (n *Node) startObservers() {
	if n.cfg.KV != nil && n.cfg.SelfNodeID != 0 && n.matrix != nil {
		n.reporter = matrix.NewReporter(n.cfg.KV, n.cfg.Prefix, n.cfg.SelfNodeID, n.matrix, n.cfg.ProbeInterval)
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			n.reporter.Run(n.runCtx)
		}()
	}
	if n.cfg.KV != nil {
		store := config.New(n.cfg.KV, n.cfg.Prefix)
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			config.WatchSeconds(n.runCtx, store, types.ConfigProbeIntervalSecond, n.cfg.ProbeInterval, func(d time.Duration) {
				n.probeInt.Set(d)
				if n.reporter != nil {
					n.reporter.SetInterval(d)
				}
			}, func(raw string, err error) {
				log.Printf("embed probe config %q: %v", raw, err)
			})
		}()
	}
}

// ProbeInterval 返回当前探测与矩阵发布间隔。
func (n *Node) ProbeInterval() time.Duration {
	if n.probeInt == nil {
		return 5 * time.Second
	}
	return n.probeInt.Duration()
}

// Dial 打开到 nodeID:port 的可靠 overlay 连接。
func (n *Node) Dial(ctx context.Context, nodeID uint32, port uint16) (net.Conn, error) {
	if n.cfg.ProxyIngress == "" {
		return nil, fmt.Errorf("proxy ingress is not configured")
	}
	conn, err := n.dialProxy(ctx, n.cfg.ProxyIngress)
	if err != nil {
		return nil, err
	}
	open := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: uint64(time.Now().UnixNano()),
		DstNode: nodeID,
		Payload: tunnel.PortPayload(port),
	}
	if err := tunnel.WriteFrame(conn, open); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// dialProxy 连接代理入口；配置 TLSClient 时走 mTLS。
func (n *Node) dialProxy(ctx context.Context, addr string) (net.Conn, error) {
	d := &net.Dialer{}
	if n.cfg.TLSClient == nil {
		return d.DialContext(ctx, "tcp", addr)
	}
	td := &tls.Dialer{
		Config:    n.cfg.TLSClient,
		NetDialer: d,
	}
	return td.DialContext(ctx, "tcp", addr)
}

// Close 释放 SDK 资源。
func (n *Node) Close() error {
	n.mu.Lock()
	n.closing = true
	link := n.link
	n.link = nil
	linkCancel := n.linkCancel
	n.linkCancel = nil
	listeners := n.listeners
	n.listeners = make(map[string]*listener)
	packets := n.packets
	n.packets = make(map[string]*packetListener)
	owned := n.ownedBackend
	n.ownedBackend = nil
	registration := n.registration
	n.registration = nil
	n.proxyID = 0
	n.mu.Unlock()
	if n.runCancel != nil {
		n.runCancel()
	}
	if linkCancel != nil {
		linkCancel()
	}
	for _, l := range listeners {
		_ = l.Close()
	}
	for _, l := range packets {
		_ = l.Close()
	}
	if link != nil {
		_ = link.Close()
	}
	// 等探测/上报协程退出，确保 Reporter 能在 etcd 客户端关闭前
	// Revoke 租约，避免只能等 TTL 自动清理。
	n.runWG.Wait()
	if registration != nil {
		_ = registration.Close()
	}
	if owned != nil {
		_ = owned.Close()
	}
	return nil
}
