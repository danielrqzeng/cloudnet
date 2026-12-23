package appproxy

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/controlclient"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/logging"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/node"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/probe"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/renew"
	"github.com/danielrqzeng/cloudnet/internal/traffic"
	"github.com/danielrqzeng/cloudnet/internal/trafficstats"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/spf13/viper"
)

// fetchCRL 通过节点 API 下载 CRL（POST 请求信封），并限制响应体大小。
func fetchCRL(ctx context.Context, url, token string) ([]byte, error) {
	body, err := api.EncodeRequest(map[string]any{})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var data struct {
		CRLPEM string `json:"crl_pem"`
	}
	decodeErr := api.DecodeResponse(raw, &data)
	if resp.StatusCode != http.StatusOK {
		var apiErr *api.Error
		if errors.As(decodeErr, &apiErr) && apiErr.Msg != "" {
			return nil, fmt.Errorf("crl status %s: %s", resp.Status, apiErr.Msg)
		}
		return nil, fmt.Errorf("crl status %s: %s", resp.Status, clipCRLDiagnostic(raw))
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("crl response: %w", decodeErr)
	}
	if data.CRLPEM == "" {
		return nil, fmt.Errorf("crl response is missing crl_pem")
	}
	return []byte(data.CRLPEM), nil
}

// Run 是 cloudnet-proxy 的进程入口，按两个阶段启动：
//  1. 解析 --config/--config-file/-c，并用 viper 加载 YAML；
//  2. 把已加载的配置交给 runProxy 完成运行期初始化。
func Run(args []string) error {
	fs := flag.NewFlagSet(types.BinaryProxy, flag.ContinueOnError)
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
	return runProxy()
}

// runProxy 是代理的运行期主体，按以下顺序初始化后再进入数据面：
//
//  1. 强制 NTP 对时，失败即退出；
//  2. 读取 traffic 声明并展开监听地址；
//  3. 加载证书，构造入站/出站 mTLS 配置，并按需启用 CRL；
//  4. 生成节点标签和代理配置；
//  5. 初始化控制面同步、路由矩阵和会话上报；
//  6. 创建代理对象，启动发现、证书续期和数据面。
func runProxy() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 0. 时钟：NTP 是启动的必要条件，未配置或首次对时失败都必须退出。
	clk, err := clock.StartRequired(ctx, viper.GetString("ntpServer"),
		secondsOr(viper.GetInt64("ntpIntervalSecond"), types.DefaultNTPInterval))
	if err != nil {
		return fmt.Errorf("initial ntp sync: %w", err)
	}

	// 1. traffic 是后续 TLS、注册和监听的共同输入，先展开。
	access, err := accessCapabilities()
	if err != nil {
		return err
	}
	services, err := serviceCapabilities()
	if err != nil {
		return err
	}
	listeners, err := traffic.Listeners(access)
	if err != nil {
		return err
	}

	// 2. TLS：默认从 PEM 构造固定配置；autoRenew 改为每次握手重读文件。
	certFile, keyFile, caFile := viper.GetString("cert"), viper.GetString("key"), viper.GetString("ca")
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return err
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		return err
	}
	serverTLS, err := transport.ServerTLS(certPEM, keyPEM, caPEM)
	if err != nil {
		return err
	}
	clientTLS, err := transport.ClientTLS(certPEM, keyPEM, caPEM)
	if err != nil {
		return err
	}
	autoRenew := viper.GetBool("autoRenew")
	if autoRenew {
		serverTLS, err = transport.ServerTLSFromFiles(certFile, keyFile, caFile)
		if err != nil {
			return err
		}
		clientTLS, err = transport.ClientTLSFromFiles(certFile, keyFile, caFile)
		if err != nil {
			return err
		}
	}
	if crlFile := viper.GetString("crl"); crlFile != "" {
		crlPEM, err := os.ReadFile(crlFile)
		if err != nil {
			return err
		}
		verify, err := pki.CRLVerifier(crlPEM)
		if err != nil {
			return err
		}
		serverTLS.VerifyPeerCertificate = verify
		clientTLS.VerifyPeerCertificate = verify
	}

	tokenPath := viper.GetString("controlTokenFile")
	if tokenPath == "" {
		tokenPath = filepath.Join(filepath.Dir(certFile), "control-token")
	}
	tokenBytes, err := os.ReadFile(tokenPath)
	if err != nil {
		return fmt.Errorf("control token: %w", err)
	}
	token := strings.TrimSpace(string(tokenBytes))

	// 2.1 CRL：先同步拉取一次，失败则拒绝启动；成功后启动周期刷新。
	if crlURL := viper.GetString("crlURL"); crlURL != "" {
		set := pki.NewCRLSet()
		pemBytes, err := fetchCRL(ctx, crlURL, token)
		if err != nil {
			return fmt.Errorf("initial crl fetch: %w", err)
		}
		if err := set.Update(pemBytes); err != nil {
			return err
		}
		serverTLS.VerifyPeerCertificate = set.Verifier()
		clientTLS.VerifyPeerCertificate = set.Verifier()
		crlRefresh := secondsOr(viper.GetInt64("crlRefreshSecond"), types.DefaultCRLRefresh)
		go func() {
			every := crlRefresh
			if every <= 0 {
				every = time.Hour
			}
			ticker := time.NewTicker(every)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if pemBytes, err := fetchCRL(ctx, crlURL, token); err == nil {
						_ = set.Update(pemBytes)
					}
				}
			}
		}()
	}

	// 3. 节点标签：role/transports 用于发现过滤，额外 label 以 key=value 覆盖。
	labels := map[string]string{"role": types.RoleProxy}
	if transports := traffic.Protocols(access); len(transports) > 0 {
		labels["transports"] = strings.Join(transports, ",")
	}
	for _, raw := range viper.GetStringSlice("label") {
		k, val, ok := strings.Cut(raw, "=")
		if !ok || k == "" {
			return fmt.Errorf("invalid label %q", raw)
		}
		labels[k] = val
	}

	// 3.1 组装代理配置；mgr 可用时同时开启会话上报。
	nodeID := viper.GetUint32("nodeID")
	if nodeID == 0 {
		return fmt.Errorf("proxy nodeID is required")
	}
	if err := types.ValidateNodeID(types.NodeTypeProxy, nodeID); err != nil {
		return err
	}
	cfg := proxy.Config{
		NodeID:            nodeID,
		Listeners:         listeners,
		ListenConfigured:  true,
		ServerTLS:         serverTLS,
		ClientTLS:         clientTLS,
		RouteTTL:          secondsOr(viper.GetInt64("routeTTLSecond"), types.DefaultRouteTTL),
		ProbeInterval:     probe.DefaultInterval,
		PathProbeInterval: probe.DefaultInterval,
	}

	reg, err := proxyRegistration(listeners, access, services, labels)
	if err != nil {
		return fmt.Errorf("node registration: %w", err)
	}
	mgrURL := strings.TrimSpace(viper.GetString("mgr"))
	if mgrURL == "" {
		return fmt.Errorf("mgr is required")
	}
	dbPath := viper.GetString("stateDB")
	if dbPath == "" {
		dbPath = filepath.Join(filepath.Dir(certFile), "node-state.db")
	}
	outbox, err := controlstore.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open control db: %w", err)
	}
	defer outbox.Close()
	control := controlclient.New(controlclient.Config{
		BaseURL:      mgrURL,
		Token:        token,
		Node:         reg,
		SyncInterval: secondsOr(viper.GetInt64("controlIntervalSecond"), 10*time.Second),
		EdgeTTL:      3 * probe.DefaultInterval,
		Outbox:       outbox,
	})
	cfg.OnNodeNotice = control.Notify
	go func() {
		if err := control.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("control sync: %v", err)
		}
	}()
	cfg.KV = control
	cfg.Traffic = trafficstats.NewCollector(nodeID)
	go trafficstats.RunFlusher(ctx, cfg.Traffic, cfg.KV, types.DefaultPrefix, 5*time.Minute)
	cfg.Matrix = matrix.New()
	cfg.Local = matrix.New()
	cfg.Prefix = types.DefaultPrefix
	cs := config.New(cfg.KV, types.DefaultPrefix)
	cfg.ProbeInterval = cs.Seconds(ctx, types.ConfigProbeIntervalSecond, cfg.ProbeInterval)
	cfg.PathProbeInterval = cs.Seconds(ctx, types.ConfigPathProbeIntervalSecond, cfg.PathProbeInterval)
	cfg.ConfigStore = cs

	// 5. 启动：构造代理，启动控制面发现和证书续期，最后阻塞在数据面。
	cfg.Clock = clk
	p := proxy.New(cfg)
	p.SetContext(ctx)
	go node.NewDiscoveryCandidatesWithRemove(control.Registry(), nodeID, labels, p.AddPeerCandidates, p.RemovePeer).Run(ctx)
	if mgrURL := viper.GetString("mgr"); autoRenew && mgrURL != "" {
		go renew.Run(ctx, renew.Config{
			MgrURL:      mgrURL,
			MgrCA:       viper.GetString("mgrCA"),
			StateDir:    filepath.Dir(certFile),
			RenewBefore: 24 * time.Hour,
			Interval:    time.Hour,
		})
	}
	return p.Run(ctx)
}

// accessCapabilities 读取 cloudnet.internalTraffic。数组结构无法用单个 Get 获得，
// 因此只对这一项使用 UnmarshalKey，其余配置仍逐项 Get。
func accessCapabilities() ([]types.AccessCapability, error) {
	var out []types.AccessCapability
	if err := viper.UnmarshalKey("cloudnet.internalTraffic", &out); err != nil {
		return nil, fmt.Errorf("parse cloudnet.internalTraffic: %w", err)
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

// proxyRegistration 将代理配置转换为控制面节点注册记录。
// 监听能力来自 cloudnet.internalTraffic，externalTraffic 只声明可代理的服务。
func proxyRegistration(listeners []traffic.Listener, access []types.AccessCapability, services []types.ServiceCapability, labels map[string]string) (model.NodeRegistration, error) {
	// 1. 校验并补全节点身份。
	nodeID := viper.GetUint32("nodeID")
	nodeName := viper.GetString("nodeName")
	nodeType := viper.GetString("nodeType")
	if nodeType == "" {
		nodeType = types.NodeTypeProxy
	}
	if nodeType != types.NodeTypeProxy {
		return model.NodeRegistration{}, fmt.Errorf("nodeType must be proxy for cloudnet-proxy")
	}
	if nodeID == 0 {
		return model.NodeRegistration{}, fmt.Errorf("nodeID is required")
	}
	if nodeName == "" {
		nodeName = fmt.Sprintf("proxy-%d", nodeID)
	}
	if labels == nil {
		labels = map[string]string{}
	}
	region := viper.GetString("region")
	if region == "" {
		region = labels["region"]
	}
	if region != "" && labels["region"] == "" {
		labels["region"] = region
	}
	if len(access) == 0 {
		return model.NodeRegistration{}, fmt.Errorf("cloudnet.internalTraffic is required")
	}

	// 2. 合并 region 标签，选取第一个入站监听作为对外通告的 scheme/地址。
	scheme := access[0].Protocol
	var inbound *traffic.Listener
	for i := range listeners {
		inbound = &listeners[i]
		scheme = inbound.Protocol
		break
	}
	inner := model.Inner{Scheme: scheme}
	if inbound != nil {
		external := advertisedProxyAddr(viper.GetString("externalIP"), inbound.Addr, inbound.Port)
		internal := advertisedProxyAddr(viper.GetString("internalIP"), inbound.Addr, inbound.Port)
		if inbound.Protocol == types.TransportWS {
			inner.WSExternalAddr, inner.WSInternalAddr = external, internal
		} else {
			inner.ExternalAddr, inner.InternalAddr = external, internal
		}
		if external == "" && internal == "" {
			return model.NodeRegistration{}, fmt.Errorf("node registration requires externalIP, internalIP, or a concrete internalTraffic bindIP")
		}
	}

	// 3. 写入注册记录并统一校验。
	reg := model.NodeRegistration{
		ID:         nodeName,
		Index:      nodeID,
		Type:       nodeType,
		Region:     region,
		ExternalIP: viper.GetString("externalIP"),
		InternalIP: viper.GetString("internalIP"),
		Labels:     labels,
		Inner:      inner,
		Service:    services,
		Access:     access,
	}
	return reg, reg.Validate()
}

// advertisedProxyAddr 优先使用显式 IP；否则只在绑定地址不是通配地址时复用该地址。
func advertisedProxyAddr(ip, listen string, port uint16) string {
	if ip != "" {
		return net.JoinHostPort(ip, strconv.Itoa(int(port)))
	}
	return clearWildcard(listen)
}

// clearWildcard 丢弃无法被其他节点拨号的通配监听地址。
func clearWildcard(addr string) string {
	if addr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		return ""
	}
	return addr
}

const maxCRLDiagnosticBody = 4096

func clipCRLDiagnostic(body []byte) string {
	text := strings.TrimSpace(string(body))
	if len(text) > maxCRLDiagnosticBody {
		text = text[:maxCRLDiagnosticBody] + "..."
	}
	return text
}
