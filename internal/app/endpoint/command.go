package appendpoint

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/backend"
	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/logging"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/node"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/trafficstats"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/spf13/viper"
)

// Run 是 cloudnet-endpoint 的进程入口：
//  1. 解析配置文件参数并用 viper 加载 YAML；
//  2. 交给 runEndpoint 初始化 mTLS、监听器和 etcd 发现。
func Run(args []string) error {
	fs := flag.NewFlagSet(types.BinaryEndpoint, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var configFile string
	fs.StringVar(&configFile, "config", "", "YAML config file")
	fs.StringVar(&configFile, "config-file", "", "YAML config file")
	fs.StringVar(&configFile, "c", "", "YAML config file")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if configFile == "" {
		return fmt.Errorf("--config is required")
	}
	if err := configfile.Load(configFile); err != nil {
		return err
	}
	if err := logging.InitFromViper(); err != nil {
		return fmt.Errorf("init logging: %w", err)
	}
	return runEndpoint()
}

// runEndpoint 是端点运行期主体，按以下顺序初始化：
//
//  1. 强制 NTP 对时，失败即退出；
//  2. 读取 mTLS、traffic 和 etcd 配置，展开 internalTraffic 监听；
//  3. 校验监听与 etcd 所需的证书、nodeID；
//  4. 配置 etcd 注册与代理发现；
//  5. 启动数据面。
func runEndpoint() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 0. 时钟：NTP 是启动的必要条件，未配置或首次对时失败都必须退出。
	clk, err := clock.StartRequired(ctx, viper.GetString("ntpServer"),
		secondsOr(viper.GetInt64("ntpIntervalSecond"), types.DefaultNTPInterval))
	if err != nil {
		return fmt.Errorf("initial ntp sync: %w", err)
	}

	// 1. 配置与监听：externalTraffic 只做声明，internalTraffic 才展开为监听器。
	clientTLS, serverTLS, err := endpointMeshTLS()
	if err != nil {
		return err
	}
	access, err := accessCapabilities()
	if err != nil {
		return err
	}
	services, err := serviceCapabilities()
	if err != nil {
		return err
	}
	policy, err := egressPolicy()
	if err != nil {
		return err
	}
	intTCP, intQUIC, intWS, err := trafficListeners(access)
	if err != nil {
		return err
	}
	// 2. 校验：有入站监听或启用 etcd 时必须具备 mTLS 材料。
	hasMeshIn := len(intTCP)+len(intQUIC)+len(intWS) > 0
	if hasMeshIn && serverTLS == nil {
		return fmt.Errorf("internalTraffic with direction in/both requires meshCert, meshKey and meshCA")
	}
	etcdEndpoints := strings.TrimSpace(viper.GetString("etcd"))
	if etcdEndpoints == "" {
		return fmt.Errorf("etcd is required")
	}
	if clientTLS == nil {
		return fmt.Errorf("etcd discovery requires meshCert, meshKey and meshCA")
	}
	if viper.GetUint32("nodeID") == 0 {
		return fmt.Errorf("etcd discovery requires nodeID")
	}
	if err := types.ValidateNodeID(types.NodeTypeEndpoint, viper.GetUint32("nodeID")); err != nil {
		return err
	}

	// 4. 后端：注册自身，并从服务发现中寻找可用代理作为 EdgeLink 目标。
	be, err := openEndpointBackend(ctx)
	if err != nil {
		return err
	}
	defer be.Close()

	traffic := trafficstats.NewCollector(viper.GetUint32("nodeID"))
	go trafficstats.RunFlusher(ctx, traffic, be.Config(), types.DefaultPrefix, 5*time.Minute)
	sessionStats := sessionstats.NewCollector(viper.GetUint32("nodeID"))
	go sessionstats.RunFlusher(ctx, sessionStats, be.Config(), types.DefaultPrefix)
	e := endpoint.New(endpoint.Config{
		InternalTCP:   intTCP,
		InternalQUIC:  intQUIC,
		InternalWS:    intWS,
		MeshServerTLS: serverTLS,
		NodeID:        viper.GetUint32("nodeID"),
		Services:      services,
		EgressPolicy:  policy,
		TLSClient:     clientTLS,
		KV:            be.Config(),
		Prefix:        types.DefaultPrefix,
		ProbeInterval: 5 * time.Second,
		Matrix:        matrix.New(),
		Traffic:       traffic,
		SessionStats:  sessionStats,
	})
	e.SetClock(clk)
	reg, err := endpointRegistration(access, services)
	if err != nil {
		return err
	}
	go func() {
		if err := node.NewAgent(be.Registry(), reg, 30*time.Second).Run(ctx); err != nil && ctx.Err() == nil {
			// 注册失败不应阻塞本地数据面，但应在进程中可见。
			fmt.Printf("endpoint register: %v\n", err)
		}
	}()
	disc := node.NewDiscoveryCandidates(be.Registry(), viper.GetUint32("nodeID"), endpointLabels(),
		func(id uint32, cands []proxy.Candidate) {
			for _, c := range cands {
				if c.Transport == types.TransportQUIC {
					e.AddProxyTarget(c.Addr, id)
				}
			}
		})
	go disc.Run(ctx)

	return e.Run(ctx)
}

// openEndpointBackend 按配置打开服务发现/配置中心后端。
func openEndpointBackend(ctx context.Context) (backend.Backend, error) {
	endpoints := strings.TrimSpace(viper.GetString("etcd"))
	if endpoints == "" {
		return nil, fmt.Errorf("etcd is required")
	}
	be, err := backend.Open(ctx, backend.Config{
		Type:      viper.GetString("backendType"),
		Endpoints: strings.Split(endpoints, ","),
		Prefix:    types.DefaultPrefix,
		CAFile:    viper.GetString("etcdCA"),
		CertFile:  viper.GetString("etcdCert"),
		KeyFile:   viper.GetString("etcdKey"),
		Username:  viper.GetString("etcdUser"),
		Password:  viper.GetString("etcdPassword"),
	})
	if err != nil {
		return nil, fmt.Errorf("etcd: %w", err)
	}
	if err := be.Health(ctx); err != nil {
		_ = be.Close()
		return nil, fmt.Errorf("etcd: %w", err)
	}
	return be, nil
}

// accessCapabilities 读取 cloudnet.internalTraffic；数组结构使用 UnmarshalKey。
func accessCapabilities() ([]types.AccessCapability, error) {
	var out []types.AccessCapability
	if err := viper.UnmarshalKey("cloudnet.internalTraffic", &out); err != nil {
		return nil, fmt.Errorf("parse cloudnet.internalTraffic: %w", err)
	}
	return out, nil
}

// egressPolicy 读取 cloudnet.egressPolicy；空配置表示不限制。
func egressPolicy() (types.EgressPolicy, error) {
	var out types.EgressPolicy
	if err := viper.UnmarshalKey("cloudnet.egressPolicy", &out); err != nil {
		return out, fmt.Errorf("parse cloudnet.egressPolicy: %w", err)
	}
	if err := out.Validate(); err != nil {
		return out, fmt.Errorf("cloudnet.egressPolicy: %w", err)
	}
	return out, nil
}

// serviceCapabilities 读取 cloudnet.externalTraffic 声明。
func serviceCapabilities() ([]types.ServiceCapability, error) {
	var out []types.ServiceCapability
	if err := viper.UnmarshalKey("cloudnet.externalTraffic", &out); err != nil {
		return nil, fmt.Errorf("parse cloudnet.externalTraffic: %w", err)
	}
	return out, nil
}

// secondsOr 将整数秒转换为时长，零或负值使用 fallback。
func secondsOr(seconds int64, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}

// endpointRegistration 将端点配置转换为 etcd 节点注册记录。
func endpointRegistration(access []types.AccessCapability, services []types.ServiceCapability) (model.NodeRegistration, error) {
	// 1. 校验并补全节点身份。
	nodeID := viper.GetUint32("nodeID")
	nodeType := viper.GetString("nodeType")
	if nodeType == "" {
		nodeType = types.NodeTypeEndpoint
	}
	if nodeType != types.NodeTypeEndpoint {
		return model.NodeRegistration{}, fmt.Errorf("nodeType must be endpoint for cloudnet-endpoint")
	}
	if nodeID == 0 {
		return model.NodeRegistration{}, fmt.Errorf("nodeID is required when etcd is configured")
	}
	nodeName := viper.GetString("nodeName")
	if nodeName == "" {
		nodeName = fmt.Sprintf("endpoint-%d", nodeID)
	}
	// 2. 选择通告地址，写入注册记录并统一校验。
	extAddr, intAddr, scheme := endpointInnerAddrs(access)
	reg := model.NodeRegistration{
		ID:         nodeName,
		Index:      nodeID,
		Type:       nodeType,
		Region:     viper.GetString("region"),
		ExternalIP: viper.GetString("externalIP"),
		InternalIP: viper.GetString("internalIP"),
		Inner: model.Inner{
			Scheme:       scheme,
			ExternalAddr: extAddr,
			InternalAddr: intAddr,
		},
		Service: services,
		Access:  access,
	}
	return reg, reg.Validate()
}

// endpointMeshTLS 读取 EdgeLink 的 mTLS 材料；三项都为空时返回 nil。
// 同一份证书既用于主动拨号，也用于 in/both 方向的网中监听。
func endpointMeshTLS() (*tls.Config, *tls.Config, error) {
	certFile, keyFile, caFile := viper.GetString("meshCert"), viper.GetString("meshKey"), viper.GetString("meshCA")
	if certFile == "" && keyFile == "" && caFile == "" {
		return nil, nil, nil
	}
	if certFile == "" || keyFile == "" || caFile == "" {
		return nil, nil, fmt.Errorf("meshCert, meshKey and meshCA must be set together")
	}
	cert, err := os.ReadFile(certFile)
	if err != nil {
		return nil, nil, fmt.Errorf("meshCert: %w", err)
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("meshKey: %w", err)
	}
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, nil, fmt.Errorf("meshCA: %w", err)
	}
	client, err := transport.ClientTLS(cert, key, ca)
	if err != nil {
		return nil, nil, err
	}
	server, err := transport.ServerTLS(cert, key, ca)
	if err != nil {
		return nil, nil, err
	}
	return client, server, nil
}

// endpointLabels 是 endpoint 在 etcd 发现中的标签。
func endpointLabels() map[string]string {
	labels := make(map[string]string)
	if region := viper.GetString("region"); region != "" {
		labels["region"] = region
	}
	return labels
}

// trafficListeners 只把 cloudnet.internalTraffic 展开为网中监听地址。
// externalTraffic 是给 embed 使用的可用性声明，不绑定端口。
func trafficListeners(access []types.AccessCapability) (intTCP, intQUIC, intWS []string, err error) {
	// 1. 展开端口并检查重复；同一个 network/port 只能由一个条目占用。
	used := make(map[string]string)
	add := func(dst *[]string, network, bind string, ports []types.PortRange, source string) error {
		if len(ports) == 0 {
			return fmt.Errorf("%s ports is empty", source)
		}
		for _, p := range ports {
			if p.Start == 0 || p.End == 0 || p.Start > p.End {
				return fmt.Errorf("%s invalid port range %d-%d", source, p.Start, p.End)
			}
		}
		for _, port := range model.ExpandPorts(ports) {
			key := fmt.Sprintf("%s/%d", network, port)
			if prev, ok := used[key]; ok {
				return fmt.Errorf("%s and %s both require %s port %d", prev, source, network, port)
			}
			used[key] = source
			*dst = append(*dst, net.JoinHostPort(bind, strconv.Itoa(int(port))))
		}
		return nil
	}
	// 2. 逐个 traffic 条目决定是否监听，并校验 direction/bindIP。
	for i, a := range access {
		source := fmt.Sprintf("internalTraffic[%d]", i)
		if a.Direction == types.AccessOut {
			if a.BindIP != "" {
				return nil, nil, nil, fmt.Errorf("%s bindIP must be empty when direction is out", source)
			}
			continue
		}
		if a.Direction != types.AccessIn && a.Direction != types.AccessBoth {
			return nil, nil, nil, fmt.Errorf("%s direction must be in, out, or both", source)
		}
		bind := a.BindIP
		if bind == "" {
			bind = "0.0.0.0"
		}
		if net.ParseIP(bind) == nil {
			return nil, nil, nil, fmt.Errorf("%s bindIP is not a valid IP", source)
		}
		// 3. 按协议分派到对应的监听地址列表。
		switch a.Protocol {
		case types.NetworkTCP:
			if err := add(&intTCP, types.NetworkTCP, bind, a.Ports, source); err != nil {
				return nil, nil, nil, err
			}
		case types.TransportQUIC:
			if err := add(&intQUIC, types.TransportQUIC, bind, a.Ports, source); err != nil {
				return nil, nil, nil, err
			}
		case types.TransportWS:
			if err := add(&intWS, types.TransportWS, bind, a.Ports, source); err != nil {
				return nil, nil, nil, err
			}
		case types.NetworkUDP:
			return nil, nil, nil, fmt.Errorf("%s: internal UDP listener is not implemented", source)
		default:
			return nil, nil, nil, fmt.Errorf("%s protocol must be tcp, quic, or ws", source)
		}
	}
	return intTCP, intQUIC, intWS, nil
}

// endpointInnerAddrs 选择注册中通告的底层地址。
// externalTraffic 只是声明，不作为可拨号地址；只使用 in/both 的网中入口。
func endpointInnerAddrs(access []types.AccessCapability) (string, string, string) {
	// 1. 找第一个 in/both 且有端口的条目，作为注册的 scheme 和端口。
	scheme := types.NetworkTCP
	var port uint16
	for _, a := range access {
		if a.Direction == types.AccessIn || a.Direction == types.AccessBoth {
			if len(a.Ports) > 0 {
				port = a.Ports[0].Start
				scheme = a.Protocol
				break
			}
		}
	}
	// 2. 没有入站端口时只登记 IP，不生成可拨号地址。
	if port == 0 {
		return "", "", scheme
	}
	return advertisedAddr(viper.GetString("externalIP"), port), advertisedAddr(viper.GetString("internalIP"), port), scheme
}

// advertisedAddr 在配置了显式 IP 时生成通告地址。
func advertisedAddr(ip string, port uint16) string {
	if ip == "" {
		return ""
	}
	return net.JoinHostPort(ip, strconv.Itoa(int(port)))
}
