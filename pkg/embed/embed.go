package embed

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/controlclient"
	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Public configuration aliases. They let an embedding application declare
// gateway capabilities without importing CloudNet's internal packages.
type ServiceCapability = types.ServiceCapability
type PortRange = types.PortRange
type AccessCapability = types.AccessCapability
type EgressPolicy = types.EgressPolicy
type EmbedList = model.EmbedList
type EmbedInfo = model.EmbedInfo
type EmbedTopologySnapshot = model.EmbedTopologySnapshot

// SessionIDInfo describes the external ingress that creates a business
// SessionID. It is passed to an optional Config.SessionIDGenerator.
type SessionIDInfo struct {
	NodeID       uint32
	Protocol     string
	CapabilityID string
	Port         uint16
	Remote       string
	Time         time.Time
}

// Config 将 SDK 指向代理的 internalTraffic 入口。
type Config struct {
	// NodeID 是 Dial 调用的目的节点 ID。
	NodeID uint32
	// Name 是注册到节点列表的可读名称；为空时使用 embed-<SelfNodeID>。
	Name string
	// Description 是节点目录中的可读说明，最多 256 个字符。
	Description string
	// TagList 是业务自定义标签；与已删除的路由 labels 无关。
	TagList []string
	// Region 是节点目录中声明的区域。
	Region string
	// NodeIDFile 是 mgr 在 join 时分配的节点 ID 文件；SelfNodeID 为零时读取。
	NodeIDFile string
	// ExternalTraffic 声明本 embed 作为网关可承接的网外能力。
	// 非空时 SDK 会在进程内启动网关，复用同一条 EdgeLink。
	ExternalTraffic []ServiceCapability
	// InternalTraffic 声明本 embed 的网中访问能力。
	InternalTraffic []AccessCapability
	// EgressPolicy 限制 embed 网关 CONNECT 的网外出口目标。
	EgressPolicy EgressPolicy
	// SelfNodeID 是 embed 自己的节点 ID；Listen 时用作 owner 和源节点。
	SelfNodeID uint32
	// GatewayNodeID 是 Listen/CONNECT 要访问的网关节点 ID。
	GatewayNodeID uint32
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
	// ControlToken 是 mgr 在 join 时签发的节点控制 token。明文只在 join
	// 响应出现一次；节点只保存并使用它，mgr 只保存哈希。
	ControlToken string
	// ControlTokenFile 是节点控制 token 文件路径；ControlToken 为空时读取。
	ControlTokenFile string
	// ControlInterval 是同步 management 快照的间隔；为 0 时使用 mgr 下发的值或 10 秒。
	ControlInterval time.Duration
	// StateDB 是节点本地控制/统计 outbox SQLite；为空时使用 token 同目录 node-state.db。
	StateDB string
	// Prefix 是 KV 的键前缀；为空时使用 types.DefaultPrefix。
	Prefix string
	// ProbeInterval 是 embed 对 proxy 的探测间隔；为 0 时用 probe.DefaultInterval。
	ProbeInterval time.Duration
	// Now 是报文时间戳的墙钟时间源。为 nil 时使用 time.Now。
	Now func() time.Time
	// Telemetry 可选地记录逐会话详情（延迟分位、路径、流量）；
	// gateway 节点使用它，并在后台定期落 SQLite。
	Telemetry *sessiontelemetry.Recorder
	// ManagerURL 是管理服务地址；设置后已结束的逐会话详情会推送到
	// POST {ManagerURL}/cloudnet/node/api/v1/session-telemetry/report 的请求信封。为空时只保留节点本地库。
	ManagerURL string
	// TelemetryDB 是节点本地逐会话 SQLite 路径；设置且 Telemetry 为空时
	// SDK 会自行打开它。
	TelemetryDB string
	// SessionIDGenerator optionally assigns the business SessionID when an
	// external connection is accepted. Returning zero uses the default ID.
	SessionIDGenerator func(SessionIDInfo) uint64
}

// Node 是 embed SDK 客户端。
type Node struct {
	cfg Config

	mu        sync.Mutex
	link      transport.Multiplexed
	proxyID   uint32
	listeners map[string]*listener
	packets   map[string]*packetListener
	nodeLn    *nodeListener

	matrix     *matrix.Store
	probeInt   *probe.Interval
	reporter   *matrix.Reporter
	runCtx     context.Context
	runCancel  context.CancelFunc
	linkCancel context.CancelFunc
	runWG      sync.WaitGroup
	closing    bool

	ownedTelemetry *sessiontelemetry.Store
	controlClient  *controlclient.Client
	controlStore   *controlstore.Store
	controlToken   string
	kv             matrix.KV
	sessionStats   *sessionstats.Collector
	gatewayMu      sync.Mutex
	gateway        *gatewayRunner
	connectMu      sync.Mutex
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
	if err := normalizeEmbedCatalog(&cfg); err != nil {
		return nil, err
	}
	if cfg.SelfNodeID == 0 && strings.TrimSpace(cfg.ManagerURL) != "" {
		if err := loadEmbedNodeID(&cfg); err != nil {
			return nil, err
		}
	}
	if cfg.Matrix == nil {
		cfg.Matrix = matrix.New()
	}
	if cfg.Prefix == "" {
		cfg.Prefix = types.DefaultPrefix
	}
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = probe.DefaultInterval
	}
	if len(listenServices(cfg.ExternalTraffic)) > 0 && cfg.GatewayNodeID == 0 && cfg.SelfNodeID != 0 {
		cfg.GatewayNodeID = cfg.SelfNodeID
	}
	var controlStore *controlstore.Store
	var control *controlclient.Client
	var controlToken string
	if strings.TrimSpace(cfg.ManagerURL) != "" {
		if cfg.SelfNodeID == 0 {
			return nil, fmt.Errorf("self node id is required when ManagerURL is configured")
		}
		controlToken = strings.TrimSpace(cfg.ControlToken)
		tokenFile := cfg.ControlTokenFile
		if controlToken == "" {
			if tokenFile == "" {
				return nil, fmt.Errorf("control token or control token file is required")
			}
			raw, err := os.ReadFile(tokenFile)
			if err != nil {
				return nil, fmt.Errorf("read control token: %w", err)
			}
			controlToken = strings.TrimSpace(string(raw))
		}
		stateDB := cfg.StateDB
		if stateDB == "" {
			if tokenFile != "" {
				stateDB = filepath.Join(filepath.Dir(tokenFile), "node-state.db")
			} else {
				stateDB = "node-state.db"
			}
		}
		var err error
		controlStore, err = controlstore.Open(stateDB)
		if err != nil {
			return nil, fmt.Errorf("embed control db: %w", err)
		}
		name, err := registrationName(cfg)
		if err != nil {
			_ = controlStore.Close()
			return nil, err
		}
		scheme, err := registrationScheme(cfg)
		if err != nil {
			_ = controlStore.Close()
			return nil, err
		}
		reg := model.NodeRegistration{
			ID:          name,
			Index:       cfg.SelfNodeID,
			Type:        types.NodeTypeEmbed,
			Region:      cfg.Region,
			Description: cfg.Description,
			TagList:     append([]string(nil), cfg.TagList...),
			Inner:       model.Inner{Scheme: scheme},
			Service:     append([]types.ServiceCapability(nil), cfg.ExternalTraffic...),
			Access:      append([]types.AccessCapability(nil), cfg.InternalTraffic...),
		}
		interval := cfg.ControlInterval
		if interval <= 0 {
			interval = 10 * time.Second
		}
		control = controlclient.New(controlclient.Config{
			BaseURL:      cfg.ManagerURL,
			Token:        controlToken,
			Node:         reg,
			SyncInterval: interval,
			EdgeTTL: time.Duration(controlproto.EdgeTTLSeconds(
				int(cfg.ProbeInterval/time.Second))) * time.Second,
			Outbox: controlStore,
		})
	}
	var ownedTelemetry *sessiontelemetry.Store
	if cfg.Telemetry == nil && cfg.TelemetryDB != "" {
		st, err := sessiontelemetry.OpenStore(cfg.TelemetryDB)
		if err != nil {
			if controlStore != nil {
				_ = controlStore.Close()
			}
			return nil, fmt.Errorf("embed telemetry db: %w", err)
		}
		cfg.Telemetry = sessiontelemetry.NewRecorderForNode(st, cfg.SelfNodeID, cfg.Now)
		ownedTelemetry = st
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := &Node{
		cfg:            cfg,
		listeners:      make(map[string]*listener),
		packets:        make(map[string]*packetListener),
		matrix:         cfg.Matrix,
		probeInt:       probe.NewInterval(cfg.ProbeInterval),
		runCtx:         ctx,
		runCancel:      cancel,
		ownedTelemetry: ownedTelemetry,
		controlClient:  control,
		controlStore:   controlStore,
		controlToken:   controlToken,
	}
	if control != nil {
		n.kv = control
	}
	if n.kv != nil && cfg.SelfNodeID != 0 {
		n.sessionStats = sessionstats.NewCollector(cfg.SelfNodeID)
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			sessionstats.RunFlusher(n.runCtx, n.sessionStats, n.kv, cfg.Prefix)
		}()
	}
	if n.ownedTelemetry != nil {
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			sessiontelemetry.RunPruner(n.runCtx, n.ownedTelemetry, time.Hour)
		}()
	}
	if n.controlClient != nil {
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			if err := n.controlClient.Run(n.runCtx); err != nil && n.runCtx.Err() == nil {
				log.Printf("embed control sync: %v", err)
			}
		}()
	}
	n.startObservers()
	if n.cfg.Telemetry != nil {
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			n.cfg.Telemetry.Run(n.runCtx, 2*time.Second)
		}()
	}
	if n.cfg.ManagerURL != "" && n.cfg.Telemetry != nil {
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			n.publishTelemetry()
		}()
	}
	if n.cfg.TLSClient != nil {
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			n.maintainGatewayLink()
		}()
	}
	return n, nil
}

// startObservers 启动 Node 级矩阵上报和探测间隔配置监听。它们在多次
// EdgeLink 重连之间保持唯一，避免重复租约和 goroutine。
func (n *Node) startObservers() {
	if n.kv != nil && n.cfg.SelfNodeID != 0 && n.matrix != nil {
		n.reporter = matrix.NewReporter(n.kv, n.cfg.Prefix, n.cfg.SelfNodeID, n.matrix, n.cfg.ProbeInterval)
		n.runWG.Add(1)
		go func() {
			defer n.runWG.Done()
			n.reporter.Run(n.runCtx)
		}()
	}
	if n.kv != nil {
		store := config.New(n.kv, n.cfg.Prefix)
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
		return probe.DefaultInterval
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
	nodeLn := n.nodeLn
	n.nodeLn = nil
	ownedTelemetry := n.ownedTelemetry
	n.ownedTelemetry = nil
	controlStore := n.controlStore
	n.controlStore = nil
	n.proxyID = 0
	n.mu.Unlock()
	if n.runCancel != nil {
		n.runCancel()
	}
	n.closeGateway()
	if linkCancel != nil {
		linkCancel()
	}
	for _, l := range listeners {
		_ = l.Close()
	}
	for _, l := range packets {
		_ = l.Close()
	}
	if nodeLn != nil {
		_ = nodeLn.Close()
	}
	if link != nil {
		_ = link.Close()
	}
	// 等探测/上报协程退出，确保 Reporter/Pending 上传在本地库关闭前完成。
	n.runWG.Wait()
	if controlStore != nil {
		_ = controlStore.Close()
	}
	if ownedTelemetry != nil {
		_ = ownedTelemetry.Close()
	}
	return nil
}
